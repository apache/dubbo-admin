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
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/dubbo-admin/pkg/discovery/zk/zkwatcher"
	"github.com/dubbogo/go-zookeeper/zk"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type fakeNode struct {
	data     string
	children []string
	cversion int32
	czxid    int64
}

type fakeConnection struct {
	mu       sync.Mutex
	closed   int
	state    zk.State
	nodes    map[string]fakeNode
	watches  map[*zk.Watcher]bool
	getErr   error
	childErr error
	readHook func(string)
}

func newFakeConnection() *fakeConnection {
	return &fakeConnection{
		state: zk.StateHasSession,
		nodes: map[string]fakeNode{
			"/dubbo":      {children: []string{"old", "kept"}},
			"/dubbo/old":  {data: "old-data"},
			"/dubbo/kept": {data: "before"},
		},
		watches: make(map[*zk.Watcher]bool),
	}
}

func (c *fakeConnection) GetW(path string) ([]byte, *zk.Stat, *zk.Watcher, error) {
	c.mu.Lock()
	hook := c.readHook
	c.mu.Unlock()
	if hook != nil {
		hook(path)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.getErr != nil {
		return nil, nil, nil, c.getErr
	}
	node, ok := c.nodes[path]
	if !ok {
		return nil, nil, nil, zk.ErrNoNode
	}
	w := c.addWatch(path, zk.WatchTypeData)
	return []byte(node.data), &zk.Stat{Czxid: node.czxid, NumChildren: int32(len(node.children))}, w, nil
}

func (c *fakeConnection) ChildrenW(path string) ([]string, *zk.Stat, *zk.Watcher, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.childErr != nil {
		return nil, nil, nil, c.childErr
	}
	node, ok := c.nodes[path]
	if !ok {
		return nil, nil, nil, zk.ErrNoNode
	}
	return append([]string(nil), node.children...), &zk.Stat{Czxid: node.czxid, Cversion: node.cversion}, c.addWatch(path, zk.WatchTypeChild), nil
}

func (c *fakeConnection) ExistsW(path string) (bool, *zk.Stat, *zk.Watcher, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, exists := c.nodes[path]
	if exists {
		return true, &zk.Stat{}, c.addWatch(path, zk.WatchTypeData), nil
	}
	return false, &zk.Stat{}, c.addWatch(path, zk.WatchTypeExist), nil
}

func (c *fakeConnection) addWatch(path string, typ zk.WatchType) *zk.Watcher {
	w := &zk.Watcher{Wpt: zk.WatchPathType{Path: path, WType: typ}, EvtCh: make(chan zk.Event, 1)}
	c.watches[w] = true
	return w
}

func (c *fakeConnection) RemoveWatcher(w *zk.Watcher) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.watches[w]
	delete(c.watches, w)
	return ok
}

func (c *fakeConnection) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed++
}

func (c *fakeConnection) State() zk.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *fakeConnection) fire(path string, typ zk.WatchType, event *zk.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for w := range c.watches {
		if w.Wpt.Path == path && w.Wpt.WType == typ {
			delete(c.watches, w)
			if event != nil {
				w.EvtCh <- *event
			}
			close(w.EvtCh)
		}
	}
}

func newTestListerWatcher(conn *fakeConnection) *ListerWatcher[coremodel.Resource] {
	return &ListerWatcher[coremodel.Resource]{
		basePath:       "/dubbo",
		rk:             meshresource.ZKMetadataKind,
		conn:           conn,
		cfg:            &discoverycfg.Config{ID: "test"},
		newResListFunc: meshresource.NewZKMetadataResourceList,
		toUpsertResourceFunc: func(mesh, path, data string) coremodel.Resource {
			if path == "/dubbo" {
				return nil
			}
			r := meshresource.NewZKMetadataResourceWithAttributes(path, mesh)
			r.Annotations = map[string]string{"data": data}
			return r
		},
		toDeleteResourceFunc: func(mesh, path string) coremodel.Resource {
			return meshresource.NewZKMetadataResourceWithAttributes(path, mesh)
		},
	}
}

func TestAvailabilityWatchOnlyExpandsMetadataPath(t *testing.T) {
	lw := newTestListerWatcher(newFakeConnection())
	lw.SetAvailabilityMetadataEnabled(false)
	require.Equal(t, "/dubbo/metadata", lw.basePath)
	lw.SetAvailabilityMetadataEnabled(true)
	require.Equal(t, "/dubbo", lw.basePath)

	lw.rk, lw.basePath = meshresource.ZKConfigKind, "/dubbo/config"
	lw.SetAvailabilityMetadataEnabled(true)
	require.Equal(t, "/dubbo/config", lw.basePath)
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value, ok := <-ch:
		require.True(t, ok, "channel closed before expected value")
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for channel")
		var zero T
		return zero
	}
}

