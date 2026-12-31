//go:build cgo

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

package discovery

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/config/engine"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	enginesub "github.com/apache/dubbo-admin/pkg/core/engine/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/leader"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
	"github.com/apache/dubbo-admin/pkg/store/dbcommon"
)

func rpcDatabase(t *testing.T) (*dbcommon.GormStore, *gorm.DB) {
	t.Helper()
	cfg := dbcommon.DefaultConnectionPoolConfig()
	cfg.MaxOpenConns = 1
	pool, err := dbcommon.NewConnectionPool(sqlite.Open(":memory:"), storecfg.MySQL, t.Name(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	st := dbcommon.NewGormStore(mesh.RPCInstanceKind, t.Name(), pool)
	require.NoError(t, st.Init(nil))
	return st, pool.GetDB()
}

type lostInsertAck struct {
	*dbcommon.GormStore
	adds, updates atomic.Int32
}

func (s *lostInsertAck) Add(obj any) error {
	n := s.adds.Add(1)
	if err := s.GormStore.Add(obj); err != nil {
		return err
	}
	if n == 1 {
		return context.DeadlineExceeded
	}
	return nil
}

func (s *lostInsertAck) Update(obj any) error {
	s.updates.Add(1)
	return s.GormStore.Update(obj)
}

type rpcRecorder struct {
	calls   atomic.Int32
	added   atomic.Int32
	deleted atomic.Int32
}

func (*rpcRecorder) ResourceKind() model.ResourceKind { return mesh.RPCInstanceKind }
func (*rpcRecorder) Name() string                     { return "rpc-recorder" }
func (*rpcRecorder) AsyncEnabled() bool               { return true }
func (r *rpcRecorder) ProcessEvent(event events.Event) error {
	r.calls.Add(1)
	if event.Type() == cache.Added {
		r.added.Add(1)
	}
	if event.Type() == cache.Deleted {
		r.deleted.Add(1)
	}
	return nil
}

func TestNacosInitialInsertLostAck(t *testing.T) {
	bus := syncBus(t)
	st, _ := rpcDatabase(t)
	rpcs := &lostInsertAck{GormStore: st}
	recorder := &rpcRecorder{}
	router := catalogTestRouter{mesh.RPCInstanceKind: rpcs, mesh.LifecycleEventKind: syncStore(t, mesh.LifecycleEventKind)}
	require.NoError(t, bus.Subscribe(subscriber.NewNacosServiceEventSubscriber(bus, router)))
	require.NoError(t, bus.Subscribe(recorder))
	svc := mesh.NewNacosServiceResourceWithAttributes("orders", "mesh")
	svc.Spec.Instances = []*meshproto.NacosInstance{{Ip: "10.0.0.1", Port: 20880}}
	informer, _, _ := runInitialList(t, mesh.NewNacosServiceResourceListWithItems(svc), bus, syncStore(t, mesh.NacosServiceKind))
	require.Eventually(t, informer.HasSynced, 5*time.Second, 10*time.Millisecond)
	require.Len(t, st.ListKeys(), 1)
	require.EqualValues(t, 1, rpcs.adds.Load())
	require.Zero(t, rpcs.updates.Load())
	require.EqualValues(t, 1, recorder.calls.Load())
	require.EqualValues(t, 1, recorder.added.Load())
}

type uncertainWatchStore struct {
	*lostInsertAck
	unavailable atomic.Bool
	reads       atomic.Int32
}

func (s *uncertainWatchStore) GetByKey(key string) (any, bool, error) {
	s.reads.Add(1)
	if s.unavailable.Load() {
		return nil, false, context.DeadlineExceeded
	}
	return s.GormStore.GetByKey(key)
}

func TestWatchLostInsertAckRelist(t *testing.T) {
	for _, name := range []string{"readable", "read_timeout"} {
		t.Run(name, func(t *testing.T) {
			bus := syncBus(t)
			st, _ := rpcDatabase(t)
			rpcs := &uncertainWatchStore{lostInsertAck: &lostInsertAck{GormStore: st}}
			recorder := &rpcRecorder{}
			require.NoError(t, bus.Subscribe(recorder))
			watches := &relistTestLW{watchStarted: make(chan int, 2),
				watchers: [2]*watch.RaceFreeFakeWatcher{watch.NewRaceFreeFake(), watch.NewRaceFreeFake()}}
			var lists atomic.Int32
			lw := &cache.ListWatch{
				ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
					lists.Add(1)
					return mesh.NewRPCInstanceResourceListWithItems(), nil
				},
				WatchFunc: watches.Watch,
			}
			scoped := &meshScopedStore{ResourceStore: rpcs, mesh: "mesh"}
			informer := controller.NewInformerWithOptions(lw, bus, scoped, keyFunc, controller.Options{RequireInitialSync: true})
			stop := make(chan struct{})
			go informer.Run(stop)
			t.Cleanup(func() {
				close(stop)
				require.Eventually(t, informer.IsStopped, 5*time.Second, time.Millisecond)
			})
			require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
			rpcs.unavailable.Store(name == "read_timeout")
			watches.watchers[0].Add(mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil))
			require.Eventually(t, func() bool { return len(st.ListKeys()) == 1 }, 3*time.Second, time.Millisecond)
			watches.watchers[0].Error(&metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonExpired, Code: 410})
			require.Eventually(t, func() bool { return lists.Load() >= 2 }, 5*time.Second, time.Millisecond)
			if name == "read_timeout" {
				require.Eventually(t, func() bool { return rpcs.reads.Load() >= 2 }, 3*time.Second, time.Millisecond)
				require.Len(t, st.ListKeys(), 1)
				rpcs.unavailable.Store(false)
			}
			require.Eventually(t, func() bool {
				return informer.HasSynced() && len(st.ListKeys()) == 0
			}, 6*time.Second, 10*time.Millisecond)
			require.EqualValues(t, 1, rpcs.adds.Load())
			require.EqualValues(t, 1, recorder.deleted.Load())
			if name == "readable" {
				require.EqualValues(t, 1, recorder.added.Load())
			}
		})
	}
}

