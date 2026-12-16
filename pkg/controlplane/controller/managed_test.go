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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	apps "k8s.io/api/apps/v1"
	auth "k8s.io/api/authentication/v1"
	core "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	ktest "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func newPlatform() *Platform {
	lists := map[schema.GroupVersionResource]string{Bindings: "DubboBindingList", Policies: "DubboPolicyList", Workloads: "DubboWorkloadList"}
	for _, kind := range kinds {
		lists[resourceFor(kind)] = kind + "List"
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), lists)
	client.PrependReactor("create", "*", func(action ktest.Action) (bool, runtime.Object, error) {
		obj := action.(ktest.CreateAction).GetObject().(*unstructured.Unstructured)
		obj.SetResourceVersion("1")
		obj.SetUID(types.UID(obj.GetKind() + "-" + obj.GetName()))
		return false, nil, nil
	})
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("create", "services", func(action ktest.Action) (bool, runtime.Object, error) {
		obj := action.(ktest.CreateAction).GetObject().(*core.Service)
		obj.UID = types.UID("uid-" + obj.Name)
		return false, nil, nil
	})
	return &Platform{Kube: kube, Dynamic: client, Namespace: "apps", Cluster: "c1", Network: "n1", NacosGroup: "TRADE"}
}

var inventory = workload.Contract{Interface: "io.demo.Inventory", Protocol: "tri", Group: "blue", Version: "1"}

func examplePod(name, service, ip, version, source string) *core.Pod {
	return &core.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "apps", UID: types.UID(name),
		Labels: map[string]string{workload.Managed: "true", workload.Service: service, workload.Source: source, accountKey: service, "version": version}},
		Spec: core.PodSpec{ServiceAccountName: service}, Status: core.PodStatus{PodIP: ip, Phase: core.PodRunning,
			Conditions: []core.PodCondition{{Type: core.PodReady, Status: core.ConditionTrue}}}}
}

func TestManagedPolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	p := newPlatform()
	now := time.Now()
	p.Now = func() time.Time { return now }
	consumer := examplePod("client", "order", "10.0.0.2", "v1", "kubernetes")
	request := workload.Declaration{Application: "order", SDKVersion: "3.3.8", Capabilities: "triple-v1", Port: 50051, References: []workload.Contract{inventory}, Started: true}
	check := func(size int) {
		t.Helper()
		snapshot, err := p.Exchange(ctx, consumer, request)
		if err != nil || len(snapshot.Bindings) != size {
			t.Fatalf("want %d, got %+v %v", size, snapshot, err)
		}
		if size == 1 && snapshot.Bindings[0].Target != "tri://inventory.apps.svc.cluster.local:50051" {
			t.Fatal(snapshot)
		}
	}
	check(0)
	pods := []*core.Pod{examplePod("one", "inventory", "10.0.0.3", "v1", "kubernetes"), examplePod("two", "inventory", "10.0.0.4", "v2", "kubernetes")}
	slice := &discovery.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "inventory-a", Namespace: "apps",
		Labels:          map[string]string{discovery.LabelServiceName: "inventory"},
		OwnerReferences: []metav1.OwnerReference{{Kind: "Service", Name: "inventory", UID: "uid-inventory", Controller: ptr.To(true)}}},
		Ports: []discovery.EndpointPort{{Port: ptr.To(int32(50051))}}}
	for index, pod := range pods {
		if _, err := p.Kube.CoreV1().Pods("apps").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		d := workload.Declaration{Application: "inventory", Port: 50051, Providers: []workload.Contract{inventory}}
		if _, err := p.Exchange(ctx, pod, d); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			check(0)
		}
		svc, err := p.Kube.CoreV1().Services("apps").Get(ctx, "inventory", metav1.GetOptions{})
		if err != nil || svc.Spec.PublishNotReadyAddresses {
			t.Fatalf("missing safe Service before LDS %v", err)
		}
		d.Started = true
		d.Ready = true
		if _, err := p.Exchange(ctx, pod, d); err != nil {
			t.Fatal(err)
		}
		slice.Endpoints = append(slice.Endpoints, discovery.Endpoint{Addresses: []string{pod.Status.PodIP}, Conditions: discovery.EndpointConditions{Ready: ptr.To(true)},
			TargetRef: &core.ObjectReference{Kind: "Pod", Namespace: "apps", Name: pod.Name, UID: pod.UID}})
	}
	if _, err := p.Kube.DiscoveryV1().EndpointSlices("apps").Create(ctx, slice, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	view, err := p.View(ctx, "inventory")
	if err != nil || len(view.Instances) != 2 || !view.Instances[0].Available || !view.Instances[1].Available || len(view.Consumers) != 1 {
		t.Fatalf("%+v %v", view, err)
	}
	change := ChangeRequest{Policy: &istio.Policy{Subsets: []istio.Subset{
		{Name: "stable", Labels: map[string]string{"version": "v1"}, Weight: 90},
		{Name: "canary", Labels: map[string]string{"version": "v2"}, Weight: 10},
	}}, Reason: "canary", RequestID: "r1"}
	preview, err := p.Preview(ctx, "inventory", change)
	if err != nil {
		t.Fatal(err)
	}
	changed := view
	changed.Coverage.Clients = append([]ClientStatus(nil), view.Coverage.Clients...)
	changed.Coverage.Clients[0].SDKVersion = "3.3.9"
	if next, err := proposal(changed, change); err != nil || next.Digest == preview.Digest {
		t.Fatal("client upgrade did not invalidate preview", err)
	}
	changed.Coverage.Clients[0].Capabilities = "unknown"
	if _, err := proposal(changed, change); err == nil {
		t.Fatal("accepted an unknown client contract")
	}
	change.Digest = preview.Digest
	change.Policy.TimeoutMillis = 500
	if _, err := p.Publish(ctx, "inventory", "local:admin", change); err == nil {
		t.Fatal("accepted changed preview")
	}
	change.Policy.TimeoutMillis = 0
	rev, err := p.Publish(ctx, "inventory", "local:admin", change)
	if err != nil || rev.Number != 1 {
		t.Fatal(err, rev)
	}
	again, err := p.Publish(ctx, "inventory", "local:admin", change)
	if err != nil || again.Number != 1 {
		t.Fatal(err)
	}
	if err := p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	view, err = p.View(ctx, "inventory")
	if err != nil || view.Policy.Status.Observed != 1 || view.Policy.Status.State != "Written" {
		t.Fatal(err, view.Policy)
	}
	vs, err := p.Dynamic.Resource(resourceFor("VirtualService")).Namespace("apps").Get(ctx, "dubbo-inventory", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rules, _, _ := unstructured.NestedSlice(vs.Object, "spec", "http")
	if len(rules[0].(map[string]any)["route"].([]any)) != 2 {
		t.Fatal(rules)
	}
	written, err := p.ReadPolicy(ctx, "inventory", view.UID)
	if err != nil || written.Status.State != "Written" || len(written.Status.Resources) != 2 {
		t.Fatal("missing Kubernetes receipts", written.Status, err)
	}
	for _, receipt := range written.Status.Resources {
		if receipt.UID == "" || receipt.ResourceVersion == "" || len(receipt.Digest) != 64 {
			t.Fatal(receipt)
		}
	}
	change.RequestID = "r2"
	if _, err := p.Publish(ctx, "inventory", "local:admin", change); err == nil {
		t.Fatal("stale revision accepted")
	}
	rollback := ChangeRequest{Expected: 1, Rollback: ptr.To(int64(0)), Reason: "restore", RequestID: "r3"}
	back, err := p.Preview(ctx, "inventory", rollback)
	if err != nil {
		t.Fatal(err)
	}
	rollback.Digest = back.Digest
	restored, err := p.Publish(ctx, "inventory", "local:admin", rollback)
	if err != nil || restored.Number != 2 || len(restored.Policy.Subsets) != 0 {
		t.Fatal(err, restored)
	}
	if err := p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(31 * time.Second)
	check(0)
}

func TestManagedRegistryRequiresCurrentPodUID(t *testing.T) {
	for _, typ := range []string{istio.SourceNacos, istio.SourceZooKeeper} {
		t.Run(typ, func(t *testing.T) {
			p := newPlatform()
			ctx := context.Background()
			pod := examplePod("one", "trade-orders", "10.1.2.3", "canary", typ)
			_, _ = p.Kube.CoreV1().Pods("apps").Create(ctx, pod, metav1.CreateOptions{})
			source := &testRegistry{instances: []nacosmodel.Instance{{Ip: pod.Status.PodIP, Port: 17070, Healthy: true, Enable: true, Weight: 1,
				Metadata: map[string]string{"dubbo.apache.org/pod-uid": "old"}}}}
			p.Nacos = source
			zk := &testZooKeeperSnapshot{members: map[string]string{"old": pod.Status.PodIP}}
			p.ZooKeeper = zk
			decl := workload.Declaration{Application: "trade-orders", Port: 17070, Providers: []workload.Contract{inventory}, Started: true, Ready: true}
			if _, err := p.Exchange(ctx, pod, decl); err != nil {
				t.Fatal(err)
			}
			check := func(n int) {
				t.Helper()
				view, err := p.View(ctx, "trade-orders")
				if err != nil || len(view.Binding.Source.Registry().Endpoints) != n {
					t.Fatalf("%v %#v", err, view)
				}
				if err := p.ReconcileAll(ctx); err != nil {
					t.Fatal(err)
				}
				obj, err := p.Dynamic.Resource(resourceFor("ServiceEntry")).Namespace("apps").Get(ctx, "dubbo-trade-orders", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				eps, _, _ := unstructured.NestedSlice(obj.Object, "spec", "endpoints")
				if len(eps) != n {
					t.Fatal(eps)
				}
			}
			check(0)
			source.instances[0].Metadata["dubbo.apache.org/pod-uid"] = "one"
			zk.members = map[string]string{"one": "10.1.2.4"}
			if typ == istio.SourceZooKeeper {
				check(0)
			}
			zk.members["one"] = pod.Status.PodIP
			check(1)
			source.down, zk.down = true, true
			if err := p.ReconcileAll(ctx); err == nil {
				t.Fatal("outage classified as empty source")
			}
			assertRetained := func(want int) {
				t.Helper()
				obj, err := p.Dynamic.Resource(resourceFor("ServiceEntry")).Namespace("apps").Get(ctx, "dubbo-trade-orders", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				eps, _, _ := unstructured.NestedSlice(obj.Object, "spec", "endpoints")
				if len(eps) != want {
					t.Fatalf("retained %d, want %d", len(eps), want)
				}
			}
			assertRetained(1)
			if _, err := p.Preview(ctx, "trade-orders", ChangeRequest{Policy: &istio.Policy{}}); err == nil {
				t.Fatal("allowed publishing during registry outage")
			}
			pods := p.Kube.CoreV1().Pods("apps")
			if err := pods.Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			replacement := pod.DeepCopy()
			replacement.Name = "replacement"
			replacement.UID = "new-uid"
			if _, err := pods.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Exchange(ctx, replacement, decl); err != nil {
				t.Fatal(err)
			}
			if err := p.ReconcileAll(ctx); err == nil {
				t.Fatal("expected degraded state")
			}
			assertRetained(0)
			source.down, zk.down = false, false
			check(0)
			zk.members = map[string]string{"new-uid": pod.Status.PodIP}
			source.instances[0].Metadata[podUIDLabel] = "new-uid"
			check(1)
			source.instances[0].Healthy = false
			clear(zk.members)
			check(0)
		})
	}
}

func TestPruneMismatchedProviderBeforeLeaseExpiry(t *testing.T) {
	for _, source := range []string{"nacos", "dual"} {
		t.Run(source, func(t *testing.T) {
			p := newPlatform()
			ctx := context.Background()
			now := time.Now()
			p.Now = func() time.Time { return now }
			pods := p.Kube.CoreV1().Pods("apps")
			registry := &testRegistry{}
			p.Nacos = registry
			decl := workload.Declaration{Application: "trade-orders", Port: 17070, Providers: []workload.Contract{inventory}, Started: true, Ready: true}
			add := func(name, ip string) *core.Pod {
				pod := examplePod(name, "trade-orders", ip, "v1", source)
				if _, err := pods.Create(ctx, pod, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				registry.instances = append(registry.instances, nacosmodel.Instance{Ip: ip, Port: 17070, Healthy: true,
					Enable: true, Weight: 1, Metadata: map[string]string{podUIDLabel: name}})
				if _, err := p.Exchange(ctx, pod, decl); err != nil {
					t.Fatal(err)
				}
				return pod
			}
			bad := add("one", "10.1.2.3")
			add("two", "10.1.2.4")
			if source == "dual" {
				req := ChangeRequest{Authority: "nacos", Policy: &istio.Policy{}, RequestID: "nacos", Reason: "test"}
				preview, err := p.Preview(ctx, "trade-orders", req)
				if err != nil {
					t.Fatal(err)
				}
				req.Digest = preview.Digest
				if _, err := p.Publish(ctx, "trade-orders", "local:admin", req); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.ReconcileAll(ctx); err != nil {
				t.Fatal(err)
			}
			assertMembers := func(count int) {
				t.Helper()
				obj, err := p.Dynamic.Resource(resourceFor("ServiceEntry")).Namespace("apps").Get(ctx, "dubbo-trade-orders", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				eps, _, err := unstructured.NestedSlice(obj.Object, "spec", "endpoints")
				if err != nil || len(eps) != count || count == 1 && eps[0].(map[string]any)["address"] != "10.1.2.4" {
					t.Fatalf("expected %d eligible endpoints, got %v: %v", count, eps, err)
				}
			}
			assertMembers(2)
			bad.Labels[accountKey] = "mismatch"
			if _, err := pods.Update(ctx, bad, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			add("three", "10.1.2.5")
			for _, down := range []bool{false, true} {
				registry.down = down
				if err := p.ReconcileAll(ctx); err == nil {
					t.Fatal("expected identity conflict")
				}
				assertMembers(1)
			}
			registry.down = false
			bad.Labels[accountKey] = "trade-orders"
			if _, err := pods.Update(ctx, bad, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := p.ReconcileAll(ctx); err != nil {
				t.Fatal(err)
			}
			assertMembers(3)
		})
	}
}

func TestWorkloadIdentityAndInjection(t *testing.T) {
	p := newPlatform()
	ctx := context.Background()
	inject := Injector{Namespace: "apps", Endpoint: "https://control", Image: "agent", Source: "kubernetes"}
	dep := &apps.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "inventory", UID: "dep"}}
	dep.Spec.Template.Spec.Containers = []core.Container{{Name: "sdk", Image: "my-app"}}
	dep.Spec.Template.Spec.ServiceAccountName = "inventory"
	raw, _ := json.Marshal(dep)
	patchData, err := inject.mutate(dep)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(patchData)
	ops, err := jsonpatch.DecodePatch(data)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ops.Apply(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(result, dep); err != nil {
		t.Fatal(err)
	}
	again, err := inject.mutate(dep)
	if err != nil || len(again) != 0 {
		t.Fatalf("not idempotent %v", err)
	}
	tmpl := dep.Spec.Template
	if *tmpl.Spec.Containers[1].SecurityContext.RunAsUser != 65532 {
		t.Fatal("agent needs write access to the image's private /tmp")
	}
	agent := tmpl.Spec.Containers[1]
	if agent.Name != "dubbo-agent" || agent.Image != inject.Image || agent.Args[0] != "-endpoint" ||
		!reflect.DeepEqual(agent.ReadinessProbe.Exec.Command, []string{"/dubbo-agent", "ready"}) {
		t.Fatal("expected a standalone agent", agent)
	}
	legacy := dep.DeepCopy()
	old := &legacy.Spec.Template.Spec.Containers[1]
	old.Image = "apache/dubbo-controller:old"
	old.Args = append([]string{"agent"}, old.Args...)
	old.ReadinessProbe.Exec.Command[0] = "/dubbo-controller"
	migration, err := inject.mutate(legacy)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(migration)
	upgrade, err := jsonpatch.DecodePatch(encoded)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(legacy)
	after, err := upgrade.Apply(before)
	if err != nil {
		t.Fatal(err)
	}
	var updated apps.Deployment
	if err := json.Unmarshal(after, &updated); err != nil || !reflect.DeepEqual(updated.Spec.Template, tmpl) {
		t.Fatalf("legacy agent upgrade differs from fresh injection: %s (%v)", encoded, err)
	}
	upgraded := inject
	upgraded.Image += "-new"
	changes, err := upgraded.mutate(dep)
	if err != nil || len(changes) != 1 || changes[0].Path != "/spec/template/spec/containers/1/image" || changes[0].Value != upgraded.Image {
		t.Fatalf("unexpected upgrade patch %v %v", changes, err)
	}
	if len(tmpl.Spec.Containers) != 2 || len(tmpl.Spec.Containers[0].VolumeMounts) != 1 || tmpl.Spec.Containers[0].VolumeMounts[0].Name != "dubbo-socket" ||
		tmpl.Annotations[injectionTemplate] != "grpc-agent" || !tmpl.Spec.Containers[0].VolumeMounts[0].ReadOnly {
		t.Fatal("unsafe mounts")
	}
	_, _ = p.Kube.AppsV1().Deployments("apps").Create(ctx, dep, metav1.CreateOptions{})
	rs := &apps.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "rs", UID: "rs",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(dep, apps.SchemeGroupVersion.WithKind("Deployment"))}}}
	rs.Spec.Template = tmpl
	_, _ = p.Kube.AppsV1().ReplicaSets("apps").Create(ctx, rs, metav1.CreateOptions{})
	pod := examplePod("provider", "inventory", "10.0.0.1", "v1", "kubernetes")
	pod.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(rs, apps.SchemeGroupVersion.WithKind("ReplicaSet"))}
	_, _ = p.Kube.CoreV1().Pods("apps").Create(ctx, pod, metav1.CreateOptions{})
	uid := "unavailable"
	p.Kube.(*fake.Clientset).PrependReactor("create", "tokenreviews", func(action ktest.Action) (bool, runtime.Object, error) {
		if uid == "unavailable" {
			return true, nil, errors.New("timed out")
		}
		review := action.(ktest.CreateAction).GetObject().(*auth.TokenReview)
		if !reflect.DeepEqual(review.Spec.Audiences, []string{workload.Audience}) {
			t.Fatal("wrong audience")
		}
		review.Status = auth.TokenReviewStatus{Authenticated: true, Audiences: review.Spec.Audiences, User: auth.UserInfo{
			Username: "system:serviceaccount:apps:inventory", Extra: map[string]auth.ExtraValue{
				"authentication.kubernetes.io/pod-name": {"provider"}, "authentication.kubernetes.io/pod-uid": {uid}}}}
		return true, review, nil
	})
	for _, step := range []struct {
		uid    string
		status int
	}{{"unavailable", http.StatusServiceUnavailable}, {"forged", http.StatusForbidden}, {"provider", http.StatusOK}} {
		uid = step.uid
		code := step.status
		req := httptest.NewRequest("POST", workload.SyncPath, bytes.NewBufferString(`{"application":"inventory","port":50051,"providers":[{"interface":"com.Inventory","protocol":"tri"}]}`))
		req.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		p.Sync(w, req)
		if w.Code != code {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	pod.Annotations = map[string]string{workload.Application: "forged-app"}
	if _, err := p.Kube.CoreV1().Pods("apps").Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", workload.SyncPath, bytes.NewBufferString(`{"application":"forged-app","port":50051}`))
	req.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	p.Sync(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("mutable Pod annotation accepted: %d", w.Code)
	}
}

func TestDualSourceMigration(t *testing.T) {
	for _, sourceType := range []string{istio.SourceDual, istio.SourceDualZooKeeper} {
		t.Run(sourceType, func(t *testing.T) {
			authority := istio.RegistryFor(sourceType)
			p := newPlatform()
			zk := &testZooKeeperSnapshot{members: map[string]string{}}
			p.ZooKeeper = zk
			ctx := context.Background()
			source := &testRegistry{instances: []nacosmodel.Instance{}}
			p.Nacos = source
			const name = "trade-orders"
			pod := examplePod("one", name, "10.1.2.3", "v1", sourceType)
			if _, err := p.Kube.CoreV1().Pods("apps").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			decl := workload.Declaration{Application: name, Port: 50051, Providers: []workload.Contract{inventory}, Started: true, Ready: true}
			if _, err := p.Exchange(ctx, pod, decl); err != nil {
				t.Fatal(err)
			}
			slice := &discovery.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "inbound-slice", Namespace: "apps",
				Labels:          map[string]string{discovery.LabelServiceName: "inbound-" + name},
				OwnerReferences: []metav1.OwnerReference{{Kind: "Service", Name: "inbound-" + name, UID: "uid-inbound-" + name, Controller: ptr.To(true)}}},
				Ports: []discovery.EndpointPort{{Port: ptr.To(int32(50051))}},
				Endpoints: []discovery.Endpoint{{Addresses: []string{pod.Status.PodIP}, Conditions: discovery.EndpointConditions{Ready: ptr.To(true)},
					TargetRef: &core.ObjectReference{Kind: "Pod", Namespace: "apps", Name: pod.Name, UID: pod.UID}}}}
			if _, err := p.Kube.DiscoveryV1().EndpointSlices("apps").Create(ctx, slice, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			request := ChangeRequest{Expected: 0, Policy: &istio.Policy{}, Reason: "move", Authority: authority, RequestID: "first"}
			if _, err := p.Preview(ctx, name, request); err == nil {
				t.Fatal("accepted cutover to empty authority")
			}
			publish := func(r ChangeRequest) {
				t.Helper()
				proposal, err := p.Preview(ctx, name, r)
				if err != nil {
					t.Fatal(err)
				}
				r.Digest = proposal.Digest
				if _, err = p.Publish(ctx, name, "local:admin", r); err != nil {
					t.Fatal(err)
				}
				if err = p.ReconcileAll(ctx); err != nil {
					t.Fatal(err)
				}
			}
			check := func(authority string, count int) {
				t.Helper()
				view, err := p.View(ctx, name)
				if err != nil || view.Binding.Source.Dual.Authority != authority || len(view.Binding.Source.Dual.Endpoints) != count {
					t.Fatalf("wrong authority or size: %v %#v", err, view)
				}
				obj, err := p.Dynamic.Resource(resourceFor("ServiceEntry")).Namespace("apps").Get(ctx, "dubbo-"+name, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				eps, _, _ := unstructured.NestedSlice(obj.Object, "spec", "endpoints")
				if len(eps) != count {
					t.Fatal(eps)
				}
			}
			source.instances = []nacosmodel.Instance{{Ip: pod.Status.PodIP, Port: 50051, Enable: true, Healthy: true, Weight: 1, Metadata: map[string]string{"dubbo.apache.org/pod-uid": "one"}}}
			zk.members[string(pod.UID)] = pod.Status.PodIP
			other := request
			other.Authority = istio.SourceZooKeeper
			if authority == istio.SourceZooKeeper {
				other.Authority = istio.SourceNacos
			}
			if _, err := p.Preview(ctx, name, other); err == nil {
				t.Fatal("accepted wrong registry")
			}
			request.Authority = "union"
			publish(request)
			check("union", 1)
			request.Expected = 1
			request.RequestID = "second"
			request.Authority = authority
			publish(request)
			check(authority, 1)
			source.down = true
			zk.down = true
			if err := p.ReconcileAll(ctx); err == nil {
				t.Fatal("outage classified as empty")
			}
			publish(ChangeRequest{Expected: 2, Rollback: ptr.To(int64(0)), RequestID: "third", Reason: "registry down"})
			check("kubernetes", 1)
			source.down = false
			zk.down = false
			request.Expected = 3
			request.RequestID = "fourth"
			publish(request)
			source.instances = []nacosmodel.Instance{}
			zk.members = map[string]string{}
			if err := p.ReconcileAll(ctx); err != nil {
				t.Fatal(err)
			}
			check(authority, 0)
			if _, err := p.Exchange(ctx, examplePod("two", name, "10.1.2.4", "v2", "kubernetes"), decl); err == nil {
				t.Fatal("created conflicting native service")
			}
		})
	}
}

func TestRoutingUpdatesSkipOnlyFreshHeartbeats(t *testing.T) {
	now := time.Now().UTC()
	makeRecord := func(expiry time.Time, ready bool, count int64) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{Object: map[string]any{
			"spec": map[string]any{"uid": "1", "service": "order", "expires": expiry.Format(time.RFC3339Nano),
				"declaration": map[string]any{"ready": ready, "served": map[string]any{"successful": count}, "reports": []any{map[string]any{"timeoutMillis": count}}}},
		}}
		obj.SetName("1")
		obj.SetLabels(map[string]string{manager: controllerName, workload.Service: "order"})
		return obj
	}
	before := makeRecord(now.Add(time.Second), true, 0)
	next := makeRecord(now.Add(time.Minute), true, 8)
	if routingChanged(before, next, now) || !routingChanged(before, next, now.Add(2*time.Second)) ||
		!routingChanged(before, makeRecord(now.Add(time.Minute), false, 0), now) {
		t.Fatal("renewal, lease revival and readiness changes must be distinguished")
	}
}

type blockedNaming struct {
	started chan struct{}
	resume  chan struct{}
}

func (*blockedNaming) ServerHealthy() bool { return true }
func (n *blockedNaming) SelectAllInstances(vo.SelectAllInstancesParam) ([]nacosmodel.Instance, error) {
	n.started <- struct{}{}
	<-n.resume
	return []nacosmodel.Instance{}, nil
}

func TestMembershipCancellationAndEmptySnapshot(t *testing.T) {
	n := &blockedNaming{started: make(chan struct{}, 10), resume: make(chan struct{})}
	p := &Platform{Nacos: n}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan []nacosmodel.Instance, 1)
	go func() { result <- p.membership(ctx, "test") }()
	<-n.started
	cancel()
	select {
	case got := <-result:
		if got != nil {
			t.Fatal("timeout became an empty registration")
		}
	case <-time.After(time.Second):
		close(n.resume)
		t.Fatal("lookup blocked the catalog")
	}
	close(n.resume)
	if got := p.membership(context.Background(), "test"); got == nil || len(got) != 0 {
		t.Fatal("healthy empty snapshot lost")
	}
}

func TestSDKReportInjectionAndRotation(t *testing.T) {
	i := Injector{Image: "agent", Source: "kubernetes", ReportBackend: "nacos", ReportSecret: "app-metadata", NacosSecret: "controller", NacosAddress: "registry:8848", NacosNamespace: "tenant"}
	if err := i.ValidateReport(); err != nil {
		t.Fatal(err)
	}
	dep := &apps.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "order"}}
	dep.Spec.Template.Spec.Containers = []core.Container{{Name: "sdk", Env: []core.EnvVar{{Name: "USER_VAR", Value: "kept"}}}}
	apply := func() {
		t.Helper()
		raw, _ := json.Marshal(dep)
		changes, err := i.mutate(dep)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(changes)
		ops, err := jsonpatch.DecodePatch(data)
		if err != nil {
			t.Fatal(err)
		}
		out, err := ops.Apply(raw)
		if err != nil {
			t.Fatal(err)
		}
		dep = new(apps.Deployment)
		if err = json.Unmarshal(out, dep); err != nil {
			t.Fatal(err)
		}
		if again, err := i.mutate(dep); err != nil || len(again) != 0 {
			t.Fatalf("not idempotent: %v %v", again, err)
		}
	}
	apply()
	env := dep.Spec.Template.Spec.Containers[0].Env
	if len(env) != 7 || env[2].Name != workloadNameEnv || env[2].Value != "order" || env[0].Value != "kept" || env[3].Value != "nacos://registry:8848" || env[4].Value != "tenant" || env[5].ValueFrom.SecretKeyRef.Name != "app-metadata" || env[6].ValueFrom.SecretKeyRef.Key != "NACOS_PASSWORD" || env[6].Value != "" {
		t.Fatalf("SDK injection: %+v", env)
	}
	dep.Spec.Template.Annotations[workload.Application] = "order-app"
	i.ReportBackend = "zookeeper"
	i.ReportSecret = "new-metadata"
	i.ZooKeeperAddress = "zk:2181"
	apply()
	env = dep.Spec.Template.Spec.Containers[0].Env
	if len(env) != 6 || env[2].Value != "order-app" || env[3].Value != "zookeeper://zk:2181" || env[4].ValueFrom.SecretKeyRef.Name != "new-metadata" || env[5].ValueFrom.SecretKeyRef.Key != "ZOOKEEPER_PASSWORD" {
		t.Fatalf("rotation: %+v", env)
	}
	i.ReportBackend = "disabled"
	i.ReportSecret = ""
	apply()
	if len(dep.Spec.Template.Spec.Containers[0].Env) != 3 {
		t.Fatal("stale metadata variables")
	}
	i.ReportBackend = "nacos"
	if i.ValidateReport() == nil {
		t.Fatal("required credentials absent")
	}
	i.ReportSecret = i.NacosSecret
	if i.ValidateReport() == nil {
		t.Fatal("registry credentials delegated")
	}
}
