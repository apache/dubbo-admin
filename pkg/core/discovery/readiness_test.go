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
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	logcfg "github.com/apache/dubbo-admin/pkg/config/log"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/leader"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

func leaseDB(t *testing.T) *gorm.DB {
	t.Helper()
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })

	return db
}

func TestDiscoveryReadinessWithLeaderElection(t *testing.T) {
	db := leaseDB(t)
	ctx := context.Background()
	synced := false
	local := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "local")
	peer := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "peer", leader.WithSyncCheck(func() bool { return synced }))
	other := leader.NewLeaderElection(db, runtime.ResourceEngine, "other")
	d := &discoveryComponent{leaderElection: local, needsLeaderElection: true}
	require.NoError(t, local.EnsureTable())
	check := func(want bool) {
		t.Helper()
		ready, err := d.IsReady(ctx)
		require.NoError(t, err)
		require.Equal(t, want, ready)
	}

	d.started.Store(true)
	check(false)
	require.True(t, other.TryAcquire(ctx))
	check(false)
	require.True(t, peer.TryAcquire(ctx))
	check(false)
	synced = true
	require.True(t, peer.Renew(ctx))
	check(true)
	require.True(t, peer.Renew(ctx))
	check(true)
	peer.Release(ctx)
	check(false)
	require.True(t, peer.TryAcquire(ctx))
	check(false) // the same holder must sync again after reacquisition
	peer.Release(ctx)
	require.True(t, local.TryAcquire(ctx))
	check(false)
	local.Release(ctx)
	check(false)

	// A failed renewal can leave a self-held lease in the shared database.
	require.NoError(t, db.Model(&leader.LeaderLease{}).Where("component = ?", runtime.ResourceDiscovery).
		Updates(map[string]any{"expires_at": time.Now().Add(time.Minute), "synced_version": gorm.Expr("version")}).Error)
	check(false)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ready, err := d.IsReady(canceled)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, ready)
}

type termFactory struct {
	catalogTestFactory
	lists chan *catalogTestLW
	rpc   bool
}

func (f *termFactory) NewListWatchers(*discoverycfg.Config) ([]controller.ResourceListerWatcher, error) {
	lw := &catalogTestLW{
		listStarted: make(chan struct{}), allowList: make(chan struct{}),
		watchStarted: make(chan struct{}), watcher: watch.NewRaceFreeFake(),
	}
	f.lists <- lw
	if f.rpc {
		return []controller.ResourceListerWatcher{&rpcList{lw}}, nil
	}
	return []controller.ResourceListerWatcher{lw}, nil
}

func TestDiscoveryReacquiresAndResyncs(t *testing.T) {
	db := leaseDB(t)
	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	factory := &termFactory{lists: make(chan *catalogTestLW, 3)}
	RegisterListWatcherFactory(factory)

	rs := memory.NewMemoryResourceStore(meshresource.ServiceProviderMetadataKind)
	require.NoError(t, rs.Init(nil))
	d := &discoveryComponent{
		configs:             []*discoverycfg.Config{{Type: "catalog-test", ID: "mesh"}},
		eventBus:            &catalogTestBus{},
		storeRouter:         catalogTestRouter{meshresource.ServiceProviderMetadataKind: rs},
		needsLeaderElection: true,
	}
	follower := startElection(t, db, d)
	ctx := context.Background()
	for term := 1; term <= 2; term++ {
		var lw *catalogTestLW
		select {
		case lw = <-factory.lists:
		case <-time.After(5 * time.Second):
			t.Fatal("expected a fresh list watcher", term)
		}
		release := sync.OnceFunc(func() { close(lw.allowList) })
		t.Cleanup(release)
		awaitCatalogSignal(t, lw.listStarted, "initial list")
		for _, replica := range []*discoveryComponent{d, follower} {
			ready, err := replica.IsReady(ctx)
			require.NoError(t, err)
			require.False(t, ready, "blocked initial list, term %d", term)
		}
		release()
		requireBothReady(t, d, follower)
		if term == 1 {
			// Force a renewal conflict and let this replica win the next term.
			expireTerm(t, db)
			require.Eventually(t, lw.watcher.IsStopped, 5*time.Second, 10*time.Millisecond)
		}
	}
}

