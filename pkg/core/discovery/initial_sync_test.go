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

	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/config/app"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	logcfg "github.com/apache/dubbo-admin/pkg/config/log"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/discovery/nacos2/listerwatcher"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

func syncBus(t *testing.T) events.EventBusComponent {
	t.Helper()
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	builder, err := runtime.BuilderFor(t.Context(), app.AdminConfig{})
	require.NoError(t, err)
	bus := events.NewEventBus()
	require.NoError(t, bus.Init(builder))
	require.NoError(t, bus.Start(nil, nil))
	t.Cleanup(bus.(runtime.GracefulComponent).WaitForDone)
	return bus
}

func syncStore(t *testing.T, kind model.ResourceKind) store.ResourceStore {
	t.Helper()
	rs := memory.NewMemoryResourceStore(kind)
	require.NoError(t, rs.Init(nil))
	return rs
}

func runInitialList(t *testing.T, list k8sruntime.Object, bus events.Emitter, rs store.ResourceStore) (controller.Informer, *watch.RaceFreeFakeWatcher, func()) {
	t.Helper()
	watcher := watch.NewRaceFreeFake()
	lw := &cache.ListWatch{
		ListFunc:  func(metav1.ListOptions) (k8sruntime.Object, error) { return list, nil },
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return watcher, nil },
	}
	informer := controller.NewInformerWithOptions(lw, bus, rs, keyFunc, controller.Options{RequireInitialSync: true})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); informer.Run(stop) }()
	shutdown := sync.OnceFunc(func() {
		close(stop)
		awaitCatalogSignal(t, done, "initial list shutdown")
	})
	t.Cleanup(shutdown)
	return informer, watcher, shutdown
}

func TestInvalidInitialMetadataRecoversOnWatch(t *testing.T) {
	bus := syncBus(t)
	raw := syncStore(t, mesh.ZKMetadataKind)
	providers := syncStore(t, mesh.ServiceProviderMetadataKind)
	router := catalogTestRouter{mesh.ServiceProviderMetadataKind: providers, mesh.LifecycleEventKind: syncStore(t, mesh.LifecycleEventKind)}
	require.NoError(t, bus.Subscribe(subscriber.NewZKMetadataEventSubscriber(bus, router)))
	invalid := func(path string) *mesh.ZKMetadataResource {
		node := mesh.NewZKMetadataResourceWithAttributes(path, "zk")
		node.Spec.NodePath = path
		node.Spec.NodeData = "{"
		return node
	}
	first := invalid("/dubbo/metadata/service/provider/one")
	second := invalid("/dubbo/metadata/service/provider/two")
	informer, watcher, _ := runInitialList(t, mesh.NewZKMetadataResourceListWithItems(first, second), bus, raw)
	require.Eventually(t, func() bool { return len(raw.ListKeys()) == 2 }, 5*time.Second, time.Millisecond)
	require.Never(t, informer.HasSynced, 200*time.Millisecond, time.Millisecond)
	fixed := first.DeepCopyObject().(*mesh.ZKMetadataResource)
	fixed.Spec.NodeData = `{"canonicalName":"service","parameters":{"application":"one"}}`
	watcher.Modify(fixed)
	require.Eventually(t, func() bool { return len(providers.ListKeys()) == 1 }, 5*time.Second, time.Millisecond)
	require.False(t, informer.HasSynced(), "second invalid key still outstanding")
	watcher.Delete(second)
	require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
	require.Equal(t, []string{first.ResourceKey()}, raw.ListKeys())
}

func TestInitialRPCReappearanceRestoresCount(t *testing.T) {
	bus := syncBus(t)
	rpcs := syncStore(t, mesh.RPCInstanceKind)
	instances := syncStore(t, mesh.InstanceKind)
	apps := syncStore(t, mesh.ApplicationKind)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, rpcs.Add(rpc))
	require.NoError(t, instances.Add(mesh.FromRPCInstance(rpc)))
	application := subscriber.BuildAppResource("mesh", "orders", 0)
	require.NoError(t, apps.Add(application))
	require.NoError(t, bus.Subscribe(subscriber.NewRPCInstanceEventSubscriber(instances, nil, bus, nil)))
	require.NoError(t, bus.Subscribe(subscriber.NewInstanceEventSubscriber(apps, instances, bus)))
	informer, _, _ := runInitialList(t, mesh.NewRPCInstanceResourceListWithItems(rpc), bus, rpcs)
	require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
	result, ok, err := apps.GetByKey(application.ResourceKey())
	require.NoError(t, err)
	require.True(t, ok)
	require.EqualValues(t, 1, result.(*mesh.ApplicationResource).Spec.InstanceCount)
}

