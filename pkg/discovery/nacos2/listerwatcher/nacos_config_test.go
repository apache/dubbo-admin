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

	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type configPages struct {
	config_client.IConfigClient
	pages        []model.ConfigPage
	beforeReturn func()
	listeners    map[string]vo.ConfigParam
}

func (c *configPages) SearchConfig(p vo.SearchConfigParam) (*model.ConfigPage, error) {
	if p.PageNo > len(c.pages) {
		return nil, errors.New("page unavailable")
	}
	if c.beforeReturn != nil {
		c.beforeReturn()
	}
	return &c.pages[p.PageNo-1], nil
}
func (c *configPages) ListenConfig(p vo.ConfigParam) error { c.listeners[p.DataId] = p; return nil }
func (c *configPages) CancelListenConfig(p vo.ConfigParam) error {
	delete(c.listeners, p.DataId)
	return nil
}

func TestConfigScanContinuesAfterInvalidProvider(t *testing.T) {
	cfg := &discovery.Config{ID: "mesh"}
	client := &configPages{listeners: make(map[string]vo.ConfigParam)}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, cfg, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 10)
	old := model.ConfigItem{DataId: "old", Group: "dubbo", Content: `{"canonicalName":"Old"}`}
	bad := model.ConfigItem{DataId: "broken", Group: "dubbo", Content: `{"canonicalName":"Previous"}`}
	next := model.ConfigItem{DataId: "new", Group: "dubbo", Content: `{"canonicalName":"New"}`}
	client.pages = []model.ConfigPage{{TotalCount: 2, PageItems: []model.ConfigItem{old, bad}}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 2)
	<-lw.resultChan
	<-lw.resultChan
	change := client.listeners["broken"].OnChange
	change("", "dubbo", "broken", `{"canonicalName":"Previous","methods":[{"name":"newMethod"}]}`)
	require.Len(t, lw.resultChan, 1)
	last := (<-lw.resultChan).Object
	change("", "dubbo", "broken", "{")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: last}, <-lw.resultChan)
	change("", "dubbo", "broken", "")
	require.Empty(t, lw.resultChan)

	bad.Content = "{"
	client.pages = []model.ConfigPage{{TotalCount: 2, PagesAvailable: 2, PageItems: []model.ConfigItem{bad}}}
	err = lw.fetchAndProcessConfigs()
	require.ErrorContains(t, err, "broken")
	require.ErrorContains(t, err, "page unavailable")
	require.Empty(t, lw.resultChan, "an incomplete listing cannot confirm deletions")
	client.pages = append(client.pages, model.ConfigPage{TotalCount: 2, PagesAvailable: 2, PageItems: []model.ConfigItem{next}})
	require.ErrorContains(t, lw.fetchAndProcessConfigs(), "broken")
	require.Contains(t, client.listeners, "new")
	require.Contains(t, client.listeners, "broken")
	require.NotContains(t, client.listeners, "old")
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, "New", (<-lw.resultChan).Object.(*meshresource.ServiceProviderMetadataResource).Spec.ServiceName)
	removed := <-lw.resultChan
	require.Equal(t, watch.Deleted, removed.Type)
	require.Equal(t, "Old", removed.Object.(*meshresource.ServiceProviderMetadataResource).Spec.ServiceName)

	change("", "dubbo", "broken", `{"canonicalName":"Recovered"}`)
	require.Len(t, lw.resultChan, 1)
	last = (<-lw.resultChan).Object
	require.Equal(t, "Recovered", last.(*meshresource.ServiceProviderMetadataResource).Spec.ServiceName)
	client.pages = []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{next}}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 2)
	<-lw.resultChan
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: last}, <-lw.resultChan)
	change("", "dubbo", "broken", old.Content)
	require.Empty(t, lw.resultChan, "late callback resurrected deleted config")
}

