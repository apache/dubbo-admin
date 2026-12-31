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
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/config/engine"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type pollingNaming struct {
	groupProbe
	names        []string
	broken       string
	listErr      error
	subs         map[string]*vo.SubscribeParam
	beforeList   func()
	beforeReturn func()
}

func (n *pollingNaming) GetAllServicesInfo(vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	if n.beforeList != nil {
		n.beforeList()
	}
	return model.ServiceList{Count: int64(len(n.names)), Doms: n.names}, n.listErr
}
func (n *pollingNaming) GetService(p vo.GetServiceParam) (model.Service, error) {
	if n.beforeReturn != nil {
		n.beforeReturn()
	}
	if p.ServiceName == n.broken {
		return model.Service{}, errors.New("service unavailable")
	}
	return model.Service{}, nil
}
func (n *pollingNaming) Subscribe(p *vo.SubscribeParam) error {
	n.subs[p.ServiceName] = p
	return nil
}
func (n *pollingNaming) Unsubscribe(p *vo.SubscribeParam) error {
	if n.subs[p.ServiceName] != p {
		return errors.New("different Nacos callback")
	}
	delete(n.subs, p.ServiceName)
	return nil
}

func TestServiceListRejectsPartialSnapshot(t *testing.T) {
	naming := &pollingNaming{names: []string{"orders", "users"}, broken: "orders"}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	// A successful partial List would let DeltaFIFO delete the missing service.
	list, err := lw.List(metav1.ListOptions{})
	require.ErrorContains(t, err, "service unavailable")
	require.Nil(t, list)
	require.Empty(t, lw.watchingServices)
	naming.broken = ""
	list, err = lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.(*meshresource.NacosServiceResourceList).Items, 2)
}

type failFirstAdd struct {
	store.ResourceStore
	failed  bool
	updates int
}

func (s *failFirstAdd) Add(obj interface{}) error {
	if !s.failed {
		s.failed = true
		return errors.New("temporary write failure")
	}
	return s.ResourceStore.Add(obj)
}

func (s *failFirstAdd) Update(obj interface{}) error {
	s.updates++
	return s.ResourceStore.Update(obj)
}

type namingEvents chan events.Event

func (c namingEvents) Send(e events.Event) { c <- e }

func (*pollingNaming) CloseClient() {}

func TestNamingRetriesUnchangedServiceAfterFailedAdd(t *testing.T) {
	n := &pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh", Properties: discovery.Properties{ServiceWatchPeriod: 1}}, n)
	st := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, st.Init(nil))
	out := make(namingEvents, 8)
	inf := controller.NewInformerWithOptions(lw, out, &failFirstAdd{ResourceStore: st}, controller.ResourceKeyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); inf.Run(stop) }()
	defer func() { close(stop); <-done }()
	select {
	case event := <-out:
		require.Equal(t, cache.Added, event.Type())
		require.Equal(t, "mesh/orders", event.NewObj().ResourceKey())
		// An unchanged poll reconciles subscribers without rewriting the service.
		handler := inf.(interface{ HandleDeltas(interface{}, bool) error })
		require.NoError(t, handler.HandleDeltas(cache.Deltas{{Type: cache.Updated, Object: event.NewObj()}}, false))
		require.NotEmpty(t, out)
		require.Equal(t, cache.Sync, (<-out).Type())
	case <-time.After(4 * time.Second):
		t.Fatal("unchanged service was never retried after a failed store write")
	}
}