type partialNamingClient struct {
	naming_client.INamingClient
	failed    chan struct{}
	recovered atomic.Bool
}

func (*partialNamingClient) GetAllServicesInfo(vo.GetAllServiceInfoParam) (nacosmodel.ServiceList, error) {
	return nacosmodel.ServiceList{Doms: []string{"orders", "payments"}}, nil
}

func (c *partialNamingClient) GetService(param vo.GetServiceParam) (nacosmodel.Service, error) {
	if param.ServiceName == "payments" && !c.recovered.Load() {
		select {
		case c.failed <- struct{}{}:
		default:
		}
		return nacosmodel.Service{}, context.DeadlineExceeded
	}
	return nacosmodel.Service{}, nil
}

func TestIncompleteNacosListDoesNotReplaceStore(t *testing.T) {
	bus := syncBus(t)
	rs := syncStore(t, mesh.NacosServiceKind)
	existing := mesh.NewNacosServiceResourceWithAttributes("payments", "mesh")
	require.NoError(t, rs.Add(existing))
	client := &partialNamingClient{failed: make(chan struct{}, 1)}
	nacos := listerwatcher.NewNacosServiceListerWatcher(&discoverycfg.Config{ID: "mesh"}, client)
	lw := &cache.ListWatch{
		ListFunc:  nacos.List,
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return watch.NewRaceFreeFake(), nil },
	}
	informer := controller.NewInformerWithOptions(lw, bus, rs, keyFunc, controller.Options{RequireInitialSync: true})
	stop := make(chan struct{})
	go informer.Run(stop)
	t.Cleanup(func() {
		close(stop)
		require.Eventually(t, informer.IsStopped, 5*time.Second, time.Millisecond)
	})
	awaitCatalogSignal(t, client.failed, "partial Nacos list")
	require.Never(t, informer.HasSynced, 250*time.Millisecond, time.Millisecond)
	require.Equal(t, []string{existing.ResourceKey()}, rs.ListKeys())
	client.recovered.Store(true)
	require.Eventually(t, informer.HasSynced, 8*time.Second, time.Millisecond)
	require.ElementsMatch(t, []string{"mesh/orders", "mesh/payments"}, rs.ListKeys())
}

type failWatchGet struct {
	store.ResourceStore
	fail atomic.Bool
}

func (st *failWatchGet) Get(obj any) (any, bool, error) {
	if st.fail.Swap(false) {
		return nil, false, context.DeadlineExceeded
	}
	return st.ResourceStore.Get(obj)
}

func TestWatchBatchDeleteAfterFailedUpdate(t *testing.T) {
	bus := syncBus(t)
	rpcs := &failWatchGet{ResourceStore: syncStore(t, mesh.RPCInstanceKind)}
	instances := syncStore(t, mesh.InstanceKind)
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	require.NoError(t, instances.Add(mesh.FromRPCInstance(rpc)))
	require.NoError(t, bus.Subscribe(subscriber.NewRPCInstanceEventSubscriber(instances, nil, bus, nil)))
	informer, _, _ := runInitialList(t, mesh.NewRPCInstanceResourceListWithItems(rpc), bus, rpcs)
	require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
	// Pop a single live batch without depending on reflector scheduling.
	fifo := cache.NewDeltaFIFOWithOptions(cache.DeltaFIFOOptions{KeyFunction: keyFunc})
	require.NoError(t, fifo.Replace(nil, ""))
	require.NoError(t, fifo.Update(rpc))
	require.NoError(t, fifo.Delete(rpc))
	rpcs.fail.Store(true)
	handler := informer.(interface{ HandleDeltas(any, bool) error })
	_, err := fifo.Pop(handler.HandleDeltas)
	require.NoError(t, err)
	require.False(t, rpcs.fail.Load())
	require.Empty(t, rpcs.ListKeys())
	require.Empty(t, instances.ListKeys())
}