type pausedRPCSubscriber struct {
	events.Subscriber
	entered, resume, done chan struct{}
}

func (s *pausedRPCSubscriber) ProcessEvent(event events.Event) error {
	if event.Type() == cache.Deleted {
		close(s.entered)
		<-s.resume
		defer close(s.done)
	}
	return s.Subscriber.ProcessEvent(event)
}

func instanceStores(t *testing.T, backend string) (store.ResourceStore, store.ResourceStore) {
	t.Helper()
	if backend == "memory" {
		return syncStore(t, mesh.InstanceKind), syncStore(t, mesh.ApplicationKind)
	}
	rpcs, _ := rpcDatabase(t)
	pool := rpcs.Pool().(*dbcommon.ConnectionPool)
	instances := dbcommon.NewGormStore(mesh.InstanceKind, t.Name(), pool)
	apps := dbcommon.NewGormStore(mesh.ApplicationKind, t.Name(), pool)
	require.NoError(t, instances.Init(nil))
	require.NoError(t, apps.Init(nil))
	return instances, apps
}

type afterInstanceRead struct {
	store.ResourceStore
	store.ConditionalUpdater
	afterRead func()
}

func (s *afterInstanceRead) GetByKey(key string) (any, bool, error) {
	obj, found, err := s.ResourceStore.GetByKey(key)
	if found && s.afterRead != nil {
		run := s.afterRead
		s.afterRead = nil
		run()
	}
	return obj, found, err
}

func ordersPod() *mesh.RuntimeInstanceResource {
	pod := mesh.NewRuntimeInstanceResourceWithAttributes("orders-pod", "mesh")
	pod.Spec.AppName, pod.Spec.Ip, pod.Spec.RpcPort = "orders", "10.0.0.1", 20880
	pod.Spec.SourceEngineType, pod.Spec.WorkloadName = string(engine.Kubernetes), "orders-pod"
	return pod
}