func startElection(t *testing.T, db *gorm.DB, d *discoveryComponent) *discoveryComponent {
	t.Helper()
	d.leaderElection = leader.NewLeaderElection(db, runtime.ResourceDiscovery, "leader",
		leader.WithSyncCheck(d.localSynced), leader.WithAcquireRetryInterval(50*time.Millisecond),
		leader.WithRenewInterval(100*time.Millisecond))
	require.NoError(t, d.leaderElection.EnsureTable())
	follower := &discoveryComponent{needsLeaderElection: true,
		leaderElection: leader.NewLeaderElection(db, runtime.ResourceDiscovery, "follower")}
	follower.started.Store(true)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); d.Start(nil, stop) }()
	t.Cleanup(func() {
		close(stop)
		awaitCatalogSignal(t, done, "election shutdown")
	})
	return follower
}

func expireTerm(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Model(&leader.LeaderLease{}).Where("component = ?", runtime.ResourceDiscovery).
		Updates(map[string]any{"version": gorm.Expr("version + 1"), "expires_at": time.Now().Add(-time.Second)}).Error)
}

func requireBothReady(t *testing.T, d, follower *discoveryComponent) {
	t.Helper()
	assert.EventuallyWithT(t, func(check *assert.CollectT) {
		for _, replica := range []*discoveryComponent{d, follower} {
			ready, err := replica.IsReady(t.Context())
			require.NoError(check, err)
			require.True(check, ready)
		}
	}, 5*time.Second, 10*time.Millisecond)
}

type rpcList struct{ *catalogTestLW }

func (*rpcList) ResourceKind() model.ResourceKind { return meshresource.RPCInstanceKind }
func (lw *rpcList) List(metav1.ListOptions) (k8sruntime.Object, error) {
	<-lw.allowList
	return meshresource.NewRPCInstanceResourceListWithItems(), nil
}

type failingDerivedStore struct {
	store.ResourceStore
	failed chan struct{}
	fail   atomic.Bool
}

func (s *failingDerivedStore) Delete(obj any) error {
	if s.fail.Load() {
		select {
		case s.failed <- struct{}{}:
		default:
		}
		return errors.New("instance write failed")
	}
	return s.ResourceStore.Delete(obj)
}

func TestReelectionReplaysInterruptedRPCDelete(t *testing.T) {
	bus := syncBus(t)
	rpcStore := syncStore(t, meshresource.RPCInstanceKind)
	instances := &failingDerivedStore{ResourceStore: syncStore(t, meshresource.InstanceKind), failed: make(chan struct{}, 1)}
	apps := syncStore(t, meshresource.ApplicationKind)
	rpc := meshresource.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, rpcStore.Add(rpc))
	require.NoError(t, instances.Add(meshresource.FromRPCInstance(rpc)))
	application := subscriber.BuildAppResource("mesh", "orders", 1)
	require.NoError(t, apps.Add(application))
	require.NoError(t, bus.Subscribe(subscriber.NewRPCInstanceEventSubscriber(instances, nil, bus, nil)))
	require.NoError(t, bus.Subscribe(subscriber.NewInstanceEventSubscriber(apps, instances, bus)))
	instances.fail.Store(true)
	db := leaseDB(t)
	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	factory := &termFactory{lists: make(chan *catalogTestLW, 2), rpc: true}
	RegisterListWatcherFactory(factory)
	d := &discoveryComponent{
		configs:             []*discoverycfg.Config{{ID: "mesh", Type: "catalog-test"}},
		storeRouter:         catalogTestRouter{meshresource.RPCInstanceKind: rpcStore},
		eventBus:            bus,
		needsLeaderElection: true,
	}
	follower := startElection(t, db, d)
	for term := 1; term <= 2; term++ {
		var lw *catalogTestLW
		select {
		case lw = <-factory.lists:
		case <-time.After(5 * time.Second):
			t.Fatal("missing RPC list for term", term)
		}
		close(lw.allowList)
		awaitCatalogSignal(t, instances.failed, "failed derived deletion")
		for _, replica := range []*discoveryComponent{d, follower} {
			ready, err := replica.IsReady(t.Context())
			require.NoError(t, err)
			require.False(t, ready)
		}
		require.Len(t, rpcStore.ListKeys(), 1, "source must survive an interrupted deletion")
		require.Len(t, instances.ListKeys(), 1)
		if term == 1 {
			expireTerm(t, db)
			require.Eventually(t, lw.watcher.IsStopped, 5*time.Second, 10*time.Millisecond)
		}
	}
	instances.fail.Store(false)
	requireBothReady(t, d, follower)
	require.Empty(t, rpcStore.ListKeys())
	require.Empty(t, instances.ListKeys())
	result, ok, err := apps.GetByKey(application.ResourceKey())
	require.NoError(t, err)
	require.True(t, ok)
	require.Zero(t, result.(*meshresource.ApplicationResource).Spec.InstanceCount)
}