func TestServicePollIsolatesFailuresAndRemovesOnlyMissingSubscriptions(t *testing.T) {
	naming := &pollingNaming{names: []string{"before-watch"}, broken: "broken", subs: make(map[string]*vo.SubscribeParam)}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 10)
	list, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.(*meshresource.NacosServiceResourceList).Items, 1)
	naming.names = []string{"broken", "old"}
	require.ErrorContains(t, lw.fetchAndProcessService(), "service unavailable")
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, "old", (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name)
	removed := <-lw.resultChan
	require.Equal(t, watch.Deleted, removed.Type)
	require.Equal(t, "before-watch", removed.Object.(*meshresource.NacosServiceResource).Name)
	late := naming.subs["old"].SubscribeCallback
	naming.names = []string{"broken", "new"}
	naming.listErr = errors.New("incomplete listing")
	require.ErrorContains(t, lw.fetchAndProcessService(), "incomplete")
	require.Contains(t, naming.subs, "old")
	require.Empty(t, lw.resultChan)

	naming.listErr = nil
	require.ErrorContains(t, lw.fetchAndProcessService(), "service unavailable")
	require.Contains(t, naming.subs, "new")
	require.NotContains(t, naming.subs, "old")
	late(nil, nil)
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, "new", (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)
	naming.broken = ""
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 2)
	require.ElementsMatch(t, []string{"broken", "new"}, []string{
		(<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name,
		(<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name,
	})
}

type slowNaming struct {
	groupProbe
	started chan struct{}
	release chan struct{}
}

func (n *slowNaming) GetService(p vo.GetServiceParam) (model.Service, error) {
	n.started <- struct{}{}
	<-n.release
	return model.Service{}, nil
}
func (*slowNaming) CloseClient() {}

func TestSlowNacosPollDoesNotOverlap(t *testing.T) {
	naming := &slowNaming{started: make(chan struct{}, 4), release: make(chan struct{})}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh", Properties: discovery.Properties{ServiceWatchPeriod: 1}}, naming)
	require.NoError(t, lw.subscribeService("orders"))
	_, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	defer lw.Stop()
	defer close(naming.release)
	select {
	case <-naming.started:
	case <-time.After(3 * time.Second):
		t.Fatal("poll did not start")
	}
	select {
	case <-naming.started:
		t.Fatal("another poll entered while GetService was blocked")
	case <-time.After(1200 * time.Millisecond):
	}
}

func TestNamingPollDoesNotUndoNewerCallback(t *testing.T) {
	naming := &pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 10)
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	<-lw.resultChan
	naming.beforeReturn = func() { naming.subs["orders"].SubscribeCallback([]model.Instance{{Ip: "127.0.0.1", Port: 20880}}, nil) }
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Len(t, (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Spec.Instances, 1)

	naming.names = nil
	naming.beforeList = naming.beforeReturn
	require.NoError(t, lw.fetchAndProcessService())
	require.Contains(t, naming.subs, "orders")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Modified, (<-lw.resultChan).Type)
}

type failingSubscription struct{ pollingNaming }

func (n *failingSubscription) Subscribe(p *vo.SubscribeParam) error {
	n.subs[p.ServiceName] = p
	p.SubscribeCallback([]model.Instance{{Ip: "10.0.0.1", Port: 20880}}, nil)
	return errors.New("subscribe failed")
}

func TestFailedSubscriptionCleansUpEarlyPush(t *testing.T) {
	naming := &failingSubscription{pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 2)
	require.ErrorContains(t, lw.fetchAndProcessService(), "subscribe failed")
	require.Empty(t, naming.subs)
	require.Len(t, lw.resultChan, 1)
	pushed := <-lw.resultChan
	naming.names = nil
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: pushed.Object}, <-lw.resultChan)
}

type shortNamingPage struct{ pollingNaming }

func (n *shortNamingPage) GetAllServicesInfo(vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	return model.ServiceList{Count: 1, Doms: n.names}, nil
}

func TestNamingIncompletePageKeepsSubscription(t *testing.T) {
	naming := &shortNamingPage{pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 2)
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	<-lw.resultChan
	naming.names = nil
	require.Error(t, lw.fetchAndProcessService())
	require.Empty(t, lw.resultChan)
	require.Contains(t, naming.subs, "orders")
	_, err := lw.List(metav1.ListOptions{})
	require.Error(t, err)
}

type removedNamingService struct {
	pollingNaming
	round atomic.Int32
}

func (n *removedNamingService) GetAllServicesInfo(vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	if n.round.Add(1) <= 2 {
		return model.ServiceList{Count: 1, Doms: []string{"orders"}}, nil
	}
	return model.ServiceList{Count: 1, Doms: []string{"fresh"}}, nil
}

func TestNamingInformerRetriesFailedDeletion(t *testing.T) {
	n := &removedNamingService{pollingNaming: pollingNaming{subs: map[string]*vo.SubscribeParam{}}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh", Properties: discovery.Properties{ServiceWatchPeriod: 1}}, n)
	st := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, st.Init(nil))
	s := &failFirstDeleteStore{ResourceStore: st}
	inf := controller.NewInformerWithOptions(lw, make(namingEvents, 10), s, controller.ResourceKeyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); inf.Run(stop) }()
	defer func() { close(stop); <-done }()
	require.Eventually(t, func() bool {
		keys := s.ListKeys()
		return s.calls.Load() == 2 && len(keys) == 1 && keys[0] == "mesh/fresh"
	}, 6*time.Second, 10*time.Millisecond)
}