func TestRuntimeMergeAfterRPCChange(t *testing.T) {
	for _, backend := range []string{"gorm", "memory"} {
		t.Run(backend, func(t *testing.T) {
			bus := syncBus(t)
			instances, _ := instanceStores(t, backend)
			rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
			rpc.Spec.RegisterTime = "original"
			require.NoError(t, instances.Add(mesh.FromRPCInstance(rpc)))
			st := &afterInstanceRead{ResourceStore: instances, ConditionalUpdater: instances.(store.ConditionalUpdater)}
			st.afterRead = func() {
				rpc.Spec.RegisterTime = "new registration"
				require.NoError(t, instances.Update(mesh.FromRPCInstance(rpc)))
			}
			pod := ordersPod()
			runtimeSub := enginesub.NewRuntimeInstanceEventSubscriber(st, bus)
			require.NoError(t, runtimeSub.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, nil, pod)))
			obj, found, err := instances.GetByKey(rpc.ResourceKey())
			require.NoError(t, err)
			require.True(t, found)
			instance := obj.(*mesh.InstanceResource)
			require.Equal(t, "orders-pod", instance.Spec.WorkloadName)
			require.Equal(t, "new registration", instance.Spec.RegisterTime)
		})
	}
}

func TestRuntimeMergeAfterDeferredInstanceDelete(t *testing.T) {
	for _, backend := range []string{"gorm", "memory"} {
		t.Run(backend, func(t *testing.T) {
			bus := syncBus(t)
			instances, apps := instanceStores(t, backend)
			rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
			rpc.Spec.RegisterTime = "registered"
			require.NoError(t, instances.Add(mesh.FromRPCInstance(rpc)))
			app := subscriber.BuildAppResource("mesh", "orders", 1)
			require.NoError(t, apps.Add(app))
			require.NoError(t, bus.Subscribe(subscriber.NewInstanceEventSubscriber(apps, instances, bus)))
			require.NoError(t, bus.Subscribe(subscriber.NewRPCInstanceEventSubscriber(instances, nil, bus, &engine.Config{})))
			// Commit discovery's delete between Engine's read and merge.
			st := &afterInstanceRead{ResourceStore: instances, ConditionalUpdater: instances.(store.ConditionalUpdater)}
			st.afterRead = func() {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				require.NoError(t, bus.(events.InitialEmitter).SendInitial(ctx, events.NewResourceChangedEvent(cache.Deleted, rpc, nil)))
				require.Empty(t, instances.ListKeys())
				obj, found, err := apps.GetByKey(app.ResourceKey())
				require.NoError(t, err)
				require.True(t, found)
				require.Zero(t, obj.(*mesh.ApplicationResource).Spec.InstanceCount)
			}
			pod := ordersPod()
			runtimeSub := enginesub.NewRuntimeInstanceEventSubscriber(st, bus)
			require.NoError(t, runtimeSub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, pod)))
			require.Nil(t, st.afterRead)
			obj, found, err := instances.GetByKey(rpc.ResourceKey())
			require.NoError(t, err)
			require.True(t, found)
			instance := obj.(*mesh.InstanceResource)
			require.Equal(t, "orders-pod", instance.Spec.WorkloadName)
			require.False(t, mesh.HasRPCInstanceSource(instance))
			require.Eventually(t, func() bool {
				current, ok, err := apps.GetByKey(app.ResourceKey())
				return err == nil && ok && current.(*mesh.ApplicationResource).Spec.InstanceCount == 1
			}, 5*time.Second, time.Millisecond)
		})
	}
}