func TestConfigReplacesProviderIdentityOnPollAndCallback(t *testing.T) {
	client := &configPages{listeners: make(map[string]vo.ConfigParam)}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 8)
	item := model.ConfigItem{DataId: "orders", Group: "dubbo", Content: `{"canonicalName":"A"}`}
	require.NoError(t, lw.processConfig(item, time.Now()))
	change := client.listeners[item.DataId].OnChange
	change("", item.Group, item.DataId, `{"canonicalName":"B"}`)
	item.Content = `{"canonicalName":"C"}`
	require.NoError(t, lw.processConfig(item, time.Now()))
	item.Content = `{}`
	require.Error(t, lw.processConfig(item, time.Now()))
	change("", item.Group, item.DataId, item.Content)
	client.pages = []model.ConfigPage{{}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	change("", item.Group, item.DataId, `{"canonicalName":"D"}`)
	require.Len(t, lw.resultChan, 6)
	for _, name := range []string{"A", "B", "C"} {
		added, removed := <-lw.resultChan, <-lw.resultChan
		require.Equal(t, watch.Modified, added.Type)
		require.Equal(t, name, added.Object.(*meshresource.ServiceProviderMetadataResource).Spec.ServiceName)
		require.Equal(t, watch.Event{Type: watch.Deleted, Object: added.Object}, removed)
	}
}

func TestConfigPollDoesNotUndoNewerCallback(t *testing.T) {
	item := model.ConfigItem{DataId: "orders", Group: "dubbo", Content: `{"canonicalName":"Old"}`}
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{item}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 10)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	<-lw.resultChan
	client.beforeReturn = func() { client.listeners[item.DataId].OnChange("", item.Group, item.DataId, `{"canonicalName":"New"}`) }
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)
	require.Equal(t, "New", (<-lw.resultChan).Object.(*meshresource.ServiceProviderMetadataResource).Spec.ServiceName)

	// A page captured before the push can also omit the entire data ID.
	client.pages = []model.ConfigPage{{}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Contains(t, client.listeners, item.DataId)
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Modified, (<-lw.resultChan).Type)
}

func TestConfigDisappearsBetweenListAndWatch(t *testing.T) {
	client := &configPages{pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{{DataId: "orders", Group: "dubbo", Content: `{"canonicalName":"Orders"}`}}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 1)
	list, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	client.pages = []model.ConfigPage{{}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: list.(*meshresource.ServiceProviderMetadataResourceList).Items[0]}, <-lw.resultChan)
}

func TestConfigIncompletePageKeepsMissingProvider(t *testing.T) {
	item := model.ConfigItem{DataId: "orders", Group: "dubbo", Content: `{"canonicalName":"Orders"}`}
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{item}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 4)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	<-lw.resultChan
	client.pages = []model.ConfigPage{{TotalCount: 1}}
	require.Error(t, lw.fetchAndProcessConfigs())
	require.Empty(t, lw.resultChan)
	require.Contains(t, client.listeners, "orders")
	_, err = lw.List(metav1.ListOptions{})
	require.Error(t, err)
}

func TestConfigDataIDReplacementKeepsResource(t *testing.T) {
	item := model.ConfigItem{DataId: "old", Group: "dubbo", Content: `{"canonicalName":"Orders"}`}
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{item}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 4)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	first := <-lw.resultChan
	item.DataId = "new"
	client.pages[0].PageItems[0] = item
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Contains(t, client.listeners, "new")
	require.NotContains(t, client.listeners, "old")
	require.Len(t, lw.resultChan, 1, "the old data ID must not delete the replacement")
	require.Equal(t, first, <-lw.resultChan)
}

func TestConfigDeletionPushKeepsOtherDataID(t *testing.T) {
	item := model.ConfigItem{DataId: "old", Group: "dubbo", Content: `{"canonicalName":"Orders"}`}
	replacement := item
	replacement.DataId = "new"
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 2, PageItems: []model.ConfigItem{item, replacement}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 4)
	_, err = lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1, "only the active data ID refreshes the shared key")
	current := <-lw.resultChan
	require.Equal(t, watch.Modified, current.Type)
	require.Contains(t, client.listeners, "old")
	require.Contains(t, client.listeners, "new")
	client.listeners["old"].OnChange("", "dubbo", "old", "")
	require.Empty(t, lw.resultChan)
	client.listeners["new"].OnChange("", "dubbo", "new", "")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: current.Object}, <-lw.resultChan)
}

