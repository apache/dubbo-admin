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
	"testing"

	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
)

type groupProbe struct {
	naming_client.INamingClient
	groups []string
}

func (p *groupProbe) GetAllServicesInfo(param vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	p.groups = append(p.groups, param.GroupName)
	return model.ServiceList{Count: 1, Doms: []string{"orders"}}, nil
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
	lw := NewNacosServiceListerWatcher(cfg, probe)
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

func TestRegistryNacosGroups(t *testing.T) {
	for _, tc := range []struct{ query, want string }{
		{"", "DEFAULT_GROUP"},
		{"?registry.group=REG", "REG"},
		{", b:8848?group=MULTI", "MULTI"},
		{"?group=ORDERS&registry.group=REG", "ORDERS"},
		{"?nacos.group=NATIVE&group=ORDERS", "NATIVE"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			cfg := &discovery.Config{ID: "mesh", Address: discovery.AddressConfig{Registry: "nacos://localhost:8848" + tc.query}}
			probe := &groupProbe{}
			lw := NewNacosServiceListerWatcher(cfg, probe)
			lw.resultChan = make(chan watch.Event, 1)
			if _, err := lw.List(metav1.ListOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := lw.fetchAndProcessService(); err != nil {
				t.Fatal(err)
			}
			for _, group := range probe.groups {
				if group != tc.want {
					t.Fatalf("expected %q for list, get and subscribe, got %v", tc.want, probe.groups)
				}
			}
		})
	}
}