func TestRuntimeMergeDuringDeferredInstanceDelete(t *testing.T) {
	for _, backend := range []string{"gorm", "memory"} {
		t.Run(backend, func(t *testing.T) {
			bus := syncBus(t)
			instances, apps := instanceStores(t, backend)
			rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
			rpc.Spec.RegisterTime = "registered"
			require.NoError(t, instances.Add(mesh.FromRPCInstance(rpc)))
			app := subscriber.BuildAppResource("mesh", "orders", 1)
			require.NoError(t, apps.Add(app))
			paused := &pausedRPCSubscriber{
				Subscriber: subscriber.NewInstanceEventSubscriber(apps, instances, bus),
				entered:    make(chan struct{}), resume: make(chan struct{}), done: make(chan struct{}),
			}
			require.NoError(t, bus.Subscribe(paused))
			require.NoError(t, bus.Subscribe(subscriber.NewRPCInstanceEventSubscriber(instances, nil, bus, &engine.Config{})))
			resume := sync.OnceFunc(func() { close(paused.resume) })
			t.Cleanup(resume)
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- bus.(events.InitialEmitter).SendInitial(ctx, events.NewResourceChangedEvent(cache.Deleted, rpc, nil))
			}()
			awaitCatalogSignal(t, paused.entered, "instance count update")
			pod := ordersPod()
			runtimeSub := enginesub.NewRuntimeInstanceEventSubscriber(instances, bus)
			require.NoError(t, runtimeSub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, pod)))
			resume()
			require.NoError(t, <-done)
			obj, found, err := instances.GetByKey(rpc.ResourceKey())
			require.NoError(t, err)
			require.True(t, found, "deferred deletion must preserve the runtime instance")
			instance := obj.(*mesh.InstanceResource)
			require.Equal(t, "orders-pod", instance.Spec.WorkloadName)
			require.False(t, mesh.HasRPCInstanceSource(instance))
			obj, found, err = apps.GetByKey(app.ResourceKey())
			require.NoError(t, err)
			require.True(t, found)
			require.EqualValues(t, 1, obj.(*mesh.ApplicationResource).Spec.InstanceCount)
		})
	}
}

func TestNacosWatchUpdateWaitsForRPCDelete(t *testing.T) {
	bus := syncBus(t)
	rpcs, db := rpcDatabase(t)
	le := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "local")
	require.NoError(t, le.EnsureTable())
	require.True(t, le.TryAcquire(t.Context()))
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, rpcs.Add(rpc))
	router := catalogTestRouter{mesh.RPCInstanceKind: rpcs, mesh.LifecycleEventKind: syncStore(t, mesh.LifecycleEventKind)}
	nacos := subscriber.NewNacosServiceEventSubscriber(bus, router)
	paused := &pausedRPCSubscriber{Subscriber: &rpcRecorder{}, entered: make(chan struct{}), resume: make(chan struct{}), done: make(chan struct{})}
	require.NoError(t, bus.Subscribe(paused))
	resume := sync.OnceFunc(func() { close(paused.resume) })
	t.Cleanup(resume)
	old := mesh.NewNacosServiceResourceWithAttributes("orders", "mesh")
	old.Spec.Instances = []*meshproto.NacosInstance{{Ip: "10.0.0.1", Port: 20880}}
	empty := mesh.NewNacosServiceResourceWithAttributes("orders", "mesh")
	event := events.NewResourceChangedEvent(cache.Updated, old, empty)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- nacos.ProcessEvent(events.WithWriteGuard(ctx, event, le.CheckWrite)) }()
	awaitCatalogSignal(t, paused.entered, "derived RPC delete")
	require.Equal(t, []string{rpc.ResourceKey()}, rpcs.ListKeys())
	resume()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Empty(t, rpcs.ListKeys())
}