func snapshot(store cache.Store) map[string]string {
	items := make(map[string]string)
	for _, obj := range store.List() {
		r := obj.(*meshresource.ZKMetadataResource)
		items[r.Name] = r.Annotations["data"]
	}
	return items
}

func TestReflectorWatchesForAbsentRootAndRelistsWhenCreated(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	lw.basePath = "/dubbo/config"
	t.Cleanup(lw.Stop)
	store := cache.NewStore(func(obj interface{}) (string, error) {
		return obj.(coremodel.Resource).ResourceKey(), nil
	})
	synced := make(chan map[string]string, 2)
	lw.SetWatchHealthHandler(func(err error) {
		if err == nil {
			synced <- snapshot(store)
		}
	})
	reflector := cache.NewReflector(lw, &meshresource.ZKMetadataResource{}, store, 0)
	stop := make(chan struct{})
	defer close(stop)
	first := make(chan error, 1)
	go func() { first <- reflector.ListAndWatch(stop) }()
	require.Empty(t, receive(t, synced))

	conn.mu.Lock()
	conn.nodes[lw.basePath] = fakeNode{data: "created"}
	conn.mu.Unlock()
	conn.fire(lw.basePath, zk.WatchTypeExist, &zk.Event{Type: zk.EventNodeCreated})
	require.NoError(t, receive(t, first))

	second := make(chan error, 1)
	go func() { second <- reflector.ListAndWatch(stop) }()
	require.Equal(t, map[string]string{lw.basePath: "created"}, receive(t, synced))
	lw.Stop()
	require.NoError(t, receive(t, second))
}

func TestReflectorRelistsAfterWatchLossBeforeReportingHealthy(t *testing.T) {
	for _, loss := range []string{"closed-data", "closed-children", "not-watching", "data-error", "children-changed", "changed-during-rearm", "disconnected"} {
		t.Run(loss, func(t *testing.T) {
			conn := newFakeConnection()
			lw := newTestListerWatcher(conn)
			t.Cleanup(lw.Stop)
			store := cache.NewStore(func(obj interface{}) (string, error) {
				return obj.(coremodel.Resource).ResourceKey(), nil
			})
			var healthy atomic.Bool
			synced := make(chan map[string]string, 8)
			lw.SetWatchHealthHandler(func(err error) {
				healthy.Store(err == nil)
				if err == nil {
					synced <- snapshot(store)
				}
			})
			// Use the pinned reflector's public API with its default options.
			reflector := cache.NewReflector(lw, &meshresource.ZKMetadataResource{}, store, 0)
			stop := make(chan struct{})
			defer close(stop)
			first := make(chan error, 1)
			go func() { first <- reflector.ListAndWatch(stop) }()
			require.Equal(t, map[string]string{"/dubbo/old": "old-data", "/dubbo/kept": "before"}, receive(t, synced))

			switch loss {
			case "closed-data":
				conn.fire("/dubbo/kept", zk.WatchTypeData, nil)
			case "closed-children":
				conn.fire("/dubbo", zk.WatchTypeChild, nil)
			case "not-watching":
				conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNotWatching, Err: zk.ErrSessionExpired})
			case "data-error":
				conn.mu.Lock()
				conn.getErr = zk.ErrConnectionClosed
				conn.mu.Unlock()
				conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
			case "children-changed":
				conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
			case "changed-during-rearm":
				conn.mu.Lock()
				conn.nodes["/dubbo"] = fakeNode{children: []string{"kept"}, cversion: 1}
				conn.mu.Unlock()
				conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeDataChanged})
			case "disconnected":
				conn.mu.Lock()
				conn.state = zk.StateDisconnected
				conn.mu.Unlock()
			}
			require.NoError(t, receive(t, first))
			require.False(t, healthy.Load())

			entered, resume := make(chan struct{}), make(chan struct{})
			var once sync.Once
			var resumeOnce sync.Once
			defer resumeOnce.Do(func() { close(resume) })
			conn.mu.Lock()
			conn.getErr = nil
			conn.state = zk.StateHasSession
			conn.nodes = map[string]fakeNode{
				"/dubbo":      {children: []string{"new", "kept"}},
				"/dubbo/new":  {data: "new-data"},
				"/dubbo/kept": {data: "after"},
			}
			conn.readHook = func(path string) {
				if path == "/dubbo/kept" {
					once.Do(func() { close(entered) })
					<-resume
				}
			}
			conn.mu.Unlock()
			second := make(chan error, 1)
			go func() { second <- reflector.ListAndWatch(stop) }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("reflector did not start a full relist")
			}
			// A connected session with an incomplete relist must stay unhealthy.
			require.False(t, healthy.Load())
			require.Equal(t, map[string]string{"/dubbo/old": "old-data", "/dubbo/kept": "before"}, snapshot(store))
			resumeOnce.Do(func() { close(resume) })
			require.Equal(t, map[string]string{"/dubbo/new": "new-data", "/dubbo/kept": "after"}, receive(t, synced))
			require.True(t, healthy.Load())
			lw.Stop()
			require.NoError(t, receive(t, second))
		})
	}
}

