/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package listerwatcher

import (
	"fmt"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/discovery/zk/zkwatcher"
)

type ToUpsertResourceFunc func(mesh, nodePath, nodeData string) coremodel.Resource

type ToDeleteResourceFunc func(mesh, nodePath string) coremodel.Resource

type ListerWatcher[T coremodel.Resource] struct {
	basePath             string
	rk                   coremodel.ResourceKind
	conn                 zkwatcher.Connection
	cfg                  *discoverycfg.Config
	toUpsertResourceFunc ToUpsertResourceFunc
	toDeleteResourceFunc ToDeleteResourceFunc
	newResListFunc       coremodel.NewResourceListFunc
	listMu               sync.Mutex
	mu                   sync.Mutex
	stream               *resourceWatch
	pending              *resourceWatch
	watchHealth          func(error)
}

func NewListerWatcher(
	rk coremodel.ResourceKind,
	toResourceFunc ToUpsertResourceFunc,
	toDeleteResourceFunc ToDeleteResourceFunc,
	basePath string,
	cfg *discoverycfg.Config) (*ListerWatcher[coremodel.Resource], error) {
	return NewListerWatcherWithAddress(rk, toResourceFunc, toDeleteResourceFunc, basePath, cfg, cfg.Address.Registry)
}

// NewListerWatcherWithAddress is used when a resource lives in a dedicated
// config-center endpoint instead of the service registry endpoint.
func NewListerWatcherWithAddress(
	rk coremodel.ResourceKind,
	toResourceFunc ToUpsertResourceFunc,
	toDeleteResourceFunc ToDeleteResourceFunc,
	basePath string,
	cfg *discoverycfg.Config,
	zkAddress string) (*ListerWatcher[coremodel.Resource], error) {
	if zkAddress == "" {
		zkAddress = cfg.Address.Registry
	}
	newResListFunc, err := coremodel.ResourceSchemaRegistry().NewResourceListFunc(rk)
	if err != nil {
		return nil, err
	}
	conn, err := clients.NewZKEndpointConnection(zkAddress, cfg.Properties.ZookeeperAuth)
	if err != nil {
		return nil, err
	}
	return &ListerWatcher[coremodel.Resource]{
		rk:                   rk,
		toUpsertResourceFunc: toResourceFunc,
		toDeleteResourceFunc: toDeleteResourceFunc,
		basePath:             basePath,
		conn:                 conn,
		cfg:                  cfg,
		newResListFunc:       newResListFunc,
	}, nil
}

// Interface registrations live alongside /dubbo/metadata. Only the MCP
// availability index needs the broader watch.
func (lw *ListerWatcher[T]) SetAvailabilityMetadataEnabled(enabled bool) {
	if lw.rk == meshresource.ZKMetadataKind {
		lw.basePath = "/dubbo/metadata"
		if enabled {
			lw.basePath = "/dubbo"
		}
	}
}

func (lw *ListerWatcher[T]) SetWatchHealthHandler(handler func(error)) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.watchHealth = handler
}

func (lw *ListerWatcher[T]) reportWatchHealth(err error) {
	lw.mu.Lock()
	handler := lw.watchHealth
	lw.mu.Unlock()
	if handler != nil {
		handler(err)
	}
}