func TestNamingRetryRequiresConfirmedAbsence(t *testing.T) {
	n := &pollingNaming{listErr: errors.New("incomplete"), subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, n)
	lw.resultChan = make(chan watch.Event, 4)
	old := lw.toNacosServiceResource("orders", nil)
	lw.RetryDelete(old)
	require.Error(t, lw.fetchAndProcessService())
	require.Empty(t, lw.resultChan)
	n.listErr = nil
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)

	lw.RetryDelete(old)
	n.names = []string{"orders"}
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Modified, (<-lw.resultChan).Type)
}

func TestNamingFailedRefreshRetainsPendingDeletion(t *testing.T) {
	n := &pollingNaming{names: []string{"orders"}, broken: "orders", subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, n)
	lw.resultChan = make(chan watch.Event, 2)
	lw.RetryDelete(lw.toNacosServiceResource("orders", nil))
	require.ErrorContains(t, lw.fetchAndProcessService(), "service unavailable")
	require.Empty(t, lw.resultChan)
	n.names = nil
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)
}

type namingRouter struct {
	store.Router
	stores map[coremodel.ResourceKind]store.ResourceStore
}

func (r namingRouter) ResourceKindRoute(kind coremodel.ResourceKind) (store.ResourceStore, error) {
	return r.stores[kind], nil
}

func newNamingRouter(t *testing.T, derived coremodel.ResourceKind) namingRouter {
	t.Helper()
	r := namingRouter{stores: make(map[coremodel.ResourceKind]store.ResourceStore)}
	for _, kind := range []coremodel.ResourceKind{meshresource.NacosServiceKind, derived, meshresource.LifecycleEventKind} {
		st := memory.NewMemoryResourceStore(kind)
		require.NoError(t, st.Init(nil))
		r.stores[kind] = st
	}
	return r
}

type retryInstanceStore struct {
	store.ResourceStore
	onFailure func()
	attempts  int
	reject    bool
}

func (s *retryInstanceStore) Delete(obj interface{}) error {
	s.attempts++
	if s.attempts == 1 || s.reject {
		if s.onFailure != nil {
			s.onFailure()
		}
		return errors.New("temporary delete failure")
	}
	return s.ResourceStore.Delete(obj)
}

func TestNamingRecoversFailedInstanceDeletion(t *testing.T) {
	for _, test := range []struct {
		name            string
		gone, reappears bool
	}{
		{"empty service", false, false}, {"deleted service", true, false}, {"recreated service", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newNamingRouter(t, meshresource.RPCInstanceKind)
			raw := r.stores[meshresource.NacosServiceKind]
			rpc := &retryInstanceStore{ResourceStore: r.stores[meshresource.RPCInstanceKind]}
			r.stores[meshresource.RPCInstanceKind] = rpc
			out := make(namingEvents, 4)
			sub := subscriber.NewNacosServiceEventSubscriber(out, r)
			lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, &pollingNaming{})
			before := lw.toNacosServiceResource("orders", []model.Instance{{Ip: "127.0.0.1", Port: 20880, Metadata: map[string]string{"dubbo.endpoints": "[]"}}})
			require.NoError(t, raw.Add(before))
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, before)))
			require.Len(t, out, 1)
			require.Equal(t, cache.Added, (<-out).Type())
			if test.reappears {
				rpc.onFailure = func() { require.NoError(t, raw.Add(before)) }
			}
			if test.gone {
				require.NoError(t, raw.Delete(before))
				require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, before, nil)))
			} else {
				after := lw.toNacosServiceResource("orders", nil)
				require.NoError(t, raw.Update(after))
				require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, before, after)))
			}
			if test.reappears {
				require.Len(t, rpc.ListKeys(), 1)
				require.Empty(t, out)
				return
			}
			require.Empty(t, rpc.ListKeys())
			require.Len(t, out, 1)
			require.Equal(t, cache.Deleted, (<-out).Type())
		})
	}
}