func TestListFailureIsUnhealthyAndRecoveryRequiresFreshList(t *testing.T) {
	for _, method := range []string{"GetW", "ChildrenW"} {
		t.Run(method, func(t *testing.T) {
			conn := newFakeConnection()
			lw := newTestListerWatcher(conn)
			t.Cleanup(lw.Stop)
			var healthy atomic.Bool
			lw.SetWatchHealthHandler(func(err error) { healthy.Store(err == nil) })
			if method == "GetW" {
				conn.getErr = zk.ErrConnectionClosed
			} else {
				conn.childErr = zk.ErrConnectionClosed
			}
			_, err := lw.List(metav1.ListOptions{})
			require.Error(t, err)
			require.False(t, healthy.Load())
			_, err = lw.Watch(metav1.ListOptions{})
			require.True(t, apierrors.IsResourceExpired(err))
			conn.mu.Lock()
			conn.getErr, conn.childErr = nil, nil
			conn.mu.Unlock()
			_, err = lw.List(metav1.ListOptions{})
			require.NoError(t, err)
			require.False(t, healthy.Load())
			stream, err := lw.Watch(metav1.ListOptions{})
			require.NoError(t, err)
			require.True(t, healthy.Load())
			stream.Stop()
			require.False(t, healthy.Load())
			conn.mu.Lock()
			require.Empty(t, conn.watches)
			conn.mu.Unlock()
		})
	}
}

type recreatedNode struct{ *fakeConnection }

func (c recreatedNode) ChildrenW(path string) ([]string, *zk.Stat, *zk.Watcher, error) {
	if path == "/dubbo/kept" {
		c.mu.Lock()
		c.nodes[path] = fakeNode{data: "recreated", czxid: 2}
		c.mu.Unlock()
	}
	return c.fakeConnection.ChildrenW(path)
}

func TestListRejectsRecreatedNodeBetweenReads(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	lw.conn = recreatedNode{conn}
	t.Cleanup(lw.Close)
	_, err := lw.List(metav1.ListOptions{})
	require.Error(t, err)
	require.Empty(t, conn.watches)
	_, err = lw.Watch(metav1.ListOptions{})
	require.True(t, apierrors.IsResourceExpired(err))
	obj, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	items := obj.(*meshresource.ZKMetadataResourceList).Items
	require.Len(t, items, 2)
	require.Equal(t, "recreated", items[1].Annotations["data"])
}

func TestRecreatedNodeDuringDataRearmExpiresWatch(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	t.Cleanup(lw.Close)
	_, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	stream, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	conn.mu.Lock()
	conn.nodes["/dubbo/kept"] = fakeNode{data: "recreated", czxid: 2}
	conn.mu.Unlock()
	conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	event := receive(t, stream.ResultChan())
	require.Equal(t, watch.Error, event.Type)
	require.True(t, apierrors.IsResourceExpired(apierrors.FromObject(event.Object)))
	stream.Stop()
	require.Empty(t, conn.watches)
}

func TestDataChangeRearmsBothOneShotWatches(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	t.Cleanup(lw.Stop)
	_, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	stream, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	conn.mu.Lock()
	conn.nodes["/dubbo/kept"] = fakeNode{data: "updated"}
	conn.mu.Unlock()
	// The pinned go-zookeeper client consumes both watches on a data change.
	conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	conn.fire("/dubbo/kept", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeDataChanged})
	event := receive(t, stream.ResultChan())
	require.Equal(t, watch.Modified, event.Type)
	require.Equal(t, "updated", event.Object.(*meshresource.ZKMetadataResource).Annotations["data"])
	require.Eventually(t, func() bool {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return len(conn.watches) == 6
	}, time.Second, time.Millisecond)
	conn.fire("/dubbo/kept", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
	event = receive(t, stream.ResultChan())
	require.Equal(t, watch.Error, event.Type)
	require.True(t, apierrors.IsResourceExpired(apierrors.FromObject(event.Object)))
}