func TestDeletingActiveDefinitionRestoresOtherDataID(t *testing.T) {
	a := model.ConfigItem{DataId: "a", Group: "dubbo", Content: `{"canonicalName":"Orders","methods":[{"name":"read"}]}`}
	b := model.ConfigItem{DataId: "b", Group: "dubbo", Content: `{"canonicalName":"Orders","methods":[{"name":"write"}]}`}
	c := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 2, PageItems: []model.ConfigItem{a, b}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, c, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 4)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 2)
	first, second := <-lw.resultChan, <-lw.resultChan
	require.NotEqual(t, first, second)
	c.listeners["b"].OnChange("", "dubbo", "b", "")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, first, <-lw.resultChan)
	c.listeners["a"].OnChange("", "dubbo", "a", "")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: first.Object}, <-lw.resultChan)
}

func TestUnchangedPollPreservesLatestDefinition(t *testing.T) {
	a := model.ConfigItem{DataId: "Orders:::provider:a", Group: "dubbo", Content: `{"canonicalName":"Orders","methods":[{"name":"first"}]}`}
	b := model.ConfigItem{DataId: "Orders:::provider:b", Group: "dubbo", Content: `{"canonicalName":"Orders","methods":[{"name":"second"}]}`}
	c := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 2, PageItems: []model.ConfigItem{a, b}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, c, meshresource.ToServiceProviderMetadataResource, true, "*:provider:*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 8)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 2)
	<-lw.resultChan
	second := <-lw.resultChan
	a.Content = `{"canonicalName":"Orders","methods":[{"name":"latest"}]}`
	c.pages[0].PageItems[0] = a
	c.listeners[a.DataId].OnChange("", a.Group, a.DataId, a.Content)
	require.Len(t, lw.resultChan, 1)
	latest := <-lw.resultChan
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, latest, <-lw.resultChan)
	c.listeners[a.DataId].OnChange("", a.Group, a.DataId, "")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, second, <-lw.resultChan)
}

func TestConfigRelistIgnoresPreviousListener(t *testing.T) {
	item := model.ConfigItem{DataId: "a", Group: "dubbo", Content: `{"canonicalName":"Orders"}`}
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{item}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 2)
	require.NoError(t, lw.fetchAndProcessConfigs())
	<-lw.resultChan
	late := client.listeners[item.DataId].OnChange
	_, err = lw.fetchAllConfigs()
	require.NoError(t, err)
	late("", item.Group, item.DataId, "")
	require.Empty(t, lw.resultChan)
}

func TestConfigPollPreservesNewerPushAcrossDataIDs(t *testing.T) {
	a := model.ConfigItem{DataId: "a", Content: `{"canonicalName":"Orders","methods":[{"name":"aOld"}]}`}
	b := model.ConfigItem{DataId: "b", Content: `{"canonicalName":"Orders","methods":[{"name":"bOld"}]}`}
	other := model.ConfigItem{DataId: "other", Content: b.Content}
	c := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 3, PageItems: []model.ConfigItem{a, b, other}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, c, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 8)
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 3)
	for range 3 {
		<-lw.resultChan
	}
	c.pages[0].PageItems[0].Content = `{"canonicalName":"Orders","methods":[{"name":"aBackup"}]}`
	c.beforeReturn = func() {
		c.listeners["other"].OnChange("", "dubbo", "other", `{"canonicalName":"Orders","methods":[{"name":"otherNew"}]}`)
		c.listeners["b"].OnChange("", "dubbo", "b", `{"canonicalName":"Orders","methods":[{"name":"bNew"}]}`)
	}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, "otherNew", (<-lw.resultChan).Object.(*meshresource.ServiceProviderMetadataResource).Spec.Methods[0].Name)
	require.Equal(t, "bNew", (<-lw.resultChan).Object.(*meshresource.ServiceProviderMetadataResource).Spec.Methods[0].Name)
	c.listeners["b"].OnChange("", "dubbo", "b", "")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, "otherNew", (<-lw.resultChan).Object.(*meshresource.ServiceProviderMetadataResource).Spec.Methods[0].Name)
	c.listeners["other"].OnChange("", "dubbo", "other", "")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, "aBackup", (<-lw.resultChan).Object.(*meshresource.ServiceProviderMetadataResource).Spec.Methods[0].Name)
}

