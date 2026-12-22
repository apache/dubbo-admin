/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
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

	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/apache/dubbo-admin/pkg/common/constants"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

type groupProbe struct {
	naming_client.INamingClient
	groups []string
}

func (p *groupProbe) GetAllServicesInfo(param vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	p.groups = append(p.groups, param.GroupName)
	return model.ServiceList{Doms: []string{"orders"}}, nil
}
func (p *groupProbe) GetService(param vo.GetServiceParam) (model.Service, error) {
	p.groups = append(p.groups, param.GroupName)
	return model.Service{}, nil
}
func (p *groupProbe) Subscribe(param *vo.SubscribeParam) error {
	p.groups = append(p.groups, param.GroupName)
	return nil
}
func TestPlatformNacosGroups(t *testing.T) {
	cfg := &discovery.Config{ID: "local-traditional", Properties: discovery.Properties{PlatformNacos: &discovery.PlatformNacos{Group: "ORDERS"}}}
	probe := &groupProbe{}
	lw := NewNacosServiceListerWatcher(cfg, probe, nil)
	if _, err := lw.List(metav1.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := lw.subscribeService("orders"); err != nil {
		t.Fatal(err)
	}
	if len(probe.groups) != 3 {
		t.Fatal(probe.groups)
	}
	for _, g := range probe.groups {
		if g != "ORDERS" {
			t.Fatal(probe.groups)
		}
	}
	instances := []model.Instance{{Ip: "10.1.2.3"}, {Ip: "10.1.2.4", Metadata: map[string]string{"dubbo.apache.org/pod-uid": "managed"}}}
	service := lw.toNacosServiceResource("orders", instances)
	if len(service.Spec.Instances) != 1 || service.Spec.Instances[0].Ip != "10.1.2.3" {
		t.Fatal("exposed a managed instance to traditional governance")
	}
	cfg.Properties.PlatformNacos = nil
	if len(lw.toNacosServiceResource("orders", instances).Spec.Instances) != 2 {
		t.Fatal("changed existing discovery")
	}
}

type groupedNaming struct {
	groupProbe
	services map[string][]model.Instance
	sub      *vo.SubscribeParam
}

func (n *groupedNaming) GetAllServicesInfo(p vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	return model.ServiceList{Doms: []string{"orders", "users"}}, nil
}

func (n *groupedNaming) GetService(p vo.GetServiceParam) (model.Service, error) {
	group := p.GroupName
	if group == "" {
		group = "DEFAULT_GROUP"
	}
	return model.Service{Hosts: n.services[group+"/"+p.ServiceName]}, nil
}

func (n *groupedNaming) Subscribe(p *vo.SubscribeParam) error {
	n.sub = p
	return nil
}

func TestNacosPollPreservesCustomGroup(t *testing.T) {
	for _, others := range [][]model.Instance{nil, {{Ip: "10.0.0.2"}}} {
		cfg := &discovery.Config{ID: "local", Properties: discovery.Properties{PlatformNacos: &discovery.PlatformNacos{Group: "ORDERS"}}}
		naming := &groupedNaming{services: map[string][]model.Instance{
			"ORDERS/orders": {{Ip: "10.0.0.1"}}, "DEFAULT_GROUP/orders": others,
		}}
		lw := NewNacosServiceListerWatcher(cfg, naming, nil)
		lw.resultChan = make(chan watch.Event, 1)
		require.NoError(t, lw.processNacosService("orders"))
		require.NoError(t, lw.processNacosService("orders"))
		require.Len(t, lw.resultChan, 1)
		instances := (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Spec.Instances
		require.Len(t, instances, 1)
		require.Equal(t, "10.0.0.1", instances[0].Ip)
	}
}

type revisionLookup struct {
	config_client.IConfigClient
	calls  int
	broken bool
}

func (c *revisionLookup) GetConfig(p vo.ConfigParam) (string, error) {
	c.calls++
	if c.broken {
		switch p.Group {
		case "broken":
			return "", errors.New("config unavailable")
		case "invalid":
			return "{", nil
		}
	}
	return `{"services":{"com.example.OrderService:tri":{}}}`, nil
}

func TestNacosRevisionFailureDoesNotBlockNaming(t *testing.T) {
	instance := func(rev string) model.Instance {
		return model.Instance{Ip: "10.0.0.1", Metadata: map[string]string{constants.MetadataRevisionKey: rev}}
	}
	naming := &groupedNaming{services: map[string][]model.Instance{
		"DEFAULT_GROUP/orders": {instance("broken"), instance("working"), instance("invalid")},
		"DEFAULT_GROUP/users":  {instance("ok")},
	}}
	config := &revisionLookup{broken: true}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming, config)
	lw.resultChan = make(chan watch.Event, 1)
	lw.SetAvailabilityMetadataEnabled(false)
	disabled, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, disabled.(*meshresource.NacosServiceResourceList).Items, 2)
	require.Zero(t, config.calls)

	lw.SetAvailabilityMetadataEnabled(true)
	list, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	items := list.(*meshresource.NacosServiceResourceList).Items
	require.Len(t, items, 2)
	require.Len(t, items[0].Spec.Instances, 3)
	require.Len(t, items[0].Spec.Revisions, 1)
	require.Equal(t, "working", items[0].Spec.Revisions[0].Revision)
	require.Len(t, items[1].Spec.Revisions, 1)

	require.NoError(t, lw.processNacosService("orders"))
	naming.sub.SubscribeCallback(naming.services["DEFAULT_GROUP/orders"], nil)
	require.Len(t, lw.resultChan, 1)
	require.Len(t, (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Spec.Revisions, 1)
	require.NoError(t, lw.processNacosService("orders"))
	require.Len(t, lw.resultChan, 1)
	require.Len(t, (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Spec.Instances, 3)
	config.broken = false
	require.NoError(t, lw.processNacosService("orders"))
	require.Len(t, lw.resultChan, 1)
	revisions := (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Spec.Revisions
	require.Len(t, revisions, 3)
	for i, want := range []string{"broken", "invalid", "working"} {
		require.Equal(t, want, revisions[i].Revision)
	}
}