func TestWatchStopIsIndependentAndRepeatable(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	require.NotPanics(t, func() { lw.Stop(); lw.Stop() })
	var healthy atomic.Bool
	lw.SetWatchHealthHandler(func(err error) { healthy.Store(err == nil) })
	start := func() watch.Interface {
		_, err := lw.List(metav1.ListOptions{})
		require.NoError(t, err)
		stream, err := lw.Watch(metav1.ListOptions{})
		require.NoError(t, err)
		return stream
	}
	old := start()
	var stops sync.WaitGroup
	for i := 0; i < 20; i++ {
		stops.Add(1)
		go func() { defer stops.Done(); old.Stop() }()
	}
	stops.Wait()
	_, ok := <-old.ResultChan()
	require.False(t, ok)
	stream := start()
	t.Cleanup(stream.Stop)
	require.NotEqual(t, old.ResultChan(), stream.ResultChan())
	old.Stop()
	require.True(t, healthy.Load())
	conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	require.Equal(t, watch.Modified, receive(t, stream.ResultChan()).Type)
}

func TestWatchCannotReportHealthyAfterInvalidationBetweenListAndWatch(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	t.Cleanup(lw.Stop)
	var healthy atomic.Bool
	lw.SetWatchHealthHandler(func(err error) { healthy.Store(err == nil) })
	_, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
	require.Eventually(t, func() bool { return lw.stream.watcher.Err() != nil }, time.Second, time.Millisecond)
	_, err = lw.Watch(metav1.ListOptions{})
	require.True(t, apierrors.IsResourceExpired(err))
	require.False(t, healthy.Load())
}

type changes chan events.Event

func (c changes) Send(event events.Event) {
	c <- event
}

func TestInformerRelistsAfterClosedWatchAndReleasesConnection(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	store := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, store.Init(nil))
	updates := make(changes, 16)
	informer := controller.NewInformerWithOptions(lw, updates, store, controller.ResourceKeyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan bool, 1)
	go func() {
		informer.Run(stop)
		done <- true
	}()
	var once sync.Once
	defer once.Do(func() { close(stop) })
	require.Equal(t, cache.Added, receive(t, updates).Type())
	require.Equal(t, cache.Added, receive(t, updates).Type())
	// A second Run must not close the original connection.
	informer.Run(stop)
	require.False(t, informer.IsStopped())
	require.Error(t, informer.SetTransform(nil))
	require.Error(t, informer.SetWatchErrorHandler(nil))

	// A plain close after an event normally reopens Watch without a fresh List.
	conn.mu.Lock()
	conn.nodes["/dubbo/kept"] = fakeNode{data: "updated"}
	conn.mu.Unlock()
	conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	require.Equal(t, cache.Updated, receive(t, updates).Type())
	conn.mu.Lock()
	conn.nodes["/dubbo"] = fakeNode{children: []string{"kept"}}
	delete(conn.nodes, "/dubbo/old")
	conn.mu.Unlock()
	conn.fire("/dubbo/kept", zk.WatchTypeData, nil)
	for {
		event := receive(t, updates)
		if event.Type() == cache.Deleted {
			require.Equal(t, "/dubbo/old", event.OldObj().ResourceMeta().Name)
			require.Nil(t, event.NewObj())
			break
		}
	}
	require.Equal(t, map[string]string{"/dubbo/kept": "updated"}, snapshot(store))
	conn.mu.Lock()
	require.Zero(t, conn.closed)
	conn.mu.Unlock()

	once.Do(func() { close(stop) })
	require.True(t, receive(t, done))
	require.True(t, informer.IsStopped())
	require.Equal(t, 1, conn.closed, "the informer must release its connection on exit")
	lw.Close()
	_, err := lw.List(metav1.ListOptions{})
	require.Error(t, err)
	require.Equal(t, 1, conn.closed)
	require.Empty(t, conn.watches)
}

