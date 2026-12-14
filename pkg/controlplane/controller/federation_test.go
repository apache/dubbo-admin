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
	"time"

	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func testSites() (Site, Site) {
	a := Site{Cluster: "alpha", Namespace: "east", Network: "n1", Management: "192.0.2.10:9443", Gateway: "192.0.2.11:15443", Exports: []Grant{{Service: "inventory", Account: "inventory"}}}
	b := Site{Cluster: "beta", Namespace: "west", Network: "n2", Management: "192.0.2.20:9443", Gateway: "192.0.2.21:15443"}
	return a, b
}

func TestIsolatedNetworkExchange(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0).UTC()
	a, b := testSites()
	provider, consumer := newPlatform(), newPlatform()
	connect := func(p *Platform, local, remote Site) {
		p.Now = func() time.Time { return now }
		p.Cluster, p.Namespace, p.Network = local.Cluster, local.Namespace, local.Network
		p.Federation = &Federation{Link: Link{Local: local, Remote: remote}}
		if err := p.Federation.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	connect(provider, a, b)
	connect(consumer, b, a)
	view := ServiceView{Application: "inventory", Contracts: []workload.Contract{inventory},
		Binding: istio.Binding{RouteName: "dubbo-9-abc", Name: "inventory", Namespace: "east", Source: istio.Source{ClusterID: "alpha", Network: "n1", Type: "nacos"},
			ServicePort: 50051, ServerIdentity: []string{"spiffe://cluster.local/ns/east/sa/inventory"},
			Policy: istio.Policy{TimeoutMillis: 1500, MaxRequests: 50, Subsets: []istio.Subset{
				{Name: "stable", Labels: map[string]string{"version": "v1"}, Weight: 90},
				{Name: "canary", Labels: map[string]string{"version": "v2"}, Weight: 10},
			}}},
		Instances: []Instance{
			{IP: "10.0.1.3", UID: "pod-uid-one", Version: "v1", Available: true},
			{IP: "10.0.1.4", UID: "pod-uid-two", Version: "v2", Available: true},
		},
	}
	broken := view
	broken.Binding.Name = "unavailable"
	broken.Error = "snapshot unavailable"
	provider.Federation.Local.Exports = append(provider.Federation.Local.Exports, Grant{Service: "unavailable", Account: "inventory"})
	if err := provider.exportServices(ctx, []ServiceView{broken, view}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("expected a per-service export failure, got %v", err)
	}
	_, snapshot, err := provider.bridgeRecord(ctx, "export")
	if err != nil || len(snapshot.Offers) != 1 {
		t.Fatal(snapshot, err)
	}
	public, _ := json.Marshal(snapshot)
	if strings.Contains(string(public), "10.0.1.") || strings.Contains(string(public), "pod-uid-") {
		t.Fatal("remote Pod identity leaked")
	}
	untrusted := snapshot
	untrusted.Offers = append([]Offer{}, snapshot.Offers...)
	untrusted.Offers[0].Account = "other"
	untrusted.Digest = untrusted.digest()
	if _, _, err := consumer.Federation.consume(now, untrusted); err == nil {
		t.Fatal("accepted changed provider identity")
	}
	routes := snapshot.Offers[0].Routes
	if len(routes) != 2 || routes[0].Weight != 90 || routes[1].Weight != 10 {
		t.Fatal(routes)
	}
	consumer.Federation.Pull = func(context.Context) (Exchange, error) { return snapshot, nil }
	if err = consumer.importServices(ctx); err != nil {
		t.Fatal(err)
	}
	pod := examplePod("client", "order", "10.0.1.3", "v1", "kubernetes")
	pod.Namespace = b.Namespace
	check := func(n int) {
		t.Helper()
		out, err := consumer.Exchange(ctx, pod, workload.Declaration{Application: "order", Port: 50051, Started: true, References: []workload.Contract{inventory}})
		if err != nil || len(out.Bindings) != n {
			t.Fatal(out, err)
		}
		if n == 1 {
			result := out.Bindings[0]
			if result.GatewayAddress != a.Gateway || result.GatewayIdentity != view.Binding.ServerIdentity[0] || !strings.HasSuffix(result.Target, ".east.dubbo.mesh:50051") {
				t.Fatal(result)
			}
		}
	}
	check(1)
	count := func(expected int) {
		t.Helper()
		total := 0
		for _, kind := range kinds {
			list, err := consumer.Dynamic.Resource(resourceFor(kind)).Namespace(b.Namespace).List(ctx, metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			total += len(list.Items)
			data, _ := json.Marshal(list.Items)
			if strings.Contains(string(data), "10.0.1.") || strings.Contains(string(data), "pod-uid-") {
				t.Fatal("consumer received remote Pod address")
			}
			if kind == "ServiceEntry" && expected != 0 && !strings.Contains(string(data), "192.0.2.11") {
				t.Fatal("gateway missing")
			}
		}
		if total != expected {
			t.Fatal(total)
		}
	}
	count(3)
	inspect := func(state string) {
		t.Helper()
		info, err := consumer.Bridges(ctx)
		if err != nil || info.Peer != "alpha" || len(info.Sides) != 2 || info.Sides[1].State != state || len(info.Sides[1].Items) != 1 || info.Sides[1].Items[0].Routes != 2 || info.Sides[1].Items[0].RouteName != "dubbo-9-abc" {
			t.Fatal(info, err)
		}
	}
	inspect("Current")
	gw := a.Exports[0].gateway(a, b.Namespace, snapshot.Offers[0])
	report := workload.Report{Target: fmt.Sprintf("tri://%s:50051", gw.Host()), Route: view.Binding.RouteName, Connection: "READY", Ready: true, Available: 2, TimeoutMillis: 1500}
	for _, k := range []string{"LDS", "RDS", "CDS", "EDS"} {
		report.Resources = append(report.Resources, workload.ResourceReport{Kind: k, Status: "ACKED", AcceptedAt: now.UnixMilli(), Version: "1"})
	}
	for _, route := range routes {
		report.Destinations = append(report.Destinations, workload.DestinationReport{Cluster: "outbound|50051|" + route.Subset + "|" + gw.Host(), Weight: int64(route.Weight), MaxRequests: 50})
	}
	report.Destinations[0].LastHit = "12345678-1234-1234-1234-123456789012:2"
	report.Destinations[0].Successful = 1
	report.Destinations[0].Logical.Successful = 1
	expectClients := func(expected GatewayClients) {
		t.Helper()
		_, err := consumer.Exchange(ctx, pod, workload.Declaration{Application: "order", Port: 50051, Started: true, SDKVersion: "3.3.8", Capabilities: "triple-v1", References: []workload.Contract{inventory}, Reports: []workload.Report{report}})
		if err != nil {
			t.Fatal(err)
		}
		status, err := consumer.Bridges(ctx)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(status)
		if got := status.Sides[1].Items[0].Clients; got == nil || *got != expected || strings.Contains(string(raw), "12345678-") {
			t.Fatalf("gateway clients %+v, expected %+v", got, expected)
		}
	}
	expectClients(GatewayClients{Expected: 1, Matched: 1, WithSuccess: 1})
	report.Destinations[0].Weight = 50
	expectClients(GatewayClients{Expected: 1})
	report.Destinations[0].Weight = 90
	report.Route = "old"
	expectClients(GatewayClients{Expected: 1})
	report.Resources[0].Status = "NACKED_ERROR"
	expectClients(GatewayClients{Expected: 1, Rejected: 1})
	vs, err := consumer.Dynamic.Resource(resourceFor("VirtualService")).Namespace(b.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || len(vs.Items) != 1 {
		t.Fatal(err)
	}
	body, _ := json.Marshal(vs.Items[0].Object["spec"])
	if !strings.Contains(string(body), "dubbo-9-abc") {
		t.Fatal("missing remote route name")
	}
	before := snapshot
	snapshot.Gateway = "10.0.1.3:50051"
	snapshot.Digest = snapshot.digest()
	if err = consumer.importServices(ctx); err == nil {
		t.Fatal("untrusted gateway accepted")
	}
	check(1)
	consumer.Federation.Pull = func(context.Context) (Exchange, error) { return Exchange{}, errors.New("disconnected") }
	now = now.Add(bridgeLease)
	if err = consumer.importServices(ctx); err == nil {
		t.Fatal("outage hidden")
	}
	check(0)
	count(0)
	inspect("Expired")
	now = now.Add(time.Second)
	if err = provider.exportServices(ctx, []ServiceView{view}); err != nil {
		t.Fatal(err)
	}
	consumer.Federation.Pull = func(ctx context.Context) (Exchange, error) {
		_, e, err := provider.bridgeRecord(ctx, "export")
		return e, err
	}
	if err = consumer.importServices(ctx); err != nil {
		t.Fatal(err)
	}
	check(1)
	now = now.Add(time.Second)
	if err = provider.exportServices(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err = consumer.importServices(ctx); err != nil {
		t.Fatal(err)
	}
	check(0)
	count(0)
	before.Issued = now.Add(-time.Second)
	before.Digest = before.digest()
	consumer.Federation.Pull = func(context.Context) (Exchange, error) { return before, nil }
	if err = consumer.importServices(ctx); err == nil {
		t.Fatal("out-of-order replay")
	}
	check(0)
}

func TestPrecisionAndEmptyExport(t *testing.T) {
	var members []Instance
	for i := 0; i < 101; i++ {
		members = append(members, Instance{UID: fmt.Sprint(i), Available: true})
	}
	if _, err := allocate(members, istio.Policy{}, 50051); err == nil {
		t.Fatal("truncated overcapacity")
	}
	got, err := allocate(members[:3], istio.Policy{}, 50051)
	if err != nil || len(got) != 3 || got[0].Weight != 34 || got[1].Weight != 33 || got[2].Weight != 33 {
		t.Fatal(got, err)
	}
	a, b := testSites()
	f := Federation{Link: Link{Local: a, Remote: b}}
	empty, resources, err := f.publish(time.Now(), nil)
	if err != nil || empty.Offers == nil || len(resources) != 0 {
		t.Fatal(empty, err)
	}
}

func TestTemporaryProbeGrantExpires(t *testing.T) {
	ctx := context.Background()
	a, b := testSites()
	p := newPlatform()
	p.Federation = &Federation{Link: Link{Local: a, Remote: b}}
	now := time.Unix(500, 0).UTC()
	p.Now = func() time.Time { return now }
	grant := ProbeGrant{Service: "inventory-verify-abcdef012345", Provider: a.Cluster, Consumer: b.Cluster, Expires: now.Add(6 * time.Minute)}
	raw, _ := json.Marshal(grant)
	cm := &core.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: ProbeAccess, Namespace: p.Namespace, CreationTimestamp: metav1.NewTime(now), Labels: map[string]string{manager: "dubbo-admin-installer"}}, Data: map[string]string{"grant.json": string(raw)}}
	if _, err := p.Kube.CoreV1().ConfigMaps(p.Namespace).Create(ctx, cm, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	current, err := p.effectiveLink(ctx)
	if err != nil || len(current.Local.Exports) != 2 || current.Local.Exports[1].Account != "dubbo-verify" || len(p.Federation.Local.Exports) != 1 {
		t.Fatal(current, err)
	}
	now = grant.Expires
	expired, err := p.effectiveLink(ctx)
	if err != nil || len(expired.Local.Exports) != 1 {
		t.Fatal(expired, err)
	}
}

func TestPreflightExportCapacityAndDigest(t *testing.T) {
	ctx := context.Background()
	p := newPlatform()
	a, b := testSites()
	p.Namespace, p.Cluster, p.Network = a.Namespace, a.Cluster, a.Network
	p.Federation = &Federation{Link: Link{Local: a, Remote: b}}
	view := ServiceView{UID: "test", Application: "inventory", Contracts: []workload.Contract{inventory}, Binding: istio.Binding{
		Name: "inventory", Namespace: a.Namespace, DataPlane: istio.DataPlaneXDS, Source: istio.Source{Type: istio.SourceKubernetes, ClusterID: a.Cluster, Network: a.Network, Kubernetes: &istio.KubernetesSource{ServiceName: "inventory"}}, ServicePort: 50051, ServerIdentity: []string{"spiffe://cluster.local/ns/east/sa/inventory"}}}
	for i := 1; i <= 3; i++ {
		version := "v2"
		if i == 1 {
			version = "v1"
		}
		view.Instances = append(view.Instances, Instance{IP: fmt.Sprintf("10.1.0.%d", i), UID: fmt.Sprint(i), Available: true, Version: version})
	}
	req := ChangeRequest{Policy: &istio.Policy{Subsets: []istio.Subset{
		{Name: "a", Labels: map[string]string{"version": "v1"}, Weight: 99},
		{Name: "b", Labels: map[string]string{"version": "v2"}, Weight: 1},
	}}}
	if _, err := p.checkedProposal(ctx, view, req); err == nil || !strings.Contains(err.Error(), "cannot represent") {
		t.Fatal(err)
	}
	req.Policy.Subsets[0].Weight = 90
	req.Policy.Subsets[1].Weight = 10
	plan, err := p.checkedProposal(ctx, view, req)
	if err != nil || plan.Gateway == nil || plan.Gateway.Routes != 3 || plan.Gateway.Cluster != b.Cluster {
		t.Fatal(err, plan)
	}
	p.Federation.Local.Gateway = "192.0.2.12:15443"
	changed, err := p.checkedProposal(ctx, view, req)
	if err != nil || plan.Digest == changed.Digest {
		t.Fatal("gateway replacement did not invalidate preview", err)
	}
}