func TestDiscoveryWaitsForFirstSuccessfulWatch(t *testing.T) {
	bus := syncBus(t)
	st := syncStore(t, mesh.RPCInstanceKind)
	failed := make(chan struct{}, 1)
	var recovered atomic.Bool
	watcher := watch.NewRaceFreeFake()
	lw := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
			return mesh.NewRPCInstanceResourceListWithItems(), nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) {
			if !recovered.Load() {
				select {
				case failed <- struct{}{}:
				default:
				}
				return nil, errors.New("temporary disconnect")
			}
			return watcher, nil
		},
	}
	informer := controller.NewInformerWithOptions(lw, bus, st, keyFunc, controller.Options{RequireInitialSync: true})
	stop := make(chan struct{})
	go informer.Run(stop)
	t.Cleanup(func() {
		close(stop)
		require.Eventually(t, informer.IsStopped, 5*time.Second, time.Millisecond)
	})
	awaitCatalogSignal(t, failed, "failed Watch after successful List")
	require.Never(t, informer.HasSynced, 300*time.Millisecond, time.Millisecond)
	recovered.Store(true)
	require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
	watcher.Add(mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil))
	require.Eventually(t, func() bool { return len(st.ListKeys()) == 1 }, 5*time.Second, time.Millisecond)
}

type slowAddStore struct {
	store.ResourceStore
	entered, release chan struct{}
}

func (s *slowAddStore) Add(obj any) error {
	close(s.entered)
	<-s.release
	return s.ResourceStore.Add(obj)
}

func TestFirstWatchRetryWaitsForRelistDelivery(t *testing.T) {
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	st := &slowAddStore{syncStore(t, mesh.RPCInstanceKind), make(chan struct{}), make(chan struct{})}
	bus := &initialBus{
		catalogTestBus: catalogTestBus{ch: make(chan events.Event, 1)},
		delivered:      make(chan struct{}), release: make(chan struct{}),
	}
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	var lists atomic.Int32
	watching := make(chan struct{})
	lw := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
			if lists.Add(1) == 1 {
				return mesh.NewRPCInstanceResourceListWithItems(), nil
			}
			return mesh.NewRPCInstanceResourceListWithItems(rpc), nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) {
			if lists.Load() == 1 {
				return nil, errors.New("first watch failed")
			}
			close(watching)
			return watch.NewRaceFreeFake(), nil
		},
	}
	scoped := &meshScopedStore{ResourceStore: st, mesh: "mesh"}
	informer := controller.NewInformerWithOptions(lw, bus, scoped, keyFunc, controller.Options{RequireInitialSync: true})
	stop := make(chan struct{})
	go informer.Run(stop)
	resume := sync.OnceFunc(func() { close(st.release) })
	t.Cleanup(func() {
		resume()
		close(stop)
		require.Eventually(t, informer.IsStopped, 5*time.Second, time.Millisecond)
	})
	awaitCatalogSignal(t, watching, "second Watch")
	awaitCatalogSignal(t, st.entered, "relisted Add")
	require.Never(t, informer.HasSynced, 150*time.Millisecond, time.Millisecond)
	resume()
	awaitCatalogSignal(t, bus.delivered, "relisted subscriber")
	require.Never(t, informer.HasSynced, 150*time.Millisecond, time.Millisecond)
	close(bus.release)
	require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
	require.Equal(t, []string{rpc.ResourceKey()}, st.ListKeys())
	require.Empty(t, bus.ch)
}