func TestStopWithFullResultChannel(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	t.Cleanup(lw.Stop)
	var healthy atomic.Bool
	lw.SetWatchHealthHandler(func(err error) { healthy.Store(err == nil) })
	converted := make(chan struct{})
	upsert := lw.toUpsertResourceFunc
	lw.toUpsertResourceFunc = func(mesh, path, data string) coremodel.Resource {
		if data == "blocked" {
			close(converted)
		}
		return upsert(mesh, path, data)
	}
	_, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	stream, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	result := stream.(*resourceWatch).resultChan
	for i := 0; i < cap(result); i++ {
		result <- watch.Event{Type: watch.Bookmark}
	}
	conn.mu.Lock()
	conn.nodes["/dubbo/kept"] = fakeNode{data: "blocked"}
	conn.mu.Unlock()
	conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	select {
	case <-converted:
	case <-time.After(time.Second):
		t.Fatal("watch did not reach the blocked send")
	}
	// Even if the reflector is not reading, losing the watch must invalidate health.
	require.True(t, healthy.Load())
	conn.fire("/dubbo/kept", zk.WatchTypeData, nil)
	require.Eventually(t, func() bool { return !healthy.Load() }, time.Second, time.Millisecond)
	stopped := make(chan bool, 1)
	go func() {
		stream.Stop()
		stream.Stop()
		stopped <- true
	}()
	require.True(t, receive(t, stopped))
	conn.mu.Lock()
	require.Empty(t, conn.watches)
	conn.mu.Unlock()
	for range stream.ResultChan() {
	}
}

func TestStopDuringSnapshotWaitsForProducerAndAllowsRecovery(t *testing.T) {
	testShutdownDuringSnapshot(t, false)
}

func TestCloseCancelsInFlightSnapshot(t *testing.T) {
	testShutdownDuringSnapshot(t, true)
}

func testShutdownDuringSnapshot(t *testing.T, closeConnection bool) {
	t.Helper()
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	t.Cleanup(lw.Stop)
	entered, resume := make(chan struct{}), make(chan struct{})
	var resumeOnce sync.Once
	defer resumeOnce.Do(func() { close(resume) })
	conn.readHook = func(path string) {
		if path == "/dubbo" {
			close(entered)
			<-resume
		}
	}
	listed := make(chan error, 1)
	go func() {
		_, err := lw.List(metav1.ListOptions{})
		listed <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("snapshot did not begin")
	}
	stopped := make(chan bool, 1)
	active := lw.stream.watcher
	go func() {
		if closeConnection {
			lw.Close()
		} else {
			lw.Stop()
		}
		stopped <- true
	}()
	require.Eventually(t, func() bool { return active.Err() != nil }, time.Second, time.Millisecond)
	conn.mu.Lock()
	closed := conn.closed
	conn.mu.Unlock()
	require.Zero(t, closed, "the producer still needs the connection to remove its watches")
	resumeOnce.Do(func() { close(resume) })
	require.Error(t, receive(t, listed))
	require.True(t, receive(t, stopped))
	conn.mu.Lock()
	require.Empty(t, conn.watches)
	conn.readHook = nil
	conn.mu.Unlock()
	if closeConnection {
		lw.Close()
		require.Equal(t, 1, conn.closed)
		_, err := lw.List(metav1.ListOptions{})
		require.Error(t, err)
		return
	}
	_, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	stream, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	stream.Stop()
}

func TestRecursiveListPropagatesDescendantFailure(t *testing.T) {
	for _, method := range []string{"GetW", "ChildrenW"} {
		t.Run(method, func(t *testing.T) {
			conn := newFakeConnection()
			lw := newTestListerWatcher(conn)
			t.Cleanup(lw.Stop)
			conn.readHook = func(path string) {
				if path == "/dubbo/old" {
					conn.mu.Lock()
					if method == "GetW" {
						conn.getErr = zk.ErrConnectionClosed
					} else {
						conn.childErr = zk.ErrConnectionClosed
					}
					conn.mu.Unlock()
				}
			}
			_, err := lw.List(metav1.ListOptions{})
			require.ErrorIs(t, err, zk.ErrConnectionClosed)
			conn.mu.Lock()
			require.Empty(t, conn.watches)
			conn.mu.Unlock()
		})
	}
}

func startTestInformer(t *testing.T, lw *ListerWatcher[coremodel.Resource]) (cache.Store, changes) {
	t.Helper()
	store := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, store.Init(nil))
	updates := make(changes, 16)
	informer := controller.NewInformerWithOptions(lw, updates, store, controller.ResourceKeyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		informer.Run(stop)
	}()
	t.Cleanup(func() { close(stop); <-done })
	require.Equal(t, cache.Added, receive(t, updates).Type())
	require.Equal(t, cache.Added, receive(t, updates).Type())
	return store, updates
}

func newInstanceListerWatcher(conn *fakeConnection) *ListerWatcher[coremodel.Resource] {
	lw := newTestListerWatcher(conn)
	lw.rk = meshresource.RPCInstanceKind
	lw.newResListFunc = meshresource.NewRPCInstanceResourceList
	lw.toUpsertResourceFunc = func(mesh, path, data string) coremodel.Resource {
		if path == "/dubbo" {
			return nil
		}
		return meshresource.NewRPCInstanceResourceWithAttributes(data, mesh)
	}
	lw.toDeleteResourceFunc = nil
	return lw
}

