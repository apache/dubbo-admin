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

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	ktest "k8s.io/client-go/testing"
)

type testRegistry struct {
	instances []nacosmodel.Instance
	err       error
	down      bool
}

func (r *testRegistry) ServerHealthy() bool { return !r.down }
func (r *testRegistry) SelectAllInstances(p vo.SelectAllInstancesParam) ([]nacosmodel.Instance, error) {
	if p.GroupName != "TRADE" || p.ServiceName != "trade-orders" {
		return nil, errors.New("wrong subscription")
	}
	return r.instances, r.err
}

func fakeIstio() *dynamicfake.FakeDynamicClient {
	lists := map[schema.GroupVersionResource]string{}
	for _, kind := range kinds {
		lists[resourceFor(kind)] = kind + "List"
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), lists)
	// The fake tracker does not fill in server-assigned object metadata.
	client.PrependReactor("create", "*", func(action ktest.Action) (bool, runtime.Object, error) {
		obj := action.(ktest.CreateAction).GetObject().(*unstructured.Unstructured)
		obj.SetResourceVersion("1")
		obj.SetUID(types.UID(obj.GetKind() + "-" + obj.GetName()))
		return false, nil, nil
	})
	return client
}

func fixture() (Controller, Export, *testRegistry) {
	e := Export{ID: "orders-export", Name: "orders", Provider: "apps", Consumer: "apps", Account: "orders",
		Selector: map[string]string{"app": "orders"}, GatewaySelector: map[string]string{"istio": "eastwest"},
		GatewayIP: "10.0.0.10", GatewayPort: 15443, ServicePort: 7070, WorkloadPort: 17070,
		KubernetesService: "orders", Nacos: &NacosSource{Host: "nacos", Port: 8848, Group: "TRADE", Service: "trade-orders"}}
	pod := func(name, ip string) *v1.Pod {
		return &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", Labels: e.Selector, UID: types.UID(name)},
			Spec:   v1.PodSpec{ServiceAccountName: "orders"},
			Status: v1.PodStatus{Phase: v1.PodRunning, PodIP: ip, Conditions: []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}}}}
	}
	ready, port := true, int32(17070)
	slice := &discovery.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "slice", Namespace: "apps", Labels: map[string]string{discovery.LabelServiceName: "orders"}},
		Ports: []discovery.EndpointPort{{Port: &port}},
		Endpoints: []discovery.Endpoint{{Addresses: []string{"10.1.0.1"}, Conditions: discovery.EndpointConditions{Ready: &ready},
			TargetRef: &v1.ObjectReference{Kind: "Pod", Namespace: "apps", Name: "v1", UID: "v1"}}}}
	k := fake.NewSimpleClientset(pod("v1", "10.1.0.1"), pod("v2", "10.1.0.2"), slice)
	n := &testRegistry{instances: []nacosmodel.Instance{{Ip: "10.1.0.2", Port: 17070, Healthy: true, Enable: true, Weight: 1}}}
	return Controller{Sources: Sources{k, n}, Provider: fakeIstio(), Consumer: fakeIstio()}, e, n
}

func assertReadOnly(t *testing.T, clients ...*dynamicfake.FakeDynamicClient) {
	t.Helper()
	for _, client := range clients {
		for _, action := range client.Actions() {
			if action.GetVerb() != "get" && action.GetVerb() != "list" {
				t.Fatalf("unexpected write: %v", action)
			}
		}
	}
}

