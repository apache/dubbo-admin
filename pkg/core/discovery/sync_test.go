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
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type normalizationStub struct {
	events.Subscriber
	process func(events.Event) error
}

func (s normalizationStub) ProcessEvent(e events.Event) error { return s.process(e) }

type emitterFunc func(events.Event)

func (f emitterFunc) Send(e events.Event) { f(e) }

type pollingListWatch struct{ *cache.ListWatch }

func (*pollingListWatch) SkipUnchanged(delta cache.DeltaType) bool { return delta == cache.Updated }

func TestSyncStateWaitsForNormalizationAndRecoversAfterReconciliation(t *testing.T) {
	st := memory.NewMemoryResourceStore(meshresource.NacosServiceKind)
	require.NoError(t, st.Init(nil))
	resource := meshresource.NewNacosServiceResourceWithAttributes("orders", "mesh-1")
	stream := watch.NewRaceFreeFake()
	defer stream.Stop()
	list := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
			return meshresource.NewNacosServiceResourceListWithItems(resource), nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return stream, nil },
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var failed atomic.Bool
	var processed atomic.Int32
	failed.Store(true)
	d := newDiscoveryComponent().(*discoveryComponent)
	d.mcpEnabled = true
	normalization := d.trackNormalization(normalizationStub{process: func(events.Event) error {
		processed.Add(1)
		if failed.Load() {
			close(entered)
			<-release
			return errors.New("metadata unavailable")
		}
		return nil
	}})
	require.False(t, normalization.AsyncEnabled())
	item := &watchedInformer{}
	item.health.Store(true)
	item.informer = controller.NewInformerWithOptions(&pollingListWatch{list},
		trackedEmitter{Emitter: emitterFunc(func(e events.Event) { _ = normalization.ProcessEvent(e) }), generation: &item.generation},
		st, keyFunc, controller.Options{ObserveListWatch: item.observe, NeedsSync: d.needsSync})
	d.watched = map[string][]*watchedInformer{"mesh-1": {item}}
	require.False(t, d.SyncState("mesh-1").InitialSyncComplete)
	stop := make(chan struct{})
	defer close(stop)
	go item.informer.Run(stop)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("normalization never started")
	}
	observed := make(chan SyncState, 1)
	go func() { observed <- d.SyncState("mesh-1") }()
	select {
	case <-observed:
		t.Fatal("initial synchronization completed before normalization")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	var state SyncState
	select {
	case state = <-observed:
	case <-time.After(3 * time.Second):
		t.Fatal("synchronization query deadlocked")
	}
	require.True(t, state.InitialSyncComplete)
	require.False(t, state.Healthy)
	require.False(t, d.SyncState("another-mesh").InitialSyncComplete)
	failed.Store(false)
	stream.Modify(resource)
	require.Eventually(t, func() bool { return d.SyncState("mesh-1").Healthy }, 3*time.Second, time.Millisecond)
	require.Greater(t, d.SyncState("mesh-1").Generation, state.Generation)

	// Three unchanged Naming polls after a successful retry must not write
	// again. A subsequent change serves as a barrier for the watch queue.
	for range 3 {
		stream.Modify(resource.DeepCopyObject())
	}
	changed := resource.DeepCopyObject().(*meshresource.NacosServiceResource)
	changed.Spec.ServiceKey = "orders"
	stream.Modify(changed)
	require.Eventually(t, func() bool {
		got, found, err := st.GetByKey(resource.ResourceKey())
		return err == nil && found && got.(*meshresource.NacosServiceResource).Spec.ServiceKey == "orders" && d.SyncState("mesh-1").Healthy
	}, 3*time.Second, time.Millisecond)
	require.EqualValues(t, 3, processed.Load(), "failed initial event, retry and actual change")
	item.health.Store(false)
	require.False(t, d.SyncState("mesh-1").Healthy)
	item.health.Store(true)
	require.True(t, d.SyncState("mesh-1").Healthy)
}