func TestRelistWaitsForInFlightAdd(t *testing.T) {
	bus := syncBus(t)
	st := &slowAddStore{syncStore(t, mesh.RPCInstanceKind), make(chan struct{}), make(chan struct{})}
	rpc := mesh.ToRPCInstance("mesh", "orders", "10.0.0.1", 20880, nil)
	relisted := make(chan struct{})
	var lists atomic.Int32
	lw := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
			switch lists.Add(1) {
			case 1:
				return mesh.NewRPCInstanceResourceListWithItems(rpc), nil
			case 2:
				close(relisted)
			}
			return mesh.NewRPCInstanceResourceListWithItems(), nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) {
			if lists.Load() == 1 {
				<-st.entered
				return nil, errors.New("first watch failed")
			}
			return watch.NewRaceFreeFake(), nil
		},
	}
	scoped := &meshScopedStore{ResourceStore: st, mesh: "mesh"}
	informer := controller.NewInformerWithOptions(lw, bus, scoped, keyFunc, controller.Options{RequireInitialSync: true})
	stop := make(chan struct{})
	go informer.Run(stop)
	resume := sync.OnceFunc(func() { close(st.release) })
	t.Cleanup(func() {
		resume()
		close(stop)
		require.Eventually(t, informer.IsStopped, 5*time.Second, time.Millisecond)
	})
	awaitCatalogSignal(t, relisted, "empty relist during Add")
	require.Never(t, informer.HasSynced, 100*time.Millisecond, time.Millisecond)
	resume()
	require.Eventually(t, func() bool {
		return informer.HasSynced() && len(st.ListKeys()) == 0
	}, 5*time.Second, time.Millisecond)
}

const validProvider = `{"canonicalName":"orders","parameters":{"application":"one"}}`

type providerConfigClient struct {
	config_client.IConfigClient
	invalid  chan struct{}
	repaired atomic.Bool
}

func (c *providerConfigClient) SearchConfig(vo.SearchConfigParam) (*nacosmodel.ConfigPage, error) {
	item := nacosmodel.ConfigItem{DataId: "provider", Content: validProvider}
	if !c.repaired.Load() {
		item.Content = "{"
		select {
		case c.invalid <- struct{}{}:
		default:
		}
	}
	return &nacosmodel.ConfigPage{TotalCount: 1, PageItems: []nacosmodel.ConfigItem{item}}, nil
}

func TestInvalidNacosProviderPreservesCatalogUntilRepair(t *testing.T) {
	bus := syncBus(t)
	providers := syncStore(t, mesh.ServiceProviderMetadataKind)
	services := syncStore(t, mesh.ServiceKind)
	apps := syncStore(t, mesh.ApplicationKind)
	require.NoError(t, bus.Subscribe(subscriber.NewServiceProviderMetadataEventSubscriber(apps, services, providers, bus)))
	provider := mesh.ToServiceProviderMetadataResource("mesh", "provider", validProvider)
	service := mesh.NewServiceResourceWithAttributes(mesh.BuildServiceIdentityKey("orders", "", ""), "mesh")
	require.NoError(t, providers.Add(provider))
	require.NoError(t, services.Add(service))
	client := &providerConfigClient{invalid: make(chan struct{}, 1)}
	nacos, err := listerwatcher.NewConfigListerWatcher(mesh.ServiceProviderMetadataKind, &discoverycfg.Config{ID: "mesh"},
		client, mesh.ToServiceProviderMetadataResource, false, "provider", "group")
	require.NoError(t, err)
	lw := &cache.ListWatch{
		ListFunc:  nacos.List,
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return watch.NewRaceFreeFake(), nil },
	}
	informer := controller.NewInformerWithOptions(lw, bus, providers, keyFunc, controller.Options{RequireInitialSync: true})
	stop := make(chan struct{})
	go informer.Run(stop)
	t.Cleanup(func() {
		close(stop)
		require.Eventually(t, informer.IsStopped, 5*time.Second, time.Millisecond)
	})
	awaitCatalogSignal(t, client.invalid, "malformed provider config")
	require.Never(t, informer.HasSynced, 250*time.Millisecond, time.Millisecond)
	require.Equal(t, []string{provider.ResourceKey()}, providers.ListKeys())
	require.Equal(t, []string{service.ResourceKey()}, services.ListKeys())
	client.repaired.Store(true)
	require.Eventually(t, informer.HasSynced, 8*time.Second, time.Millisecond)
	require.Equal(t, []string{provider.ResourceKey()}, providers.ListKeys())
	require.Equal(t, []string{service.ResourceKey()}, services.ListKeys())
	require.Equal(t, []string{"mesh/one"}, apps.ListKeys())
}