func (lw *ListerWatcher[T]) List(_ metav1.ListOptions) (k8sruntime.Object, error) {
	lw.listMu.Lock()
	defer lw.listMu.Unlock()
	lw.Stop()
	lw.reportWatchHealth(fmt.Errorf("zookeeper snapshot is being reconciled for %s", lw.basePath))
	lw.mu.Lock()
	if lw.conn == nil {
		lw.mu.Unlock()
		return nil, fmt.Errorf("zookeeper connection closed")
	}

	stream := &resourceWatch{
		watcher:    zkwatcher.NewRecursiveWatcher(lw.conn, lw.basePath),
		resultChan: make(chan watch.Event, 1000),
		stopChan:   make(chan struct{}),
		doneChan:   make(chan struct{}),
		toEvent:    lw.toWatchEvent,
		health:     lw.reportWatchHealth,
	}
	lw.stream, lw.pending = stream, nil
	lw.mu.Unlock()
	if err := stream.watcher.StartAsync(); err != nil {
		stream.watcher.Stop()
		close(stream.doneChan)
		return nil, err
	}

	snapshot := stream.watcher.TakeSnapshot()
	// Only RPC instances derive their identity from mutable znode data.
	if lw.rk == meshresource.RPCInstanceKind {
		stream.instances = make(map[string]coremodel.Resource)
		stream.owners = make(map[string]map[string]struct{})
	}
	items := make([]coremodel.Resource, 0, len(snapshot))
	for _, event := range snapshot {
		if res := lw.toUpsertResourceFunc(lw.cfg.ID, event.Path, event.Data); res != nil {
			items = append(items, res)
			if stream.instances != nil {
				stream.rememberInstance(event.Path, res)
			}
		}
	}
	go stream.run()
	if err := stream.watcher.Err(); err != nil {
		stream.Stop()
		return nil, err
	}
	list := lw.newResListFunc()
	list.SetItems(items)
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.conn == nil {
		return nil, fmt.Errorf("zookeeper connection closed")
	}
	lw.pending = stream
	return list, nil
}

func (lw *ListerWatcher[T]) Watch(options metav1.ListOptions) (watch.Interface, error) {
	// ZooKeeper cannot send a streaming initial list with a bookmark.
	// A non-retriable error lets client-go fall back to List then Watch.
	if options.SendInitialEvents != nil && *options.SendInitialEvents {
		return nil, apierrors.NewBadRequest("zookeeper does not support streaming initial events")
	}
	lw.mu.Lock()
	stream := lw.pending
	lw.pending = nil
	lw.mu.Unlock()
	if stream == nil {
		err := apierrors.NewResourceExpired("zookeeper watch requires a fresh List")
		lw.reportWatchHealth(err)
		return nil, err
	}
	// Only a live watch following a complete List may restore health.
	if err := stream.reportHealth(); err != nil {
		stream.Stop()
		return nil, apierrors.NewResourceExpired(err.Error())
	}
	return stream, nil
}

func (lw *ListerWatcher[T]) toWatchEvent(event zkwatcher.ZookeeperEvent) *watch.Event {
	var res coremodel.Resource
	var typ watch.EventType
	switch event.Type {
	case zkwatcher.NodeCreated, zkwatcher.NodeChanged:
		res, typ = lw.toUpsertResourceFunc(lw.cfg.ID, event.Path, event.Data), watch.Modified
		if event.Type == zkwatcher.NodeCreated {
			typ = watch.Added
		} else if res == nil && lw.rk == meshresource.ZKMetadataKind && lw.toDeleteResourceFunc != nil {
			// A Go revision may lose its metadata without deleting its znode.
			res, typ = lw.toDeleteResourceFunc(lw.cfg.ID, event.Path), watch.Deleted
		}
	case zkwatcher.NodeDeleted:
		if lw.toDeleteResourceFunc != nil {
			res, typ = lw.toDeleteResourceFunc(lw.cfg.ID, event.Path), watch.Deleted
		}
	}
	if res == nil {
		return nil
	}
	return &watch.Event{Type: typ, Object: res}
}

// ZooKeeper has no periodic poll to repair missed writes.
func (lw *ListerWatcher[T]) RetryFailedWrites() bool { return true }

func (lw *ListerWatcher[T]) SkipUnchanged(delta cache.DeltaType) bool {
	return delta == cache.Replaced
}

func (lw *ListerWatcher[T]) ResourceKind() coremodel.ResourceKind {
	return lw.rk
}

func (lw *ListerWatcher[T]) TransformFunc() cache.TransformFunc {
	return nil
}

// Stop stops the current watch, leaving the connection available for the next List.
func (lw *ListerWatcher[T]) Stop() {
	lw.mu.Lock()
	stream := lw.stream
	lw.mu.Unlock()
	if stream != nil {
		stream.Stop()
	}
}