type failFirstDeleteStore struct {
	store.ResourceStore
	calls atomic.Int32
}

func (s *failFirstDeleteStore) Delete(o interface{}) error {
	if s.calls.Add(1) == 1 {
		return errors.New("temporary delete failure")
	}
	return s.ResourceStore.Delete(o)
}

type removedConfigClient struct {
	configPages
	round atomic.Int32
}

func (c *removedConfigClient) SearchConfig(p vo.SearchConfigParam) (*model.ConfigPage, error) {
	if c.round.Add(1) == 1 {
		return &model.ConfigPage{TotalCount: 1, PageItems: []model.ConfigItem{{DataId: "a", Content: `{"canonicalName":"Orders"}`}}}, nil
	}
	return &model.ConfigPage{}, nil
}

func (c *removedConfigClient) CloseClient() {}

func TestConfigInformerRetriesFailedDeletion(t *testing.T) {
	c := &removedConfigClient{}
	cfg := &discovery.Config{ID: "mesh", Properties: discovery.Properties{ConfigWatchPeriod: 1}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, cfg, c, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	base := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, base.Init(nil))
	s := &failFirstDeleteStore{ResourceStore: base}
	out := make(namingEvents, 20)
	inf := controller.NewInformerWithOptions(lw, out, s, controller.ResourceKeyFunc, controller.Options{})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); inf.Run(stop) }()
	defer func() { close(stop); <-done }()
	require.Eventually(t, func() bool { return s.calls.Load() >= 2 && len(s.ListKeys()) == 0 }, 5*time.Second, 10*time.Millisecond)
}

func TestConfigRetriesFailedServiceDeletion(t *testing.T) {
	item := model.ConfigItem{DataId: "a", Content: `{"canonicalName":"Orders"}`}
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{item}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 4)
	providers := memory.NewMemoryResourceStore(lw.ResourceKind())
	services := memory.NewMemoryResourceStore(meshresource.ServiceKind)
	require.NoError(t, providers.Init(nil))
	require.NoError(t, services.Init(nil))
	target := &failFirstDeleteStore{ResourceStore: services}
	raw, out := make(namingEvents, 4), make(namingEvents, 4)
	sub := subscriber.NewServiceProviderMetadataEventSubscriber(nil, target, providers, out)
	inf := controller.NewInformerWithOptions(lw, raw, providers, controller.ResourceKeyFunc, controller.Options{})
	process := inf.(interface{ HandleDeltas(interface{}, bool) error }).HandleDeltas
	poll := func(typ cache.DeltaType) {
		require.NoError(t, lw.fetchAndProcessConfigs())
		require.Len(t, lw.resultChan, 1)
		require.NoError(t, process(cache.Deltas{{Type: typ, Object: (<-lw.resultChan).Object}}, false))
		require.Len(t, raw, 1)
	}
	poll(cache.Updated)
	require.NoError(t, sub.ProcessEvent(<-raw))
	require.Len(t, services.ListKeys(), 1)
	client.pages = []model.ConfigPage{{}}
	poll(cache.Deleted)
	failed := (<-raw).(*events.ResourceChangedEvent)
	require.ErrorContains(t, sub.ProcessEvent(failed), "temporary delete failure")
	require.Empty(t, providers.ListKeys())
	require.Len(t, services.ListKeys(), 1)
	require.NotNil(t, failed.OnFailure)
	failed.OnFailure()
	client.pages = nil
	require.Error(t, lw.fetchAndProcessConfigs())
	require.Empty(t, raw)
	client.pages = []model.ConfigPage{{}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, raw, 1)
	require.NoError(t, sub.ProcessEvent(<-raw))
	require.Empty(t, services.ListKeys())
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Empty(t, raw)
	require.EqualValues(t, 2, target.calls.Load())
}

