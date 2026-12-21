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
	"testing"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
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
	client.pages = []model.ConfigPage{{TotalCount: 51, PageItems: []model.ConfigItem{bad}}}
	err = lw.fetchAndProcessConfigs()
	require.ErrorContains(t, err, "broken")
	require.ErrorContains(t, err, "page unavailable")
	require.Empty(t, lw.resultChan, "an incomplete listing cannot confirm deletions")
	client.pages = append(client.pages, model.ConfigPage{TotalCount: 51, PageItems: []model.ConfigItem{next}})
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
	return model.ServiceList{Doms: n.names}, n.listErr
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

func TestServicePollIsolatesFailuresAndRemovesOnlyMissingSubscriptions(t *testing.T) {
	naming := &pollingNaming{names: []string{"broken", "before-watch"}, broken: "broken", subs: make(map[string]*vo.SubscribeParam)}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming, nil)
	lw.resultChan = make(chan watch.Event, 10)
	var health error
	lw.SetWatchHealthHandler(func(err error) { health = err })
	list, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.(*meshresource.NacosServiceResourceList).Items, 1)
	require.Error(t, health)
	naming.names = []string{"broken", "old"}
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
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
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)
	naming.broken = ""
	require.NoError(t, lw.fetchAndProcessService())
	require.NoError(t, health)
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
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh", Properties: discovery.Properties{ServiceWatchPeriod: 1}}, naming, nil)
	lw.watchingServices["orders"] = &serviceSubscription{}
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

func TestNamingPollDoesNotUndoNewerCallback(t *testing.T) {
	naming := &pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming, nil)
	lw.resultChan = make(chan watch.Event, 10)
	require.NoError(t, lw.fetchAndProcessService())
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