func TestWatchDeleteReplayedAfterLeaderChange(t *testing.T) {
	rpcs, db := rpcDatabase(t)
	pool := rpcs.Pool().(*dbcommon.ConnectionPool)
	instances := dbcommon.NewGormStore(mesh.InstanceKind, t.Name(), pool)
	apps := dbcommon.NewGormStore(mesh.ApplicationKind, t.Name(), pool)
	require.NoError(t, instances.Init(nil))
	require.NoError(t, apps.Init(nil))
	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	factory := &termFactory{lists: make(chan *catalogTestLW, 2), rpc: true}
	RegisterListWatcherFactory(factory)
	paused := &pausedRPCSubscriber{entered: make(chan struct{}), resume: make(chan struct{}), done: make(chan struct{})}
	replica := func(id string) *discoveryComponent {
		bus := syncBus(t)
		var rpcSub events.Subscriber = subscriber.NewRPCInstanceEventSubscriber(instances, nil, bus, &engine.Config{})
		if id == "old" {
			paused.Subscriber = rpcSub
			rpcSub = paused
		}
		d := &discoveryComponent{
			configs:             []*discoverycfg.Config{{ID: "mesh", Type: "catalog-test"}},
			storeRouter:         catalogTestRouter{mesh.RPCInstanceKind: rpcs},
			eventBus:            bus,
			needsLeaderElection: true,
			subscribers:         []events.Subscriber{rpcSub, subscriber.NewInstanceEventSubscriber(apps, instances, bus)},
		}
		d.leaderElection = leader.NewLeaderElection(db, runtime.ResourceDiscovery, id, leader.WithSyncCheck(d.localSynced))
		d.started.Store(true)
		return d
	}
	old, next := replica("old"), replica("new")
	resume := sync.OnceFunc(func() { close(paused.resume) })
	t.Cleanup(resume)
	require.NoError(t, old.leaderElection.EnsureTable())
	acquire := func(d *discoveryComponent) *catalogTestLW {
		t.Helper()
		require.True(t, d.leaderElection.TryAcquire(t.Context()))
		d.startTerm()
		t.Cleanup(d.stopTerm)
		select {
		case lw := <-factory.lists:
			close(lw.allowList)
			awaitCatalogSignal(t, lw.watchStarted, "RPC watch")
			require.Eventually(t, d.localSynced, 5*time.Second, time.Millisecond)
			require.True(t, d.leaderElection.Renew(t.Context()))
			return lw
		case <-time.After(5 * time.Second):
			t.Fatal("missing RPC watcher")
			return nil
		}
	}
	lw := acquire(old)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	lw.watcher.Add(rpc)
	countIs := func(want int64) bool {
		app, ok, err := apps.GetByKey(model.BuildResourceKey("mesh", "orders"))
		return err == nil && ok && app.(*mesh.ApplicationResource).Spec.InstanceCount == want
	}
	require.Eventually(t, func() bool { return countIs(1) }, 5*time.Second, 10*time.Millisecond)
	lw.watcher.Delete(rpc)
	awaitCatalogSignal(t, paused.entered, "old leader's async delete")
	require.Equal(t, []string{rpc.ResourceKey()}, rpcs.ListKeys())
	old.stopTerm()
	old.leaderElection.Release(t.Context())
	acquire(next)
	requireBothReady(t, next, old)
	require.Empty(t, instances.ListKeys(), "the new leader must replay the interrupted watch delete")
	require.Empty(t, rpcs.ListKeys())
	require.True(t, countIs(0))
	resume()
	awaitCatalogSignal(t, paused.done, "old subscriber shutdown")
	require.True(t, countIs(0))
}

func TestInitialInventoryRetriesBeforePublishingSync(t *testing.T) {
	bus := syncBus(t)
	rpcs, db := rpcDatabase(t)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, rpcs.Add(rpc))
	var recovered atomic.Bool
	var failures atomic.Int32
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_inventory", func(tx *gorm.DB) {
		if tx.Statement.Table != (leader.LeaderLease{}).TableName() && !recovered.Load() {
			failures.Add(1)
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	deleting, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	require.NoError(t, bus.Subscribe(&blockedRPCDelete{deleting: deleting, release: release}))

	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	factory := &termFactory{lists: make(chan *catalogTestLW, 1), rpc: true}
	RegisterListWatcherFactory(factory)
	d := &discoveryComponent{
		configs:             []*discoverycfg.Config{{ID: "mesh", Type: "catalog-test"}},
		storeRouter:         catalogTestRouter{mesh.RPCInstanceKind: rpcs},
		eventBus:            bus,
		needsLeaderElection: true,
	}
	follower := startElection(t, db, d)
	t.Cleanup(resume)
	select {
	case lw := <-factory.lists:
		close(lw.allowList)
	case <-time.After(5 * time.Second):
		t.Fatal("missing RPC list")
	}
	checkNotReady := func() {
		t.Helper()
		for _, replica := range []*discoveryComponent{d, follower} {
			ready, err := replica.IsReady(t.Context())
			require.NoError(t, err)
			require.False(t, ready)
		}
	}
	require.Eventually(t, func() bool { return failures.Load() >= 2 }, 8*time.Second, 10*time.Millisecond)
	require.Never(t, d.localSynced, 300*time.Millisecond, 10*time.Millisecond)
	checkNotReady()
	recovered.Store(true)
	awaitCatalogSignal(t, deleting, "stale RPC deletion")
	checkNotReady()
	resume()
	requireBothReady(t, d, follower)
	keys, err := rpcs.ListMeshKeys("mesh")
	require.NoError(t, err)
	require.Empty(t, keys)
}