func TestConfigRetrySkipsRepublishedKey(t *testing.T) {
	item := model.ConfigItem{DataId: "new", Content: `{"canonicalName":"Orders"}`}
	client := &configPages{listeners: map[string]vo.ConfigParam{}, pages: []model.ConfigPage{{TotalCount: 1, PageItems: []model.ConfigItem{item}}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 4)
	old := meshresource.ToServiceProviderMetadataResource("mesh", "old", item.Content)
	lw.RetryDelete(old)
	lw.RetryNotification(old, func() { t.Fatal("stale notification replayed after replacement") })
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	replacement := <-lw.resultChan
	require.Equal(t, watch.Modified, replacement.Type)

	base := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, base.Init(nil))
	inf := controller.NewInformerWithOptions(lw, make(namingEvents, 1), &failFirstAdd{ResourceStore: base}, controller.ResourceKeyFunc, controller.Options{})
	process := inf.(interface{ HandleDeltas(interface{}, bool) error }).HandleDeltas
	delta := cache.Deltas{{Type: cache.Updated, Object: replacement.Object}}
	require.Error(t, process(delta, false))
	_, pending := lw.pendingReplay.Load(old.ResourceKey())
	require.True(t, pending)
	require.NoError(t, process(delta, false))
	_, pending = lw.pendingReplay.Load(old.ResourceKey())
	require.False(t, pending)
	client.pages = []model.ConfigPage{{}}
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)
}

type failedConfigUpdate struct{ store.ResourceStore }

func (s failedConfigUpdate) Update(interface{}) error { return errors.New("update failed") }

func TestConfigDeleteAfterFailedUpdateInSameBatch(t *testing.T) {
	client := &configPages{pages: []model.ConfigPage{{}}}
	lw, err := NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, &discovery.Config{ID: "mesh"}, client, meshresource.ToServiceProviderMetadataResource, true, "*", "dubbo")
	require.NoError(t, err)
	lw.resultChan = make(chan watch.Event, 1)
	st := memory.NewMemoryResourceStore(lw.ResourceKind())
	require.NoError(t, st.Init(nil))
	old := meshresource.ToServiceProviderMetadataResource("mesh", "id", `{"canonicalName":"Orders"}`)
	next := meshresource.ToServiceProviderMetadataResource("mesh", "id", `{"canonicalName":"Orders","methods":[{"name":"get"}]}`)
	require.NoError(t, st.Add(old))
	inf := controller.NewInformerWithOptions(lw, make(namingEvents, 2), failedConfigUpdate{st}, controller.ResourceKeyFunc, controller.Options{})
	process := inf.(interface{ HandleDeltas(interface{}, bool) error }).HandleDeltas
	fifo := cache.NewDeltaFIFOWithOptions(cache.DeltaFIFOOptions{KeyFunction: controller.ResourceKeyFunc, KnownObjects: st})
	require.NoError(t, fifo.Update(next))
	require.NoError(t, fifo.Delete(next))
	_, err = fifo.Pop(process)
	require.ErrorContains(t, err, "update failed")
	require.NoError(t, lw.fetchAndProcessConfigs())
	require.Len(t, lw.resultChan, 1)
	removed := <-lw.resultChan
	require.Equal(t, watch.Deleted, removed.Type)
	require.NoError(t, process(cache.Deltas{{Type: cache.Deleted, Object: removed.Object}}, false))
	require.Empty(t, st.ListKeys())
}