func TestInstanceKeyChangeRemovesOldEndpoint(t *testing.T) {
	conn := newFakeConnection()
	lw := newInstanceListerWatcher(conn)
	store, updates := startTestInformer(t, lw)
	conn.mu.Lock()
	conn.nodes["/dubbo/kept"] = fakeNode{data: "after"}
	conn.mu.Unlock()
	conn.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})

	require.ElementsMatch(t, []cache.DeltaType{cache.Added, cache.Deleted},
		[]cache.DeltaType{receive(t, updates).Type(), receive(t, updates).Type()})
	require.ElementsMatch(t, []string{"test/old-data", "test/after"}, store.ListKeys())
}

func TestTopologyChangeSkipsUnchangedResources(t *testing.T) {
	conn := newFakeConnection()
	lw := newTestListerWatcher(conn)
	store, updates := startTestInformer(t, lw)
	conn.mu.Lock()
	conn.nodes["/dubbo"] = fakeNode{children: []string{"old", "kept", "fresh"}}
	conn.nodes["/dubbo/fresh"] = fakeNode{data: "new"}
	conn.mu.Unlock()
	conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})

	added := receive(t, updates)
	require.Equal(t, cache.Added, added.Type())
	require.Equal(t, "/dubbo/fresh", added.NewObj().ResourceMeta().Name)
	require.Len(t, store.ListKeys(), 3)
}

func TestInformerProcessesConsecutiveTopologyChanges(t *testing.T) {
	c := newFakeConnection()
	lw := newTestListerWatcher(c)
	var reads atomic.Int32
	c.readHook = func(path string) {
		if path == "/dubbo/kept" {
			reads.Add(1)
		}
	}
	s, out := startTestInformer(t, lw)
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("fresh-%d", i)
		c.mu.Lock()
		root := c.nodes["/dubbo"]
		root.children = append(root.children, name)
		root.cversion++
		c.nodes["/dubbo"] = root
		c.nodes["/dubbo/"+name] = fakeNode{data: "live"}
		c.mu.Unlock()
		c.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
		require.Equal(t, cache.Added, receive(t, out).Type())
		require.Len(t, s.ListKeys(), 3)
		c.mu.Lock()
		root.children = root.children[:2]
		root.cversion++
		c.nodes["/dubbo"] = root
		delete(c.nodes, "/dubbo/"+name)
		c.mu.Unlock()
		c.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
		removed := receive(t, out)
		require.Equal(t, cache.Deleted, removed.Type())
		require.Equal(t, "live", removed.OldObj().ResourceMeta().Annotations["data"])
		require.Len(t, s.ListKeys(), 2)
	}
	// An unrelated node must not be reread as if the watch had expired.
	require.Equal(t, 1, int(reads.Load()))
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.watches) == 6
	}, time.Second, time.Millisecond)
}

func TestWatchListFallsBackWithoutConsumingSnapshot(t *testing.T) {
	lw := newTestListerWatcher(newFakeConnection())
	defer lw.Close()
	streaming := true
	options := metav1.ListOptions{SendInitialEvents: &streaming}
	_, err := lw.Watch(options)
	require.True(t, apierrors.IsBadRequest(err))
	_, err = lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	_, err = lw.Watch(options)
	require.True(t, apierrors.IsBadRequest(err))
	stream, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	stream.Stop()
}

func TestInstanceRemovalPreservesSharedEndpoint(t *testing.T) {
	conn := newFakeConnection()
	store, updates := startTestInformer(t, newInstanceListerWatcher(conn))
	conn.mu.Lock()
	conn.nodes["/dubbo"] = fakeNode{children: []string{"old", "kept", "opaque-id"}, cversion: 1}
	conn.nodes["/dubbo/opaque-id"] = fakeNode{data: "before"}
	conn.mu.Unlock()
	conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
	require.Equal(t, cache.Updated, receive(t, updates).Type())

	conn.mu.Lock()
	conn.nodes["/dubbo"] = fakeNode{children: []string{"old", "kept"}, cversion: 2}
	delete(conn.nodes, "/dubbo/opaque-id")
	conn.mu.Unlock()
	conn.fire("/dubbo/opaque-id", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDeleted})
	conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
	require.Equal(t, cache.Updated, receive(t, updates).Type())
	require.ElementsMatch(t, []string{"test/old-data", "test/before"}, store.ListKeys())

	conn.mu.Lock()
	conn.nodes["/dubbo"] = fakeNode{children: []string{"old"}, cversion: 3}
	delete(conn.nodes, "/dubbo/kept")
	conn.mu.Unlock()
	conn.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
	require.Equal(t, cache.Deleted, receive(t, updates).Type())
	require.Equal(t, []string{"test/old-data"}, store.ListKeys())
}

