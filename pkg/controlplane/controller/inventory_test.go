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
	"fmt"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func registeredService(t testing.TB, p *Platform, name string) {
	t.Helper()
	ctx := context.Background()
	pod := examplePod(name+"-pod", name, "10.1.0.2", "v1", "kubernetes")
	if _, err := p.Kube.CoreV1().Pods("apps").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	d := workload.Declaration{Application: name, Port: 50051, Ready: true, Started: true, Providers: []workload.Contract{inventory}}
	if _, err := p.Exchange(ctx, pod, d); err != nil {
		t.Fatal(err)
	}
}

func TestForeignMeshHosts(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		spec     map[string]any
		conflict bool
	}{
		{"VirtualService", map[string]any{"hosts": []any{"blue"}}, true},
		{"VirtualService", map[string]any{"hosts": []any{"*"}, "gateways": []any{"edge"}}, false},
		{"VirtualService", map[string]any{"hosts": []any{"*"}, "gateways": []any{"edge", "mesh"}}, true},
		{"DestinationRule", map[string]any{"host": "*.apps.svc.cluster.local"}, true},
		{"DestinationRule", map[string]any{"host": "*.other.svc.cluster.local"}, false},
		{"ServiceEntry", map[string]any{"hosts": []any{"BLUE.apps.svc.cluster.local."}}, true},
		{"ServiceEntry", map[string]any{"hosts": []any{"blue.apps.svc.cluster.local"}, "exportTo": []any{"other"}}, false},
	} {
		t.Run(fmt.Sprint(tc.kind, tc.spec), func(t *testing.T) {
			p, ctx := newPlatform(), context.Background()
			registeredService(t, p, "blue")
			change := ChangeRequest{Policy: &istio.Policy{TimeoutMillis: 250}, Reason: "test", RequestID: "new-timeout"}
			plan, err := p.Preview(ctx, "blue", change)
			if err != nil {
				t.Fatal(err)
			}
			change.Digest = plan.Digest
			client := p.Dynamic.Resource(resourceFor(tc.kind)).Namespace(p.Namespace)
			obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "networking.istio.io/v1", "kind": tc.kind, "metadata": map[string]any{"name": "foreign", "namespace": "apps"}, "spec": tc.spec}}
			initial, err := client.Create(ctx, obj, metav1.CreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			fake := p.Dynamic.(*dynamicfake.FakeDynamicClient)
			fake.ClearActions()
			_, preview := p.Preview(ctx, "blue", change)
			_, publish := p.Publish(ctx, "blue", "local:ops", change)
			reconcile := p.ReconcileAll(ctx)
			for _, err := range []error{preview, publish, reconcile} {
				if tc.conflict && (err == nil || !strings.Contains(err.Error(), "foreign")) || !tc.conflict && err != nil {
					t.Fatalf("unexpected conflict result: %v", err)
				}
			}
			if tc.conflict {
				assertReadOnly(t, fake)
			}
			current, err := client.Get(ctx, "foreign", metav1.GetOptions{})
			if err != nil || fingerprint(initial) != fingerprint(current) {
				t.Fatalf("foreign resource modified: %v", err)
			}
		})
	}
}

func populatedNamespace(t testing.TB, n int) *Platform {
	p := newPlatform()
	for i := 0; i < n; i++ {
		registeredService(t, p, fmt.Sprintf("service-%d", i))
	}
	if err := p.ReconcileAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSteadyStateReadBudget(t *testing.T) {
	p := populatedNamespace(t, 100)
	ctx := context.Background()
	c := ChangeRequest{Policy: &istio.Policy{TimeoutMillis: 250}, Reason: "test", RequestID: "test"}
	preview, err := p.Preview(ctx, "service-0", c)
	if err != nil {
		t.Fatal(err)
	}
	c.Digest = preview.Digest
	if _, err = p.Publish(ctx, "service-0", "local:ops", c); err != nil {
		t.Fatal(err)
	}
	if err = p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	dynamic, kube := p.Dynamic.(*dynamicfake.FakeDynamicClient), p.Kube.(*fake.Clientset)
	dynamic.ClearActions()
	kube.ClearActions()
	if err = p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	actions := append(dynamic.Actions(), kube.Actions()...)
	if len(actions) > 10 {
		t.Errorf("expected at most ten lists, got %d API calls", len(actions))
	}
	for _, a := range actions {
		if a.GetVerb() != "list" {
			t.Errorf("unexpected %s %s", a.GetVerb(), a.GetResource().Resource)
		}
	}
}
func BenchmarkReconcileNamespace(b *testing.B) {
	for _, n := range []int{10, 100, 500} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			p := populatedNamespace(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				p.Dynamic.(*dynamicfake.FakeDynamicClient).ClearActions()
				p.Kube.(*fake.Clientset).ClearActions()
				if err := p.ReconcileAll(context.Background()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