type failedLookup struct {
	store.ResourceStore
	calls   atomic.Int32
	missing bool
}

func (s *failedLookup) GetByKey(key string) (any, bool, error) {
	if s.calls.Add(1) == 1 {
		return nil, false, errors.New("temporary lookup failure")
	}
	if s.missing {
		return nil, false, nil
	}
	return s.ResourceStore.GetByKey(key)
}

func TestInitialTombstoneRetriesByKey(t *testing.T) {
	for _, missing := range []bool{false, true} {
		bus := syncBus(t)
		rs := &failedLookup{ResourceStore: syncStore(t, mesh.RPCInstanceKind), missing: missing}
		stale := mesh.NewRPCInstanceResourceWithAttributes("stale", "mesh")
		require.NoError(t, rs.Add(stale))
		informer, _, stop := runInitialList(t, mesh.NewRPCInstanceResourceListWithItems(), bus, rs)
		require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
		require.GreaterOrEqual(t, rs.calls.Load(), int32(2))
		if !missing {
			require.Empty(t, rs.ListKeys())
		}
		stop()
	}
}

type lostDeleteAck struct{ store.ResourceStore }

func (s lostDeleteAck) Delete(obj any) error {
	if err := s.ResourceStore.Delete(obj); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestInitialProviderDeleteWithLostAck(t *testing.T) {
	bus := syncBus(t)
	providers := lostDeleteAck{syncStore(t, mesh.ServiceProviderMetadataKind)}
	services := syncStore(t, mesh.ServiceKind)
	apps := syncStore(t, mesh.ApplicationKind)
	require.NoError(t, bus.Subscribe(subscriber.NewServiceProviderMetadataEventSubscriber(apps, services, providers, bus)))
	provider := mesh.NewServiceProviderMetadataResourceWithAttributes("provider", "mesh")
	provider.Spec.ServiceName = "orders"
	require.NoError(t, providers.Add(provider))
	service := mesh.NewServiceResourceWithAttributes(mesh.BuildServiceIdentityKey("orders", "", ""), "mesh")
	require.NoError(t, services.Add(service))
	informer, _, _ := runInitialList(t, mesh.NewServiceProviderMetadataResourceListWithItems(), bus, providers)
	require.Eventually(t, informer.HasSynced, 5*time.Second, time.Millisecond)
	require.Empty(t, providers.ListKeys())
	require.Empty(t, services.ListKeys())
}

type unstartedWatcher struct {
	catalogTestLW
	stopped chan struct{}
}

func (w *unstartedWatcher) Stop() { close(w.stopped) }

type failingMeshFactory struct {
	catalogTestFactory
	failed chan struct{}
}

func (f *failingMeshFactory) NewListWatchers(cfg *discoverycfg.Config) ([]controller.ResourceListerWatcher, error) {
	if cfg.ID == "second" {
		select {
		case f.failed <- struct{}{}:
		default:
		}
		return nil, errors.New("second mesh unavailable")
	}
	return []controller.ResourceListerWatcher{f.lw}, nil
}

func TestTermCleanupBeforeInformersRun(t *testing.T) {
	bus := syncBus(t)
	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	watcher := &unstartedWatcher{stopped: make(chan struct{})}
	factory := &failingMeshFactory{catalogTestFactory: catalogTestFactory{lw: watcher}, failed: make(chan struct{}, 1)}
	RegisterListWatcherFactory(factory)
	d := &discoveryComponent{
		configs:             []*discoverycfg.Config{{ID: "first", Type: "catalog-test"}, {ID: "second", Type: "catalog-test"}},
		storeRouter:         catalogTestRouter{mesh.ServiceProviderMetadataKind: syncStore(t, mesh.ServiceProviderMetadataKind)},
		eventBus:            bus,
		needsLeaderElection: true,
	}
	d.startTerm()
	t.Cleanup(d.stopTerm)
	awaitCatalogSignal(t, factory.failed, "second mesh initialization")
	require.False(t, d.localSynced())
	d.stopTerm()
	awaitCatalogSignal(t, watcher.stopped, "first mesh release")
}
