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

package istio

import (
	"encoding/json"
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func testBinding() Binding {
	return Binding{
		Name: "orders", Namespace: "apps", ServicePort: 20880, DataPlane: DataPlaneXDS,
		Source: Source{Type: SourceNacos, ClusterID: "cluster-a", Network: "network-a",
			Nacos: &NacosSource{DiscoveryID: "nacos-a", ServiceName: "dubbo-orders", Endpoints: []Endpoint{
				{Address: "10.1.0.20", Port: 20881, Ready: true, Labels: map[string]string{"version": "canary", "security.istio.io/tlsMode": "istio"}},
				{Address: "10.1.0.10", Port: 20880, Ready: true, Labels: map[string]string{"version": "stable", "security.istio.io/tlsMode": "istio"}},
				{Address: "10.1.0.30", Port: 20880, Ready: false},
			}}},
		ServerIdentity: []string{"spiffe://cluster.local/ns/apps/sa/orders"},
		Policy: Policy{TimeoutMillis: 1500, MaxRequests: 100, Subsets: []Subset{
			{Name: "stable", Labels: map[string]string{"version": "stable"}, Weight: 90},
			{Name: "canary", Labels: map[string]string{"version": "canary"}, Weight: 10},
		}},
	}
}

func TestZooKeeperAndNacosCompileTheSameResources(t *testing.T) {
	n := testBinding()
	z := n
	z.Source.Type = SourceZooKeeper
	z.Source.ZooKeeper, z.Source.Nacos = n.Source.Nacos, nil
	first, err := Compile(n)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Compile(z)
	if err != nil || !reflect.DeepEqual(first.Plans, other.Plans) {
		t.Fatal("source changed mTLS, endpoint or traffic policy", err)
	}
	z.Source.Nacos = n.Source.Nacos
	if _, err = Compile(z); err == nil {
		t.Fatal("accepted overlapping authorities")
	}
	z.Source.Nacos = nil
	z.Source.ZooKeeper = nil
	z.Source.Dual = &DualSource{Authority: SourceNacos}
	z.Source.Type = SourceDualZooKeeper
	if _, err = Compile(z); err == nil {
		t.Fatal("accepted Nacos authority for dual ZooKeeper")
	}
}

func TestIstioCompilerPolicyAcrossSources(t *testing.T) {
	nacos := testBinding()
	before, _ := json.Marshal(nacos)
	nacosPreview, err := Compile(nacos)
	if err != nil {
		t.Fatal(err)
	}
	kubernetes := nacos
	kubernetes.Source = Source{Type: SourceKubernetes, ClusterID: "cluster-b", Network: "network-b",
		Kubernetes: &KubernetesSource{ServiceName: "orders"}}
	kubePreview, err := Compile(kubernetes)
	if err != nil {
		t.Fatal(err)
	}
	if nacosPreview.Hostname != kubePreview.Hostname || nacosPreview.Hostname != "orders.apps.svc.cluster.local" {
		t.Fatalf("sources have different logical destinations: %q %q", nacosPreview.Hostname, kubePreview.Hostname)
	}
	for _, kind := range []string{"DestinationRule", "VirtualService"} {
		a, b := findPlan(t, nacosPreview, kind), findPlan(t, kubePreview, kind)
		if !reflect.DeepEqual(a.Resource.Object, b.Resource.Object) {
			t.Fatalf("%s policy depends on source type", kind)
		}
		if a.ClusterID != "cluster-a" || b.ClusterID != "cluster-b" {
			t.Fatal("lost publish target cluster")
		}
	}
	if len(kubePreview.Plans) != 2 || len(nacosPreview.Plans) != 3 {
		t.Fatal("native discovery must not write Services or duplicate endpoints")
	}
	for _, preview := range []*Preview{kubePreview, nacosPreview} {
		for _, plan := range preview.Plans {
			scope, _, err := unstructured.NestedStringSlice(plan.Resource.Object, "spec", "exportTo")
			if err != nil || !reflect.DeepEqual(scope, []string{"."}) || plan.Operation != "apply" ||
				plan.Resource.GetAPIVersion() != "networking.istio.io/v1" || len(plan.Resource.GetLabels()) != 1 ||
				plan.Resource.GetLabels()["app.kubernetes.io/managed-by"] != "dubbo-admin" {
				t.Fatalf("expected namespaced Istio resource: %v", plan)
			}
		}
	}
	dr := findPlan(t, nacosPreview, "DestinationRule")
	portPolicy, found, err := unstructured.NestedSlice(dr.Resource.Object, "spec", "trafficPolicy", "portLevelSettings")
	if err != nil || !found || len(portPolicy) != 1 {
		t.Fatalf("missing port-scoped policy: %v", dr.Resource.Object)
	}
	port := portPolicy[0].(map[string]any)["port"].(map[string]any)["number"]
	if port != int64(20880) {
		t.Fatalf("policy targets other service ports: %v", port)
	}
	vs := findPlan(t, nacosPreview, "VirtualService")
	httpRules, _, _ := unstructured.NestedSlice(vs.Resource.Object, "spec", "http")
	match := httpRules[0].(map[string]any)["match"].([]any)[0].(map[string]any)
	if match["port"] != int64(20880) {
		t.Fatal("routing policy affects unrelated service ports")
	}
	after, _ := json.Marshal(nacos)
	if string(before) != string(after) {
		t.Fatal("compiler mutated its source snapshot or policy")
	}
}

func TestIstioCompilerReadySnapshotAndRemoval(t *testing.T) {
	b := testBinding()
	preview, err := Compile(b)
	if err != nil {
		t.Fatal(err)
	}
	se := findPlan(t, preview, "ServiceEntry").Resource
	endpoints, _, _ := unstructured.NestedSlice(se.Object, "spec", "endpoints")
	if len(endpoints) != 2 {
		t.Fatalf("unready Nacos endpoint published: %v", endpoints)
	}
	first, second := endpoints[0].(map[string]any), endpoints[1].(map[string]any)
	if first["address"] != "10.1.0.10" || second["address"] != "10.1.0.20" {
		t.Fatal("unstable endpoint ordering")
	}
	if second["ports"].(map[string]any)["grpc-triple"] != int64(20881) || second["network"] != "network-a" {
		t.Fatal("lost physical target port or network identity")
	}
	b.Source.Nacos.Endpoints = nil
	empty, err := Compile(b)
	if err != nil {
		t.Fatal(err)
	}
	emptySE := findPlan(t, empty, "ServiceEntry").Resource
	endpoints, found, _ := unstructured.NestedSlice(emptySE.Object, "spec", "endpoints")
	if !found || len(endpoints) != 0 {
		t.Fatal("empty snapshot must explicitly remove stale endpoints")
	}
}

func TestIstioCompilerRejectsAmbiguousBindings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Binding)
	}{
		{"missing cluster", func(b *Binding) { b.Source.ClusterID = "" }},
		{"missing network", func(b *Binding) { b.Source.Network = "" }},
		{"unknown execution mode", func(b *Binding) { b.DataPlane = "legacy" }},
		{"no server identity", func(b *Binding) { b.ServerIdentity = nil }},
		{"identity from another namespace", func(b *Binding) { b.ServerIdentity[0] = "spiffe://cluster.local/ns/other/sa/orders" }},
		{"invalid identity", func(b *Binding) { b.ServerIdentity[0] = "https://orders" }},
		{"identity with port", func(b *Binding) { b.ServerIdentity[0] = "spiffe://cluster.local:123/ns/apps/sa/orders" }},
		{"ambiguous source", func(b *Binding) { b.Source.Kubernetes = &KubernetesSource{ServiceName: "orders"} }},
		{"invalid endpoint", func(b *Binding) { b.Source.Nacos.Endpoints[0].Address = "localhost" }},
		{"undeclared native mTLS", func(b *Binding) { delete(b.Source.Nacos.Endpoints[0].Labels, "security.istio.io/tlsMode") }},
		{"duplicate endpoint", func(b *Binding) {
			b.Source.Nacos.Endpoints = append(b.Source.Nacos.Endpoints, b.Source.Nacos.Endpoints[0])
		}},
		{"invalid physical port", func(b *Binding) { b.Source.Nacos.Endpoints[0].Port = 70000 }},
		{"mismatched native service", func(b *Binding) {
			b.Source = Source{Type: SourceKubernetes, ClusterID: "b", Network: "b", Kubernetes: &KubernetesSource{ServiceName: "another-service"}}
		}},
		{"invalid weights", func(b *Binding) { b.Policy.Subsets[0].Weight = 50 }},
		{"duplicate subsets", func(b *Binding) { b.Policy.Subsets[1].Name = "stable" }},
		{"missing subset labels", func(b *Binding) { b.Policy.Subsets[0].Labels = nil }},
		{"negative timeout", func(b *Binding) { b.Policy.TimeoutMillis = -1 }},
		{"overflow timeout", func(b *Binding) { b.Policy.TimeoutMillis = 1 << 62 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBinding()
			tc.mutate(&b)
			if _, err := Compile(b); err == nil {
				t.Fatal("invalid binding accepted")
			}
		})
	}
}

func findPlan(t *testing.T, preview *Preview, kind string) ResourcePlan {
	t.Helper()
	for _, p := range preview.Plans {
		if p.Resource.GetKind() == kind {
			return p
		}
	}
	t.Fatalf("missing %s plan", kind)
	return ResourcePlan{}
}