func TestTwoClusters(t *testing.T) {
	c, e, n := fixture()
	provider := c.Provider.(*dynamicfake.FakeDynamicClient)
	consumer := c.Consumer.(*dynamicfake.FakeDynamicClient)
	ctx := context.Background()
	sync := func(apply bool, providers, consumers int) {
		t.Helper()
		plan, err := c.Reconcile(ctx, e, apply)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Provider) != providers || len(plan.Consumer) != consumers {
			t.Fatalf("unexpected plan: %+v", plan)
		}
		data, _ := json.Marshal(plan.Consumer)
		if strings.Contains(string(data), "10.1.0.") {
			t.Fatal("exported private Pod address")
		}
		if apply {
			for client, want := range map[*dynamicfake.FakeDynamicClient]int{provider: providers, consumer: consumers} {
				count := 0
				for _, kind := range kinds {
					list, err := client.Resource(resourceFor(kind)).Namespace("apps").List(ctx, metav1.ListOptions{})
					if err != nil {
						t.Fatal(err)
					}
					count += len(list.Items)
				}
				if count != want {
					t.Fatalf("got %d live objects, want %d", count, want)
				}
			}
		}
	}
	sync(false, 7, 3)
	if len(provider.Actions())+len(consumer.Actions()) != 0 {
		t.Fatal("preview accessed target clients")
	}
	sync(true, 7, 3)
	provider.ClearActions()
	consumer.ClearActions()
	sync(true, 7, 3)
	assertReadOnly(t, provider, consumer)
	both := n.instances
	n.instances = []nacosmodel.Instance{}
	sync(true, 4, 3)
	n.instances = both
	sync(true, 7, 3)
	// One member in both sources must be routed only once.
	duplicate := both[0]
	duplicate.Ip = "10.1.0.1"
	n.instances = append(n.instances, duplicate)
	sync(true, 7, 3)
	n.instances = []nacosmodel.Instance{}
	if err := c.Sources.Kubernetes.DiscoveryV1().EndpointSlices(e.Provider).Delete(ctx, "slice", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	sync(true, 1, 2)
	se, err := consumer.Resource(resourceFor("ServiceEntry")).Namespace("apps").Get(ctx, e.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	eps, found, err := unstructured.NestedSlice(se.Object, "spec", "endpoints")
	if err != nil || !found || len(eps) != 0 {
		t.Fatal("last endpoint retained")
	}
	n.instances = both
	sync(true, 4, 3)
}

func TestUntrustedAndIncompleteSources(t *testing.T) {
	ctx := context.Background()
	c, e, n := fixture()
	reject := func() {
		t.Helper()
		if _, err := c.Reconcile(ctx, e, true); err == nil {
			t.Fatal("accepted invalid source")
		}
		assertReadOnly(t, c.Provider.(*dynamicfake.FakeDynamicClient), c.Consumer.(*dynamicfake.FakeDynamicClient))
	}
	n.err = errors.New("offline")
	reject()
	n.err = nil
	n.down = true
	reject()
	n.down = false
	n.instances = nil
	reject()
	n.instances = []nacosmodel.Instance{}
	e.Account = "other"
	reject()
	e.Account = "orders"
	slices := c.Sources.Kubernetes.DiscoveryV1().EndpointSlices(e.Provider)
	slice, err := slices.Get(ctx, "slice", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	slice.Endpoints[0].TargetRef.UID = "previous-uid"
	if _, err := slices.Update(ctx, slice, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestNoTakeover(t *testing.T) {
	ctx := context.Background()
	c, e, _ := fixture()
	consumer := c.Consumer.(*dynamicfake.FakeDynamicClient)
	se := &unstructured.Unstructured{}
	se.SetAPIVersion("networking.istio.io/v1")
	se.SetKind("ServiceEntry")
	se.SetName(e.Name)
	se.SetNamespace(e.Consumer)
	if _, err := consumer.Resource(resourceFor("ServiceEntry")).Namespace(e.Consumer).Create(ctx, se, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	consumer.ClearActions()
	if _, err := c.Reconcile(ctx, e, true); err == nil || !strings.Contains(err.Error(), "take over") {
		t.Fatalf("unexpected conflict result: %v", err)
	}
	assertReadOnly(t, c.Provider.(*dynamicfake.FakeDynamicClient), consumer)
}

func TestRetryAfterPartialPublication(t *testing.T) {
	c, e, _ := fixture()
	ctx := context.Background()
	failure := true
	consumer := c.Consumer.(*dynamicfake.FakeDynamicClient)
	consumer.PrependReactor("create", "virtualservices", func(ktest.Action) (bool, runtime.Object, error) {
		if failure {
			return true, nil, fmt.Errorf("unavailable")
		}
		return false, nil, nil
	})
	if _, err := c.Reconcile(ctx, e, true); err == nil {
		t.Fatal("expected publication failure")
	}
	failure = false
	if _, err := c.Reconcile(ctx, e, true); err != nil {
		t.Fatal(err)
	}
	if _, err := consumer.Resource(resourceFor("VirtualService")).Namespace(e.Consumer).Get(ctx, e.Name, metav1.GetOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestMembershipAndDrift(t *testing.T) {
	c, e, n := fixture()
	ctx := context.Background()
	e.KubernetesService = ""
	provider := c.Provider.(*dynamicfake.FakeDynamicClient)
	consumer := c.Consumer.(*dynamicfake.FakeDynamicClient)
	if _, err := c.Reconcile(ctx, e, true); err != nil {
		t.Fatal(err)
	}
	provider.ClearActions()
	consumer.ClearActions()
	n.err = errors.New("registry unavailable")
	if _, err := c.Reconcile(ctx, e, true); err == nil {
		t.Fatal("expected failure")
	}
	assertReadOnly(t, provider, consumer)
	n.err = nil
	client := consumer.Resource(resourceFor("ServiceEntry")).Namespace(e.Consumer)
	live, err := client.Get(ctx, e.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live.SetAnnotations(map[string]string{"note": "keep"})
	live.Object["spec"].(map[string]any)["endpoints"] = []any{}
	if _, err := client.Update(ctx, live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reconcile(ctx, e, true); err != nil {
		t.Fatal(err)
	}
	live, err = client.Get(ctx, e.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	eps, _, err := unstructured.NestedSlice(live.Object, "spec", "endpoints")
	if err != nil || len(eps) != 1 || live.GetAnnotations()["note"] != "keep" {
		t.Fatal("drift not repaired or annotation lost")
	}
	base := n.instances[0]
	for _, change := range []func(*nacosmodel.Instance){
		func(m *nacosmodel.Instance) { m.Healthy = false },
		func(m *nacosmodel.Instance) { m.Enable = false },
		func(m *nacosmodel.Instance) { m.Port = 1234 },
		func(m *nacosmodel.Instance) { m.Weight = 0 },
		func(m *nacosmodel.Instance) { m.Ip = "10.1.0.99" },
	} {
		item := base
		change(&item)
		n.instances = []nacosmodel.Instance{item}
		plan, err := c.Reconcile(ctx, e, false)
		if err != nil || len(plan.Provider) != 1 || len(plan.Consumer) != 2 {
			t.Fatalf("unexpected provider for %+v: %v", item, err)
		}
	}
}
