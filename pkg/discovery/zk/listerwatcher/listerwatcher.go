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

func (lw *ListerWatcher[T]) List(_ metav1.ListOptions) (k8sruntime.Object, error) {
	lw.listMu.Lock()
	defer lw.listMu.Unlock()
	lw.Stop()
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
	}
	items := make([]coremodel.Resource, 0, len(snapshot))
	for _, event := range snapshot {
		if res := lw.toUpsertResourceFunc(lw.cfg.ID, event.Path, event.Data); res != nil {
			items = append(items, res)
			if stream.instances != nil {
				stream.instances[event.Path] = res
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
		return nil, apierrors.NewResourceExpired("zookeeper watch requires a fresh List")
	}
	// A watch lost between List and Watch must be reconciled with a new snapshot.
	if err := stream.watcher.Err(); err != nil {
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

// The watch has already advanced. Relist the current tree instead of
// replaying a write which may no longer describe the endpoint.
func (lw *ListerWatcher[T]) RetryWrite(delta cache.DeltaType, res coremodel.Resource) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.stream != nil {
		lw.stream.watcher.Invalidate(fmt.Errorf("failed to apply %s for %s", delta, res.ResourceKey()))
	}
}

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
	toEvent    func(zkwatcher.ZookeeperEvent) *watch.Event
	instances  map[string]coremodel.Resource
}

func (w *resourceWatch) Stop() {
	w.stopOnce.Do(func() { close(w.stopChan) })
	// Cancel producers too, including a snapshot still being read by List.
	w.watcher.Stop()
	<-w.doneChan
}

func (w *resourceWatch) ResultChan() <-chan watch.Event {
	return w.resultChan
}

func (w *resourceWatch) run() {
	defer close(w.doneChan)
	defer close(w.resultChan)
	defer w.watcher.Stop()
	for {
		select {
		case <-w.stopChan:
			return
		case <-w.watcher.Done():
			w.invalidate(w.watcher.Err())
			return
		case event, ok := <-w.watcher.EventChan():
			if !ok || w.watcher.Err() != nil {
				w.invalidate(w.watcher.Err())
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
	case <-w.stopChan:
	}
}

// RPC paths can contain opaque IDs. Use the last parsed endpoint on delete,
// and restore a surviving owner if multiple paths advertise that endpoint.
func (w *resourceWatch) updateInstance(event zkwatcher.ZookeeperEvent) {
	var next *watch.Event
	if event.Type != zkwatcher.NodeDeleted {
		next = w.toEvent(event)
	}
	old := w.instances[event.Path]
	delete(w.instances, event.Path)
	if old != nil && (next == nil || old.ResourceKey() != next.Object.(coremodel.Resource).ResourceKey()) {
		change := watch.Event{Type: watch.Deleted, Object: old}
		for _, other := range w.instances {
			if other.ResourceKey() == old.ResourceKey() {
				change = watch.Event{Type: watch.Modified, Object: other}
				break
			}
		}
		w.send(change)
	}
	if next != nil {
		w.instances[event.Path] = next.Object.(coremodel.Resource)
		w.send(*next)
	}
}

func (w *resourceWatch) invalidate(err error) {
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
