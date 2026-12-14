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
	"testing"
	"time"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func TestReceiptRequiresMatchingLivePolicy(t *testing.T) {
	now := time.Now().UTC()
	b := istio.Binding{Name: "inventory", Namespace: "apps", ServicePort: 50051, Policy: istio.Policy{TimeoutMillis: 500, MaxRequests: 100,
		Subsets: []istio.Subset{{Name: "green", Weight: 90}, {Name: "blue", Weight: 10}}}}
	view := ServiceView{Binding: b, Policy: PolicyState{Current: Revision{Number: 1, Digest: "expected", Created: now.Add(-time.Second)},
		Status: Publication{State: "Written", Observed: 1, Digest: "expected"}}}
	r := workload.Report{Route: routeName(view.UID, 1, b.Policy), Connection: "READY", Ready: true, Available: 1, TimeoutMillis: 500, Target: "tri://inventory.apps.svc.cluster.local:50051"}
	for _, kind := range []string{"LDS", "RDS", "CDS", "EDS"} {
		r.Resources = append(r.Resources, workload.ResourceReport{Kind: kind, Status: "ACKED", Version: "1", AcceptedAt: now.UnixMilli()})
	}
	r.Destinations = []workload.DestinationReport{
		{Cluster: "outbound|50051|green|inventory.apps.svc.cluster.local", MaxRequests: 100, Weight: 9},
		{Cluster: "outbound|50051|blue|inventory.apps.svc.cluster.local", MaxRequests: 100, Weight: 1},
	}
	check := func(expected string) {
		t.Helper()
		if got := classify(view, r, now); got != expected {
			t.Fatalf("expected %s, got %s", expected, got)
		}
	}
	check("Matched")
	r.Route = "previous"
	check("Unknown")
	r.Route = routeName(view.UID, 1, b.Policy)
	r.Destinations[0].Weight = 8
	check("Different")
	r.Destinations[0].Weight = 9
	r.TimeoutMillis = 0
	check("Different")
	r.TimeoutMillis = 500
	r.Resources[1].Status = "NACKED_WITH_LAST_GOOD"
	check("Rejected")
	r.Resources[1].Status = "ACKED"
	r.Connection = "BACKOFF"
	check("Disconnected")
	r.Connection = "READY"
	view.Policy.Status.Observed = 0
	check("Unknown")
	view.Policy.Status.Observed = 1
	records := []Record{
		{UID: "pod1", Expires: now.Add(LeaseDuration), Declaration: workload.Declaration{SDKVersion: "3.3.8", Capabilities: "triple-v1", References: []workload.Contract{inventory}, Reports: []workload.Report{r}}},
		{UID: "pod2", Expires: now.Add(LeaseDuration), Declaration: workload.Declaration{References: []workload.Contract{inventory}, Reports: []workload.Report{r}}},
		{UID: "pod3", Expires: now.Add(LeaseDuration), Declaration: workload.Declaration{Reports: []workload.Report{r}}},
	}
	result := coverage(view, records, map[workload.Contract]bool{inventory: true})
	if result.Expected != 2 || result.Matched != 1 || result.Clients[1].State != "Unknown" {
		t.Fatal(result)
	}
}

func TestDestinationEvidenceFollowsProcessAndVersion(t *testing.T) {
	const id = "7b966c57-774b-4a16-bcb7-3912b3055e41"
	b := istio.Binding{Name: "inventory", Namespace: "apps", ServicePort: 50051, Policy: istio.Policy{Subsets: []istio.Subset{{Name: "green", Weight: 90, Labels: map[string]string{"version": "v1"}}, {Name: "blue", Weight: 10, Labels: map[string]string{"version": "v2"}}}}}
	report := workload.Report{Destinations: []workload.DestinationReport{
		{Cluster: "outbound|50051|green|inventory.apps.svc.cluster.local", Weight: 9, Successful: 1, Logical: workload.Calls{Successful: 1}, LastHit: id + ":2"},
		{Cluster: "outbound|50051|blue|inventory.apps.svc.cluster.local", Weight: 1},
	}}
	view := ServiceView{Binding: b, Policy: PolicyState{Current: Revision{Number: 1}}, Instances: []Instance{{incarnation: id, Version: "v1", Pod: "green", Available: true, Served: &workload.Calls{Successful: 1}}}}
	check := func(a, b string, ok bool) {
		t.Helper()
		hits := evidence(view, report)
		if len(hits) != 2 || hits[0].State != a || hits[1].State != b || verified(hits) != ok {
			t.Fatal(hits)
		}
	}
	check("Unconfirmed", "NoTraffic", false)
	view.Instances[0].Served.Successful = 2
	check("Confirmed", "NoTraffic", false)
	blue := &report.Destinations[1]
	blue.LastHit = id + ":2"
	blue.Logical.Successful, blue.Successful = 1, 1
	check("Confirmed", "WrongVersion", false)
	v2 := view.Instances[0]
	v2.incarnation = "4c100c08-ce80-4cc3-a6f0-865a5cd8ed32"
	v2.Pod, v2.Version = "blue", "v2"
	view.Instances = append(view.Instances, v2)
	blue.LastHit = v2.incarnation + ":1"
	check("Confirmed", "Confirmed", true)
	blue.Errors = 1
	check("Confirmed", "Errors", false)
	view.Policy.Current.Number = 0
	// Startup probes can see a transient failure before both applications are ready.
	check("Confirmed", "Confirmed", true)
	blue.Errors = 0
	view.Instances[1].incarnation = "restarted"
	check("Confirmed", "Unconfirmed", false)
	view.Instances[0].Available = false
	check("Unconfirmed", "Unconfirmed", false)
}