type failingInstanceStore struct {
	store.ResourceStore
	attempts     atomic.Int32
	rejectAdd    atomic.Bool
	readFailures atomic.Int32
	fail         cache.DeltaType
}

func (s *failingInstanceStore) Add(obj interface{}) error {
	if s.fail == cache.Added && obj.(coremodel.Resource).ResourceKey() == "test/after" && (s.attempts.Add(1) == 1 || s.rejectAdd.Load()) {
		return fmt.Errorf("add failure")
	}
	return s.ResourceStore.Add(obj)
}

func (s *failingInstanceStore) GetByKey(key string) (interface{}, bool, error) {
	if key == "test/old-data" && s.readFailures.Load() > 0 {
		s.readFailures.Add(-1)
		return nil, false, fmt.Errorf("temporary read failure")
	}
	return s.ResourceStore.GetByKey(key)
}

func (s *failingInstanceStore) Update(obj interface{}) error {
	if s.fail == cache.Updated && s.attempts.Add(1) == 1 {
		return fmt.Errorf("transient update failure")
	}
	return s.ResourceStore.Update(obj)
}

func (s *failingInstanceStore) Delete(obj interface{}) error {
	if s.fail == cache.Deleted && s.attempts.Add(1) == 1 {
		return fmt.Errorf("transient delete failure")
	}
	return s.ResourceStore.Delete(obj)
}

func startFailingInformer(t *testing.T, fail cache.DeltaType) (*fakeConnection, *failingInstanceStore, changes) {
	t.Helper()
	c := newFakeConnection()
	lw := newInstanceListerWatcher(c)
	if fail == cache.Updated {
		lw.toUpsertResourceFunc = func(mesh, path, data string) coremodel.Resource {
			if path == "/dubbo" {
				return nil
			}
			r := meshresource.NewRPCInstanceResourceWithAttributes(path, mesh)
			r.Labels["value"] = data
			return r
		}
	}
	base := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, base.Init(nil))
	s := &failingInstanceStore{ResourceStore: base, fail: fail}
	updates := make(changes, 16)
	inf := controller.NewInformerWithOptions(lw, updates, s, controller.ResourceKeyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); inf.Run(stop) }()
	t.Cleanup(func() { close(stop); <-done })
	for i := 0; i < 2; i++ {
		require.Equal(t, cache.Added, receive(t, updates).Type())
	}
	return c, s, updates
}

func TestInformerRetriesFailedInstanceWrite(t *testing.T) {
	for _, fail := range []cache.DeltaType{cache.Added, cache.Updated} {
		t.Run(string(fail), func(t *testing.T) {
			c, s, updates := startFailingInformer(t, fail)
			c.mu.Lock()
			c.nodes["/dubbo/kept"] = fakeNode{data: "after"}
			c.mu.Unlock()
			c.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})

			// The store must converge without a second ZooKeeper notification.
			require.Eventually(t, func() bool { return s.attempts.Load() >= 2 }, 8*time.Second, 10*time.Millisecond)
			if fail == cache.Added {
				require.Equal(t, cache.Deleted, receive(t, updates).Type())
			}
			e := receive(t, updates)
			require.Equal(t, fail, e.Type())
			if fail == cache.Added {
				require.ElementsMatch(t, []string{"test/old-data", "test/after"}, s.ListKeys())
			} else {
				require.Equal(t, "after", e.NewObj().ResourceMeta().Labels["value"])
			}
		})
	}
}

func TestInformerRetriesFailedInstanceDelete(t *testing.T) {
	c, s, updates := startFailingInformer(t, cache.Deleted)
	c.mu.Lock()
	delete(c.nodes, "/dubbo/old")
	c.nodes["/dubbo"] = fakeNode{children: []string{"kept"}, cversion: 1}
	c.mu.Unlock()
	c.fire("/dubbo", zk.WatchTypeChild, &zk.Event{Type: zk.EventNodeChildrenChanged})
	// No further registry events are needed to remove the stale endpoint.
	require.Eventually(t, func() bool { return s.attempts.Load() == 2 && len(s.ListKeys()) == 1 }, 8*time.Second, 10*time.Millisecond)
	require.Equal(t, []string{"test/before"}, s.ListKeys())
	require.Equal(t, cache.Deleted, receive(t, updates).Type())
}