// Block before the source transaction so the probe can use the same SQLite connection.
type blockedRPCDelete struct {
	rpcRecorder
	deleting, release chan struct{}
}

func (s *blockedRPCDelete) ProcessEvent(event events.Event) error {
	if event.Type() == cache.Deleted {
		close(s.deleting)
		<-s.release
	}
	return nil
}

func TestFollowerRejectsLeaseExpiredDuringQuery(t *testing.T) {
	db := leaseDB(t)
	peer := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "peer",
		leader.WithLeaseDuration(100*time.Millisecond), leader.WithSyncCheck(func() bool { return true }))
	require.NoError(t, peer.EnsureTable())
	require.True(t, peer.TryAcquire(t.Context()))
	require.True(t, peer.Renew(t.Context()))
	follower := &discoveryComponent{needsLeaderElection: true,
		leaderElection: leader.NewLeaderElection(db, runtime.ResourceDiscovery, "follower")}
	follower.started.Store(true)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:slow_query", func(*gorm.DB) {
		time.Sleep(160 * time.Millisecond)
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	ready, err := follower.IsReady(ctx)
	require.NoError(t, err)
	require.NoError(t, ctx.Err())
	require.False(t, ready)
}

func TestExpiredLeaderNotReadyDuringBlockedRenewal(t *testing.T) {
	rpcs, db := rpcDatabase(t)
	ctx := t.Context()
	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	factory := &termFactory{lists: make(chan *catalogTestLW, 2), rpc: true}
	RegisterListWatcherFactory(factory)
	newReplica := func(id string, ttl time.Duration) *discoveryComponent {
		replica := &discoveryComponent{
			configs:             []*discoverycfg.Config{{ID: "mesh", Type: "catalog-test"}},
			storeRouter:         catalogTestRouter{mesh.RPCInstanceKind: rpcs},
			eventBus:            &catalogTestBus{ch: make(chan events.Event, 2)},
			needsLeaderElection: true,
		}
		replica.leaderElection = leader.NewLeaderElection(db, runtime.ResourceDiscovery, id,
			leader.WithLeaseDuration(ttl), leader.WithSyncCheck(replica.localSynced))
		replica.started.Store(true)
		return replica
	}
	startWatch := func(replica *discoveryComponent) *catalogTestLW {
		t.Helper()
		replica.startTerm()
		t.Cleanup(replica.stopTerm)
		select {
		case lw := <-factory.lists:
			close(lw.allowList)
			awaitCatalogSignal(t, lw.watchStarted, "RPC watch")
			require.Eventually(t, replica.localSynced, 3*time.Second, time.Millisecond)
			return lw
		case <-time.After(3 * time.Second):
			t.Fatal("missing RPC watcher")
			return nil
		}
	}
	d := newReplica("old", time.Second)
	next := newReplica("new", time.Minute)
	local, peer := d.leaderElection, next.leaderElection
	require.NoError(t, local.EnsureTable())
	require.True(t, local.TryAcquire(ctx))
	var lease leader.LeaderLease
	require.NoError(t, db.First(&lease).Error)
	lw := startWatch(d)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	lw.watcher.Add(rpc)
	delayed := nextCatalogEvent(t, d.eventBus.(*catalogTestBus).ch)
	require.Equal(t, []string{rpc.ResourceKey()}, rpcs.ListKeys())
	ready, err := d.IsReady(ctx)
	require.NoError(t, err)
	require.True(t, ready)

	entered, release, done := make(chan context.Context, 1), make(chan struct{}), make(chan struct{})
	var blocked atomic.Bool
	require.NoError(t, db.Callback().Update().Before("gorm:begin_transaction").Register("test:block_renew", func(tx *gorm.DB) {
		if blocked.CompareAndSwap(false, true) {
			entered <- tx.Statement.Context
			<-release // Simulate a driver that ignores cancellation.
		}
	}))
	go func() { defer close(done); local.Renew(ctx) }()
	t.Cleanup(func() { close(release); awaitCatalogSignal(t, done, "renewal return") })
	var renewal context.Context
	select {
	case renewal = <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("renewal did not start")
	}
	time.Sleep(time.Until(lease.ExpiresAt) + 10*time.Millisecond)
	require.True(t, peer.TryAcquire(ctx))
	ready, err = d.IsReady(ctx)
	require.NoError(t, err)
	require.False(t, ready, "the old leader's local sync cannot qualify the new lease")
	require.False(t, local.IsLeader())
	deadline, ok := renewal.Deadline()
	require.True(t, ok)
	require.False(t, deadline.After(lease.ExpiresAt))

	// The driver is still blocked. The new leader completes an empty list
	// and publishes its own sync marker without waiting for the old replica.
	startWatch(next)
	require.True(t, peer.Renew(ctx))
	require.Eventually(t, lw.watcher.IsStopped, time.Second, time.Millisecond)
	require.False(t, d.localSynced())
	require.Empty(t, rpcs.ListKeys())
	instances := dbcommon.NewGormStore(mesh.InstanceKind, t.Name(), rpcs.Pool().(*dbcommon.ConnectionPool))
	require.NoError(t, instances.Init(nil))
	sub := subscriber.NewRPCInstanceEventSubscriber(instances, nil, d.eventBus, &engine.Config{})
	require.ErrorIs(t, sub.ProcessEvent(delayed), context.Canceled)
	require.Empty(t, instances.ListKeys())
	require.Empty(t, rpcs.ListKeys())
	ready, err = local.HasSyncedPeer(ctx)
	require.NoError(t, err)
	require.True(t, ready)
	ready, err = d.IsReady(ctx)
	require.NoError(t, err)
	require.False(t, ready)
}