// Close releases the shared connection after the informer has stopped.
func (lw *ListerWatcher[T]) Close() {
	// The reflector can exit during List. Cancel that traversal without
	// waiting for listMu, then let all RemoveWatcher calls finish before
	// closing the shared connection.
	lw.mu.Lock()
	conn, stream := lw.conn, lw.stream
	lw.conn, lw.stream, lw.pending = nil, nil, nil
	lw.mu.Unlock()
	if stream != nil {
		stream.Stop()
	}
	if conn != nil {
		conn.Close()
	}
}

// resourceWatch is a single watch generation. Only run sends to/closes resultChan.
type resourceWatch struct {
	watcher    *zkwatcher.RecursiveWatcher
	resultChan chan watch.Event
	stopChan   chan struct{}
	doneChan   chan struct{}
	stopOnce   sync.Once
	healthMu   sync.Mutex
	health     func(error)
	toEvent    func(zkwatcher.ZookeeperEvent) *watch.Event
	instances  map[string]coremodel.Resource  // path -> last parsed instance
	owners     map[string]map[string]struct{} // endpoint key -> advertising paths
}

func (w *resourceWatch) Stop() {
	w.stopOnce.Do(func() {
		// Mark the generation invalid before any concurrent Watch can report readiness.
		w.watcher.Invalidate(nil)
		close(w.stopChan)
	})
	// Cancel producers too, including a snapshot still being read by List.
	w.watcher.Stop()
	<-w.doneChan
}

func (w *resourceWatch) ResultChan() <-chan watch.Event {
	return w.resultChan
}

// Serialize the final readiness check with invalidation of this generation.
func (w *resourceWatch) reportHealth() error {
	w.healthMu.Lock()
	defer w.healthMu.Unlock()
	err := w.watcher.Err()
	w.health(err)
	return err
}

func (w *resourceWatch) run() {
	defer close(w.doneChan)
	defer close(w.resultChan)
	defer w.watcher.Stop()
	for {
		select {
		case <-w.stopChan:
			w.reportHealth()
			return
		case <-w.watcher.Done():
			w.invalidate()
			return
		case event, ok := <-w.watcher.EventChan():
			if !ok || w.watcher.Err() != nil {
				w.invalidate()
				return
			}
			if w.instances != nil {
				w.updateInstance(event)
			} else if result := w.toEvent(event); result != nil {
				w.send(*result)
			}
		}
	}
}

func (w *resourceWatch) send(event watch.Event) {
	select {
	case w.resultChan <- event:
	case <-w.watcher.Done():
	case <-w.stopChan:
	}
}

func (w *resourceWatch) rememberInstance(path string, res coremodel.Resource) {
	key := res.ResourceKey()
	if w.owners[key] == nil {
		w.owners[key] = make(map[string]struct{})
	}
	w.owners[key][path] = struct{}{}
	w.instances[path] = res
}

// RPC paths may be opaque. A disappearing path only removes the endpoint
// when no other path in this watch generation still advertises it.
func (w *resourceWatch) updateInstance(event zkwatcher.ZookeeperEvent) {
	var next *watch.Event
	if event.Type != zkwatcher.NodeDeleted {
		next = w.toEvent(event)
	}
	if old := w.instances[event.Path]; old != nil {
		key := old.ResourceKey()
		if next == nil || next.Object.(coremodel.Resource).ResourceKey() != key {
			delete(w.instances, event.Path)
			paths := w.owners[key]
			delete(paths, event.Path)
			if len(paths) == 0 {
				delete(w.owners, key)
				w.send(watch.Event{Type: watch.Deleted, Object: old})
			} else {
				for path := range paths {
					w.send(watch.Event{Type: watch.Modified, Object: w.instances[path]})
					break
				}
			}
		}
	}
	if next != nil {
		w.rememberInstance(event.Path, next.Object.(coremodel.Resource))
		w.send(*next)
	}
}

func (w *resourceWatch) invalidate() {
	err := w.reportHealth()
	select {
	case <-w.stopChan:
		return
	default:
	}
	// A plain close can restart Watch without List in client-go. Expired forces
	// a new List/Replace, including deletions missed while disconnected.
	status := apierrors.NewResourceExpired(err.Error()).ErrStatus
	select {
	case w.resultChan <- watch.Event{Type: watch.Error, Object: &status}:
	case <-w.stopChan:
	}
}
