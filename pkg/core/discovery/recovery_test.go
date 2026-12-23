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
	"k8s.io/client-go/tools/cache"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/leader"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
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
	calls atomic.Int32
	added atomic.Int32
}

func (*rpcRecorder) ResourceKind() model.ResourceKind { return mesh.RPCInstanceKind }
func (*rpcRecorder) Name() string                     { return "rpc-recorder" }
func (*rpcRecorder) AsyncEnabled() bool               { return true }
func (r *rpcRecorder) ProcessEvent(event events.Event) error {
	r.calls.Add(1)
	if event.Type() == cache.Added {
		r.added.Add(1)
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

func TestInitialInventoryRetriesBeforePublishingSync(t *testing.T) {
	bus := syncBus(t)
	rpcs, db := rpcDatabase(t)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, rpcs.Add(rpc))
	var recovered atomic.Bool
	var failures atomic.Int32
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_inventory", func(tx *gorm.DB) {
		if !recovered.Load() {
			failures.Add(1)
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	deleting, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	require.NoError(t, db.Callback().Delete().Before("gorm:begin_transaction").Register("test:hold_delete", syncFirstDelete(deleting, release)))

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
	follower := startElection(t, leaseDB(t), d)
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

func syncFirstDelete(deleting chan struct{}, release <-chan struct{}) func(*gorm.DB) {
	var once sync.Once
	return func(*gorm.DB) { once.Do(func() { close(deleting); <-release }) }
}

func TestExpiredLeaderNotReadyDuringBlockedRenewal(t *testing.T) {
	db := leaseDB(t)
	ctx := t.Context()
	local := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "old", leader.WithLeaseDuration(500*time.Millisecond))
	peer := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "new")
	require.NoError(t, local.EnsureTable())
	require.True(t, local.TryAcquire(ctx))
	var lease leader.LeaderLease
	require.NoError(t, db.First(&lease).Error)
	d := &discoveryComponent{leaderElection: local, needsLeaderElection: true}
	d.started.Store(true)
	d.subscribed.Store(true)
	term := &discoveryTerm{}
	term.started.Store(true)
	d.active.Store(term)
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
}
