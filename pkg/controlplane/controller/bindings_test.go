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
	"fmt"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"reflect"
	"strings"
	"testing"
)

func TestConsumerPinAndExistingService(t *testing.T) {
	p, ctx := newPlatform(), context.Background()
	svc := &core.Service{ObjectMeta: metav1.ObjectMeta{Name: "blue", Namespace: "apps", Labels: map[string]string{manager: "other"}, Annotations: map[string]string{
		"dubbo.apache.org/bind-application": "blue", "networking.istio.io/exportTo": ".",
	}}, Spec: core.ServiceSpec{Type: core.ServiceTypeClusterIP, ClusterIP: "10.2.3.4", Selector: map[string]string{
		workload.Managed: "true", workload.Service: "blue", workload.Source: "kubernetes", accountKey: "blue",
	}, Ports: []core.ServicePort{{Name: "grpc", Protocol: core.ProtocolTCP, Port: 8080, TargetPort: intstr.FromInt32(50051)}}}}
	client := p.Kube.CoreV1().Services("apps")
	initial, err := client.Create(ctx, svc, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d := workload.Declaration{Application: "blue", Port: 50051, Ready: true, Started: true, Providers: []workload.Contract{inventory}}
	blue := examplePod("blue-1", "blue", "10.0.1.1", "v1", "kubernetes")
	green := examplePod("green-1", "green", "10.0.1.2", "v1", "kubernetes")
	for _, pod := range []*core.Pod{blue, green} {
		if _, err := p.Kube.CoreV1().Pods(p.Namespace).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = p.Exchange(ctx, blue, d); err != nil {
		t.Fatal(err)
	}
	d.Application = "green"
	if _, err = p.Exchange(ctx, green, d); err != nil {
		t.Fatal(err)
	}
	caller := examplePod("order-1", "order", "10.0.1.3", "v1", "kubernetes")
	req := workload.Declaration{Application: "order", Port: 50051, Started: true, References: []workload.Contract{inventory}}
	check := func(want string) {
		t.Helper()
		result, err := p.Exchange(ctx, caller, req)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Unresolved) == 1 && result.Unresolved[0].Reason == want && len(result.Bindings) == 0 {
			return
		}
		if len(result.Bindings) == 1 && result.Bindings[0].Target == want && len(result.Unresolved) == 0 {
			return
		}
		t.Fatalf("want %s, got %+v", want, result)
	}
	assertClients := func(name string, want int) {
		t.Helper()
		view, err := p.View(ctx, name)
		if err != nil || view.Coverage.Expected != want || (len(view.Consumers) > 0) != (want > 0) {
			t.Fatalf("clients for %s: %v %+v %v", name, view.Consumers, view.Coverage, err)
		}
	}
	check("Ambiguous")
	assertClients("blue", 0)
	assertClients("green", 0)
	change := func(mode string) MappingChange {
		t.Helper()
		rows, _, err := p.mappings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range rows {
			if v.Consumer.Account != "order" {
				continue
			}
			cmd := MappingChange{Consumer: v.Consumer, Mode: mode, Reason: "rollout", Digest: v.Digest}
			if mode == "Pin" {
				for _, opt := range v.Options {
					if opt.Application == "blue" {
						cmd.Choice = opt.ID
					}
				}
			}
			if _, err = p.Bind(ctx, "local:ops", cmd); err != nil {
				t.Fatal(err)
			}
			return cmd
		}
		t.Fatal("missing consumer")
		return MappingChange{}
	}
	stale := change("Pin")
	check("tri://blue.apps.svc.cluster.local:8080")
	if _, err = p.Bind(ctx, "local:ops", stale); err == nil {
		t.Fatal("accepted stale binding")
	}
	other := examplePod("different", "order", "10.0.1.4", "v1", "kubernetes")
	other.Spec.ServiceAccountName = "another"
	if s, err := p.Exchange(ctx, other, req); err != nil || len(s.Bindings) != 0 {
		t.Fatal(s, err)
	}
	assertClients("blue", 1)
	assertClients("green", 0)
	stored, err := client.Get(ctx, "blue", metav1.GetOptions{})
	if err != nil || !reflect.DeepEqual(stored, initial) {
		t.Fatal("existing Service mutated", err)
	}
	if view, err := p.View(ctx, "blue"); err != nil || view.Binding.ServicePort != 8080 {
		t.Fatal(view, err)
	}
	if _, err = p.Exchange(ctx, blue, workload.Declaration{Application: "blue", Port: 50051, Stopping: true}); err != nil {
		t.Fatal(err)
	}
	check("PinnedUnavailable")
	change("Disabled")
	check("Disabled")
	assertClients("green", 1)
	change("Auto")
	check("tri://green.apps.svc.cluster.local:50051")
	stored.Spec.Selector[accountKey] = "wrong"
	if _, err = client.Update(ctx, stored, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	d.Application = "blue"
	if _, err = p.Exchange(ctx, blue, d); err == nil {
		t.Fatal("accepted a conflicting external selector")
	}
}

func TestScopedApplicationAndRevisions(t *testing.T) {
	const first = "391fa766d3b4118fce61a86c03a37555"
	const second = "aa1fa766d3b4118fce61a86c03a37555"
	const target = "tri://inventory.apps.svc.cluster.local:50051"
	for _, source := range []string{"kubernetes", "nacos", "zookeeper", "dual", "dual-zookeeper"} {
		t.Run(source, func(t *testing.T) {
			ctx, p := context.Background(), newPlatform()
			p.Nacos = &testRegistry{}
			p.ZooKeeper = &testZooKeeperSnapshot{}
			d := workload.Declaration{Application: "trade-orders", Port: 50051, Started: true, Ready: true,
				Incarnation: "b15f6a0d-fc31-4153-801d-fb3af963cbb0", MetadataRevision: first, Providers: []workload.Contract{inventory}}
			one := examplePod("one", "inventory", "10.0.1.1", "v1", source)
			two := examplePod("two", "inventory", "10.0.1.2", "v1", source)
			if source != "kubernetes" {
				if _, err := p.Exchange(ctx, one, d); err == nil {
					t.Fatal("unapproved registry alias")
				}
			}
			publish := func(pod *core.Pod) {
				t.Helper()
				pod.Annotations = map[string]string{workload.Application: d.Application}
				if snap, err := p.Exchange(ctx, pod, d); err != nil || snap.MetadataProtocol != workload.RevisionProtocol {
					t.Fatal(snap, err)
				}
			}
			publish(one)
			caller := examplePod("client", "cart", "10.0.2.1", "v1", "kubernetes")
			request := workload.Declaration{Application: "cart", Started: true, Port: 50051, References: []workload.Contract{inventory}}
			check := func(want ...string) string {
				t.Helper()
				snapshot, err := p.Exchange(ctx, caller, request)
				hint := snapshot.MetadataRevisions[target]
				if err != nil || len(snapshot.Bindings) != 1 || snapshot.Bindings[0].Target != target ||
					snapshot.Bindings[0].Application != d.Application || !reflect.DeepEqual(hint.Revisions, want) ||
					(len(want) > 0 && (hint.Application != d.Application || len(hint.Generation) != 64)) {
					t.Fatalf("unexpected mapping or revision hints: %+v %v", snapshot, err)
				}
				return hint.Generation
			}
			gen := check(first)
			publish(two)
			both := check(first)
			if gen == both {
				t.Fatal("membership change missed")
			}
			d.Incarnation = "215f6a0d-fc31-4153-801d-fb3af963cbb0"
			publish(two)
			if check(first) == both {
				t.Fatal("process replacement missed")
			}
			d.MetadataRevision = second
			publish(two)
			check(first, second)
			d.MetadataRevision = ""
			publish(two)
			check()
			d.Stopping = true
			d.Ready = false
			d.Started = false
			publish(two)
			check(first)
			request.References[0].Version = "unknown"
			snapshot, err := p.Exchange(ctx, caller, request)
			if err != nil || len(snapshot.MetadataRevisions) != 0 || len(snapshot.Bindings) != 0 {
				t.Fatal("hint outside authorized binding", snapshot, err)
			}
		})
	}
}

func TestRegistryMappingOnlyNarrowsAuthorizedAutoChoices(t *testing.T) {
	ctx, p := context.Background(), newPlatform()
	for i, app := range []string{"blue", "green"} {
		pod := examplePod(app, app, []string{"10.0.2.2", "10.0.2.3"}[i], "v1", "kubernetes")
		_, err := p.Exchange(ctx, pod, workload.Declaration{Application: app + "-app", Port: 50051, Started: true, Ready: true, Providers: []workload.Contract{inventory}})
		if err != nil {
			t.Fatal(err)
		}
	}
	caller := examplePod("cart", "cart", "10.0.2.4", "v1", "kubernetes")
	request := workload.Declaration{Application: "cart", Started: true, Port: 50051, References: []workload.Contract{inventory}}
	check := func(app, state string, apps ...string) MappingView {
		t.Helper()
		request.MappingCandidates = nil
		if len(apps) > 0 {
			request.MappingCandidates = map[string][]string{inventory.Interface: apps}
		}
		snap, err := p.Exchange(ctx, caller, request)
		if err != nil {
			t.Fatal(err)
		}
		rows, _, err := p.mappings(ctx)
		if err != nil || len(rows) != 1 || rows[0].State != state {
			t.Fatalf("mapping %v %v", rows, err)
		}
		if app == "" {
			if len(snap.Bindings) != 0 || len(snap.Unresolved) != 1 || snap.Unresolved[0].Reason != state || rows[0].Resolved != nil {
				t.Fatal("unexpected resolution", snap, rows)
			}
		} else if len(snap.Bindings) != 1 || snap.Bindings[0].Application != app || rows[0].Resolved == nil || rows[0].Resolved.Target != snap.Bindings[0].Target {
			t.Fatal("inconsistent selected target", snap, rows)
		}
		return rows[0]
	}
	check("", "Ambiguous")
	check("", "Ambiguous", "unknown")
	check("", "Ambiguous", "blue-app", "green-app")
	check("green-app", "Resolved", "green-app", "unknown")
	other := examplePod("other", "cart", "10.0.2.5", "v1", "kubernetes")
	if _, err := p.Exchange(ctx, other, request); err != nil {
		t.Fatal(err)
	}
	check("", "Ambiguous", "blue-app")
	request.Stopping, request.Started = true, false
	if _, err := p.Exchange(ctx, other, request); err != nil {
		t.Fatal(err)
	}
	request.Stopping, request.Started = false, true
	row := check("blue-app", "Resolved", "blue-app")
	change := MappingChange{Consumer: row.Consumer, Mode: "Pin", Digest: row.Digest, Reason: "operator selection", Choice: row.Resolved.ID}
	if _, err := p.Bind(ctx, "admin", change); err != nil {
		t.Fatal(err)
	}
	row = check("blue-app", "Resolved", "green-app")
	change.Mode, change.Choice, change.Digest = "Disabled", "", row.Digest
	if _, err := p.Bind(ctx, "admin", change); err != nil {
		t.Fatal(err)
	}
	check("", "Disabled", "blue-app")
}

func TestRevisionMembershipAtScale(t *testing.T) {
	if endpointKey("10.5.0.1", 50051) != "532c81ec6c66fb8c15f8c6225a15e436" || endpointKey("2001:db8::1", 50051) != "193666566a9d66e67f4188947211eb12" {
		t.Fatal("SDK endpoint key mismatch")
	}
	var records []Record
	for n := 0; n < 2048; n++ {
		records = append(records, Record{UID: fmt.Sprint(n), ServiceUID: "orders", Account: "seller", Source: "kubernetes", EndpointKey: endpointKey(fmt.Sprintf("10.5.%d.%d", n/256, n%256), 50051),
			Declaration: workload.Declaration{Application: "orders", Incarnation: "process", MetadataRevision: strings.Repeat("a", 32)}})
	}
	before, _ := revisionSet(records[:1])
	after, ok := revisionSet(records)
	key := records[0].EndpointKey
	data, _ := json.Marshal(after)
	if !ok || len(after.Members) != len(records) || len(data) >= workload.MaxBytes || len(after.Revisions) != 1 || before.Members[key] != after.Members[key] || before.Generation == after.Generation {
		t.Fatalf("membership size %d, payload %d", len(after.Members), len(data))
	}
	records[0].Declaration.Incarnation = "replacement"
	replaced, _ := revisionSet(records)
	if replaced.Members[key] == after.Members[key] || replaced.Authority != before.Authority {
		t.Fatal("IP reuse not fenced")
	}
	records[0].Declaration.MetadataRevision = strings.Repeat("b", 32)
	rolling, _ := revisionSet(records)
	if len(rolling.Revisions) != 2 || rolling.Members[key] == replaced.Members[key] {
		t.Fatal("rolling revision not fenced")
	}
	records[1].EndpointKey = key
	duplicate, ok := revisionSet(records)
	if !ok || duplicate.Members != nil || duplicate.Authority != "" {
		t.Fatal("ambiguous lease reused")
	}
	records[1].Declaration.MetadataRevision = ""
	if _, ok := revisionSet(records); ok {
		t.Fatal("legacy provider must force V1")
	}
}