func TestFailedAddKeepsSiblingWatchAndCannotReviveRemovedInstance(t *testing.T) {
	c, s, updates := startFailingInformer(t, cache.Added)
	s.rejectAdd.Store(true)
	c.mu.Lock()
	c.nodes["/dubbo/kept"] = fakeNode{data: "after"}
	// A write failure must not trigger another tree traversal.
	c.readHook = func(path string) {
		if path == "/dubbo" {
			t.Error("unexpected relist")
		}
	}
	c.mu.Unlock()
	c.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	require.Equal(t, cache.Deleted, receive(t, updates).Type())
	require.Eventually(t, func() bool { return s.attempts.Load() >= 2 }, 3*time.Second, 10*time.Millisecond)

	c.mu.Lock()
	c.nodes["/dubbo/old"] = fakeNode{data: "healthy"}
	c.mu.Unlock()
	c.fire("/dubbo/old", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	require.Equal(t, cache.Deleted, receive(t, updates).Type())
	require.Equal(t, "test/healthy", receive(t, updates).NewObj().ResourceKey())

	// Replace the failed endpoint before its store recovers.
	c.mu.Lock()
	c.nodes["/dubbo/kept"] = fakeNode{data: "latest"}
	c.mu.Unlock()
	c.fire("/dubbo/kept", zk.WatchTypeData, &zk.Event{Type: zk.EventNodeDataChanged})
	// A key that was never stored must not emit a deletion.
	event := receive(t, updates)
	require.Equal(t, cache.Added, event.Type())
	require.Equal(t, "test/latest", event.NewObj().ResourceKey())
	s.rejectAdd.Store(false)
	require.Never(t, func() bool { _, ok, _ := s.GetByKey("test/after"); return ok }, 500*time.Millisecond, 10*time.Millisecond)
}

func TestReconnectRecoversDeletionAfterLookupFailure(t *testing.T) {
	for _, failures := range []int32{1, 2} {
		t.Run(fmt.Sprint(failures), func(t *testing.T) {
			c, s, updates := startFailingInformer(t, cache.Added)
			s.readFailures.Store(failures)
			c.mu.Lock()
			delete(c.nodes, "/dubbo/old")
			c.nodes["/dubbo"] = fakeNode{children: []string{"kept"}, cversion: 1}
			c.mu.Unlock()
			c.fire("/dubbo/kept", zk.WatchTypeData, nil)
			e := receive(t, updates)
			require.Equal(t, cache.Deleted, e.Type())
			require.Equal(t, "test/old-data", e.OldObj().ResourceKey())
			require.Equal(t, []string{"test/before"}, s.ListKeys())
		})
	}
}

type countedInstance struct {
	coremodel.Resource
	calls *int
}

func (r countedInstance) ResourceKey() string {
	*r.calls++
	return r.Resource.ResourceKey()
}

func TestDeletingInstancesDoesNotScanOtherEndpoints(t *testing.T) {
	const size = 100
	calls := 0
	watcher := zkwatcher.NewRecursiveWatcher(nil, "")
	t.Cleanup(watcher.Stop)
	w := resourceWatch{watcher: watcher, instances: map[string]coremodel.Resource{}, owners: map[string]map[string]struct{}{}, resultChan: make(chan watch.Event, size)}
	for i := 0; i < size; i++ {
		path := fmt.Sprintf("/services/demo/%d", i)
		w.rememberInstance(path, countedInstance{meshresource.NewRPCInstanceResourceWithAttributes(fmt.Sprint(i), "mesh"), &calls})
	}
	for path := range w.instances {
		w.updateInstance(zkwatcher.ZookeeperEvent{Type: zkwatcher.NodeDeleted, Path: path})
	}
	require.Len(t, w.resultChan, size)
	require.Empty(t, w.owners)
	require.LessOrEqual(t, calls, 2*size)
}

func TestChangedNodeLosingMetadataDeletesPreviousProjection(t *testing.T) {
	lw := newTestListerWatcher(newFakeConnection())
	lw.toUpsertResourceFunc = func(string, string, string) coremodel.Resource { return nil }
	event := lw.toWatchEvent(zkwatcher.ZookeeperEvent{Type: zkwatcher.NodeChanged, Path: "/dubbo/orders/r1"})
	require.NotNil(t, event)
	require.Equal(t, watch.Deleted, event.Type)
	require.Equal(t, "/dubbo/orders/r1", event.Object.(*meshresource.ZKMetadataResource).Name)
}