func TestNamingUnchangedPollRepairsDerivedResources(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind coremodel.ResourceKind
	}{
		{"orders", meshresource.RPCInstanceKind},
		{"consumers:Orders", meshresource.ServiceConsumerMetadataKind},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newNamingRouter(t, tc.kind)
			lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, &pollingNaming{})
			service := lw.toNacosServiceResource(tc.name, []model.Instance{{
				Ip: "127.0.0.1", Port: 20880,
				Metadata: map[string]string{"interface": "Orders", "application": "buyer", "dubbo.endpoints": "[]"},
			}})
			raw := make(namingEvents, 4)
			derived := make(namingEvents, 4)
			sub := subscriber.NewNacosServiceEventSubscriber(derived, r)
			inf := controller.NewInformerWithOptions(lw, raw, r.stores[lw.ResourceKind()], controller.ResourceKeyFunc, controller.Options{})
			process := inf.(interface{ HandleDeltas(interface{}, bool) error }).HandleDeltas
			require.NoError(t, process(cache.Deltas{{Type: cache.Added, Object: service}}, true))
			// Drop the first instance event, or fail the first consumer write.
			require.Len(t, raw, 1)
			first := <-raw
			if tc.kind == meshresource.ServiceConsumerMetadataKind {
				r.stores[tc.kind] = &failFirstAdd{ResourceStore: r.stores[tc.kind]}
				require.ErrorContains(t, sub.ProcessEvent(first), "temporary write failure")
			}
			require.Empty(t, r.stores[tc.kind].ListKeys())
			// The intermediate row can also succeed while its subscriber fails.
			kind := meshresource.InstanceKind
			if tc.kind == meshresource.ServiceConsumerMetadataKind {
				kind = meshresource.ApplicationKind
			}
			base := memory.NewMemoryResourceStore(kind)
			require.NoError(t, base.Init(nil))
			target := &failFirstAdd{ResourceStore: base}
			out := make(namingEvents, 4)
			var downstream events.Subscriber = subscriber.NewRPCInstanceEventSubscriber(target, nil, out, &engine.Config{})
			if kind == meshresource.ApplicationKind {
				downstream = subscriber.NewServiceConsumerMetadataEventSubscriber(target, out)
			}
			for i := 0; i < 3; i++ {
				require.NoError(t, process(cache.Deltas{{Type: cache.Updated, Object: service}}, false))
				require.Len(t, raw, 1)
				require.NoError(t, sub.ProcessEvent(<-raw))
				require.Len(t, r.stores[tc.kind].ListKeys(), 1)
				require.Len(t, derived, 1)
				e := <-derived
				if i == 0 {
					require.Equal(t, cache.Added, e.Type())
					require.ErrorContains(t, downstream.ProcessEvent(e), "temporary write failure")
					continue
				}
				require.Equal(t, cache.Sync, e.Type())
				require.NoError(t, downstream.ProcessEvent(e))
				require.Len(t, target.ListKeys(), 1)
			}
			require.Zero(t, target.updates, "a healthy snapshot must not rewrite the projection")
			require.Len(t, out, 1)
			require.Equal(t, cache.Added, (<-out).Type())
		})
	}
}

func TestNacosTerminalConsumerDeleteRetriesOnce(t *testing.T) {
	r := newNamingRouter(t, meshresource.ServiceConsumerMetadataKind)
	st := &retryInstanceStore{ResourceStore: r.stores[meshresource.ServiceConsumerMetadataKind]}
	r.stores[meshresource.ServiceConsumerMetadataKind] = st
	out := make(namingEvents, 4)
	sub := subscriber.NewNacosServiceEventSubscriber(out, r)
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, &pollingNaming{})
	const name = "consumers:demo.Orders::"
	consumer := lw.toNacosServiceResource(name, []model.Instance{{Metadata: map[string]string{"application": "client", "interface": "demo.Orders"}}})
	require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, consumer)))
	require.Len(t, st.ListKeys(), 1)
	removed := lw.toNacosServiceResource(name, nil)
	require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, removed, nil)))
	require.Equal(t, 2, st.attempts)
	require.Empty(t, st.ListKeys())
	require.Len(t, out, 2)
}