func TestNormalizationFailureIsScopedAndNeedsSameResourceToRecover(t *testing.T) {
	fail := true
	s := &trackedNormalization{Subscriber: normalizationStub{process: func(events.Event) error {
		if fail {
			return errors.New("offline")
		}
		return nil
	}}, failures: make(map[string]normalizationFailure)}
	first := meshresource.NewNacosServiceResourceWithAttributes("first", "mesh-1")
	second := meshresource.NewNacosServiceResourceWithAttributes("second", "mesh-1")
	require.Error(t, s.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, first)))
	require.False(t, s.healthy("mesh-1"))
	require.True(t, s.healthy("mesh-2"))
	fail = false
	require.NoError(t, s.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, second)))
	require.False(t, s.healthy("mesh-1"))
	require.NoError(t, s.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, first, nil)))
	require.True(t, s.healthy("mesh-1"))
}

func TestDiscoveryRelistDeletesOnlyWithinMesh(t *testing.T) {
	st := memory.NewMemoryResourceStore(meshresource.ZKMetadataKind)
	require.NoError(t, st.Init(nil))
	kept := meshresource.NewZKMetadataResourceWithAttributes("/dubbo/metadata/example/provider/kept", "mesh-a")
	stale := meshresource.NewZKMetadataResourceWithAttributes("/dubbo/metadata/example/provider/stale", "mesh-a")
	otherMesh := meshresource.NewZKMetadataResourceWithAttributes(stale.Name, "mesh-b")
	for _, item := range []*meshresource.ZKMetadataResource{kept, stale, otherMesh} {
		require.NoError(t, st.Add(item))
	}

	stream := watch.NewRaceFreeFake()
	list := &cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
			return meshresource.NewZKMetadataResourceListWithItems(kept), nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { return stream, nil },
	}
	emitted := make(chan events.Event, 3)
	scoped := &meshScopedStore{ResourceStore: st, mesh: kept.Mesh}
	informer := controller.NewInformerWithOptions(list, emitterFunc(func(e events.Event) { emitted <- e }),
		scoped, keyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		informer.Run(stop)
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
	})

	require.Eventually(t, informer.HasSynced, 3*time.Second, time.Millisecond)
	require.ElementsMatch(t, []string{kept.ResourceKey(), otherMesh.ResourceKey()}, st.ListKeys())
	require.Len(t, emitted, 2)
	<-emitted // The first event updates the retained item.
	deleted := <-emitted
	require.Equal(t, cache.Deleted, deleted.Type())
	require.Equal(t, stale.ResourceKey(), deleted.OldObj().ResourceKey())
}

func TestNacosConsumerFailureDoesNotInvalidateProviders(t *testing.T) {
	d := &discoveryComponent{mcpEnabled: true}
	failing := d.trackNormalization(normalizationStub{process: func(events.Event) error { return errors.New("consumer write failed") }})
	consumer := meshresource.NewNacosServiceResourceWithAttributes("consumers:demo.Orders::", "demo")
	provider := meshresource.NewNacosServiceResourceWithAttributes("providers:demo.Orders::", "demo")
	require.Error(t, failing.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, consumer)))
	require.True(t, d.normalizations[0].healthy("demo"))
	require.False(t, d.needsSync(provider))
	require.True(t, d.needsSync(consumer))
	require.Error(t, failing.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, consumer, nil)))
	require.True(t, d.normalizations[0].healthy("demo"))
	require.Empty(t, d.normalizations[0].failures)
}

type replayingSource struct {
	*pollingListWatch
	retry  chan func()
	report func(error)
}

func (*replayingSource) ResourceKind() coremodel.ResourceKind                    { return meshresource.NacosServiceKind }
func (*replayingSource) TransformFunc() cache.TransformFunc                      { return nil }
func (s *replayingSource) RetryNotification(_ coremodel.Resource, replay func()) { s.retry <- replay }
func (s *replayingSource) SetWatchHealthHandler(report func(error))              { s.report = report }