func TestLeaseGuardRollsBackStaleWrites(t *testing.T) {
	rpcs, db := rpcDatabase(t)
	ctx := t.Context()
	local := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "old")
	require.NoError(t, local.EnsureTable())
	require.True(t, local.TryAcquire(ctx))
	term := &discoveryTerm{stop: make(chan struct{})}
	d := &discoveryComponent{leaderElection: local}
	d.active.Store(term)
	scoped := store.GuardWrites(rpcs, d.termOptions(term).WriteGuard)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, scoped.Add(rpc))
	require.True(t, local.Renew(ctx))
	require.NoError(t, scoped.Update(rpc))

	// A competing lease is already committed, but the local deadline
	// hasn't elapsed yet. Only the in-transaction check can catch this.
	expireTerm(t, db)
	peer := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "new")
	require.True(t, peer.TryAcquire(ctx))
	require.True(t, local.IsLeader())
	require.Error(t, scoped.Delete(rpc))
	require.Error(t, scoped.Add(mesh.ToRPCInstance("mesh", "orders", "10.0.0.2", 20880, nil)))
	require.Equal(t, []string{rpc.ResourceKey()}, rpcs.ListKeys())
	keys, err := rpcs.IndexKeys(index.ByMeshIndex, "mesh")
	require.NoError(t, err)
	require.Equal(t, []string{rpc.ResourceKey()}, keys)

	peer.Release(ctx)
	require.True(t, local.TryAcquire(ctx))
	d.stopTerm()
	d.active.Store(&discoveryTerm{stop: make(chan struct{})})
	require.ErrorIs(t, scoped.Delete(rpc), context.Canceled)
	require.NoError(t, store.GuardWrites(rpcs, d.termOptions(d.active.Load()).WriteGuard).Delete(rpc))
}