func TestNamingRetriesOnlyUndeliveredDeletesAfterACompleteScan(t *testing.T) {
	for scenario, recreated := range map[string]bool{"recreated": true, "removed": false} {
		t.Run(scenario, func(t *testing.T) {
			naming := &pollingNaming{subs: map[string]*vo.SubscribeParam{}}
			lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
			lw.resultChan = make(chan watch.Event, 4)
			raw := memory.NewMemoryResourceStore(lw.ResourceKind())
			require.NoError(t, raw.Init(nil))
			out := make(namingEvents, 4)
			inf := controller.NewInformerWithOptions(lw, out, raw, controller.ResourceKeyFunc, controller.Options{})
			process := inf.(interface{ HandleDeltas(interface{}, bool) error }).HandleDeltas
			service := lw.toNacosServiceResource("orders", nil)
			require.NoError(t, raw.Add(service))
			require.NoError(t, process(cache.Deltas{{Type: cache.Deleted, Object: service}}, false))
			require.Empty(t, raw.ListKeys())
			require.Len(t, out, 1)
			failed := (<-out).(*events.ResourceChangedEvent)
			require.NotNil(t, failed.OnFailure)
			failed.OnFailure()
			failed.OnFailure()
			naming.listErr = errors.New("unavailable")
			require.Error(t, lw.fetchAndProcessService())
			require.Empty(t, out)
			naming.listErr = nil
			if recreated {
				naming.names = []string{"orders"}
			}
			require.NoError(t, lw.fetchAndProcessService())
			if recreated {
				require.Empty(t, out)
				require.Len(t, lw.resultChan, 1)
				update := <-lw.resultChan
				require.Equal(t, watch.Modified, update.Type)
				require.NoError(t, process(cache.Deltas{{Type: cache.Updated, Object: update.Object}}, false))
				require.Len(t, out, 1)
				require.Equal(t, cache.Added, (<-out).Type())
				_, pending := lw.failedNotifications.Load("orders")
				require.False(t, pending)
			} else {
				require.Len(t, out, 1)
				require.Equal(t, cache.Deleted, (<-out).Type())
			}
			require.NoError(t, lw.fetchAndProcessService())
			require.Empty(t, out)
		})
	}
}

func TestConsumerRemovalIsRecordedOnlyAfterSuccessfulDelete(t *testing.T) {
	r := newNamingRouter(t, meshresource.ServiceConsumerMetadataKind)
	st := &retryInstanceStore{ResourceStore: r.stores[meshresource.ServiceConsumerMetadataKind], reject: true}
	r.stores[meshresource.ServiceConsumerMetadataKind] = st
	history := r.stores[meshresource.LifecycleEventKind]
	sub := subscriber.NewNacosServiceEventSubscriber(make(namingEvents, 4), r)
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, &pollingNaming{})
	consumer := lw.toNacosServiceResource("consumers:demo.Orders::", []model.Instance{{Metadata: map[string]string{"application": "client", "interface": "demo.Orders"}}})
	require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, consumer)))
	require.Len(t, history.ListKeys(), 1)
	deletion := events.NewResourceChangedEvent(cache.Deleted, consumer, nil)
	require.Error(t, sub.ProcessEvent(deletion))
	require.Len(t, history.ListKeys(), 1, "a failed delete must not report a removal")
	st.reject = false
	require.NoError(t, sub.ProcessEvent(deletion))
	require.NoError(t, sub.ProcessEvent(deletion))
	require.Empty(t, st.ListKeys())
	require.Len(t, history.ListKeys(), 2, "one addition and one removal")
}

func TestNamingFailedRecreationRetainsDeleteNotification(t *testing.T) {
	naming := &pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 2)
	raw := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, raw.Init(nil))
	out := make(namingEvents, 2)
	inf := controller.NewInformerWithOptions(lw, out, &failFirstAdd{ResourceStore: raw}, controller.ResourceKeyFunc, controller.Options{})
	process := inf.(interface{ HandleDeltas(interface{}, bool) error }).HandleDeltas
	calls := 0
	lw.RetryNotification(lw.toNacosServiceResource("orders", nil), func() { calls++ })

	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	update := <-lw.resultChan
	require.ErrorContains(t, process(cache.Deltas{{Type: cache.Updated, Object: update.Object}}, false), "temporary write failure")
	require.Zero(t, calls)
	naming.names = nil
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	// No raw row was created. DeltaFIFO suppresses the second deletion.
	fifo := cache.NewDeltaFIFOWithOptions(cache.DeltaFIFOOptions{KeyFunction: controller.ResourceKeyFunc, KnownObjects: raw})
	require.NoError(t, fifo.Delete((<-lw.resultChan).Object))
	fifo.Close()
	_, err := fifo.Pop(process)
	require.ErrorIs(t, err, cache.ErrFIFOClosed)
	require.NoError(t, lw.fetchAndProcessService())
	require.NoError(t, lw.fetchAndProcessService())
	require.Equal(t, 1, calls)
}