func TestTrackedInformerRecoversAfterLastProviderDeleteFails(t *testing.T) {
	cfg := &discoverycfg.Config{ID: "test", Type: "catalog-test"}
	raw := memory.NewMemoryResourceStore(meshresource.NacosServiceKind)
	require.NoError(t, raw.Init(nil))
	service := meshresource.NewNacosServiceResourceWithAttributes("providers:orders::", cfg.ID)
	watcher := watch.NewRaceFreeFake()
	started := make(chan struct{})
	source := &replayingSource{retry: make(chan func(), 1), pollingListWatch: &pollingListWatch{&cache.ListWatch{
		ListFunc: func(metav1.ListOptions) (k8sruntime.Object, error) {
			return meshresource.NewNacosServiceResourceListWithItems(service), nil
		},
		WatchFunc: func(metav1.ListOptions) (watch.Interface, error) { close(started); return watcher, nil },
	}}}
	previous := registry
	registry = newDiscoveryFactoryRegistry()
	t.Cleanup(func() { registry = previous })
	RegisterListWatcherFactory(&catalogTestFactory{lw: source})
	d := &discoveryComponent{mcpEnabled: true}
	bus := &catalogTestBus{ch: make(chan events.Event, 5)}
	informers, err := d.initInformers(cfg, catalogTestRouter{meshresource.NacosServiceKind: raw}, bus)
	require.NoError(t, err)
	fail := true
	sub := d.trackNormalization(normalizationStub{process: func(e events.Event) error {
		if e.Type() == cache.Deleted && fail {
			return errors.New("metadata store unavailable")
		}
		return nil
	}})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); informers[0].Run(stop) }()
	t.Cleanup(func() { close(stop); awaitCatalogSignal(t, done, "informer stop") })
	awaitCatalogSignal(t, started, "watch")
	require.NoError(t, sub.ProcessEvent(nextCatalogEvent(t, bus.ch)))
	require.False(t, d.SyncState(cfg.ID).Healthy, "List alone cannot certify a watch")
	source.report(nil)
	require.True(t, d.SyncState(cfg.ID).Healthy)
	watcher.Modify(service.DeepCopyObject())
	// A healthy, unchanged source must not advance the snapshot generation.
	watcher.Delete(service)
	deleted := nextCatalogEvent(t, bus.ch).(*events.ResourceChangedEvent)
	require.Equal(t, cache.Deleted, deleted.Type())
	require.Error(t, sub.ProcessEvent(deleted))
	require.False(t, d.SyncState(cfg.ID).Healthy)
	require.Empty(t, raw.ListKeys())
	require.NotNil(t, deleted.OnFailure)
	deleted.OnFailure()
	require.Len(t, source.retry, 1)
	fail = false
	(<-source.retry)()
	require.NoError(t, sub.ProcessEvent(nextCatalogEvent(t, bus.ch)))
	require.True(t, d.SyncState(cfg.ID).Healthy)
	require.Empty(t, raw.ListKeys())
}

type replacingListWatch struct{ cache.ListerWatcher }

func (*replacingListWatch) SkipUnchanged(delta cache.DeltaType) bool { return delta == cache.Replaced }

func TestUnchangedRelistRetriesOnlyFailedMetadata(t *testing.T) {
	d := &discoveryComponent{mcpEnabled: true}
	st := memory.NewMemoryResourceStore(meshresource.ZKMetadataKind)
	require.NoError(t, st.Init(nil))
	item := meshresource.ToZKMetadataResource("mesh", "/dubbo/metadata/orders/rev", "{}")
	require.NoError(t, st.Add(item))
	fail := true
	sub := d.trackNormalization(normalizationStub{process: func(events.Event) error {
		if fail {
			return errors.New("projection failed")
		}
		return nil
	}})
	require.Error(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, item)))
	fail = false
	var synced int
	send := emitterFunc(func(e events.Event) {
		require.Equal(t, cache.Sync, e.Type())
		require.NoError(t, sub.ProcessEvent(e))
		synced++
	})
	inf := controller.NewInformerWithOptions(&replacingListWatch{}, send, st, keyFunc, controller.Options{NeedsSync: d.needsSync})
	process := inf.(interface{ HandleDeltas(any, bool) error }).HandleDeltas
	for range 2 {
		require.NoError(t, process(cache.Deltas{{Type: cache.Replaced, Object: item.DeepCopyObject()}}, false))
	}
	require.Equal(t, 1, synced)
	require.True(t, d.normalizations[0].healthy("mesh"))
}
