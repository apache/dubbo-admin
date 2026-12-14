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
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

// This is a versioned contract for the unary Triple SDK. The SDK artifact
// version is also required for a traceable publication, including snapshots.
func supportsManagedPolicy(version, capabilities string) bool {
	return strings.TrimSpace(version) != "" && capabilities == "triple-v1"
}

// Resource ACKs are transport evidence only. A match additionally requires the
// exact effective routing policy on a live, authenticated consumer.
type ClientStatus struct {
	Hits         []Hit            `json:"hits,omitempty"`
	SDKVersion   string           `json:"sdkVersion,omitempty"`
	Capabilities string           `json:"capabilities,omitempty"`
	Pod          string           `json:"pod"`
	UID          string           `json:"uid"`
	Application  string           `json:"application"`
	Observed     time.Time        `json:"observed"`
	State        string           `json:"state"`
	Report       *workload.Report `json:"report,omitempty"`
}
type Coverage struct {
	Verified int            `json:"verified"`
	Observed int            `json:"observed"`
	Expected int            `json:"expected"`
	Matched  int            `json:"matched"`
	Rejected int            `json:"rejected"`
	Clients  []ClientStatus `json:"clients"`
}

func coverage(view ServiceView, records []Record, contracts map[workload.Contract]bool) Coverage {
	result := Coverage{Clients: []ClientStatus{}}
	target := fmt.Sprintf("tri://%s.%s.svc.cluster.local:%d", view.Binding.Name, view.Binding.Namespace, view.Binding.ServicePort)
	for _, record := range records {
		references := false
		for _, ref := range record.Declaration.References {
			if contracts[ref] {
				references = true
				break
			}
		}
		if !references {
			continue
		}
		client := ClientStatus{SDKVersion: record.Declaration.SDKVersion, Capabilities: record.Declaration.Capabilities, Pod: record.Pod, UID: record.UID, Application: record.Declaration.Application, Observed: record.Expires.Add(-LeaseDuration), State: "Unknown"}
		for i := range record.Declaration.Reports {
			report := &record.Declaration.Reports[i]
			if report.Target != target {
				continue
			}
			client.Report = report
			if supportsManagedPolicy(client.SDKVersion, client.Capabilities) {
				client.State = classify(view, *report, client.Observed)
			}
			break
		}
		result.Expected++
		// A fresh installation has no published policy yet. Keep its RPC
		// evidence separate from the coverage of an explicit revision.
		if client.State == "Ready" || client.State == "Matched" {
			client.Hits = evidence(view, *client.Report)
		}
		if client.State == "Matched" {
			result.Matched++
			if verified(client.Hits) {
				result.Verified++
			}
			for _, dest := range client.Report.Destinations {
				if dest.Logical.Successful > 0 || dest.Logical.Errors > 0 {
					result.Observed++
					break
				}
			}
		}
		if client.State == "Rejected" {
			result.Rejected++
		}
		result.Clients = append(result.Clients, client)
	}
	sort.Slice(result.Clients, func(i, j int) bool { return result.Clients[i].UID < result.Clients[j].UID })
	return result
}

func accepted(r workload.Report) (string, int64) {
	if r.Connection != "READY" {
		return "Disconnected", 0
	}
	kinds := map[string]bool{}
	latest := int64(0)
	pending := false
	for _, res := range r.Resources {
		if strings.HasPrefix(res.Status, "NACKED_") {
			return "Rejected", 0
		}
		if res.Status != "ACKED" || res.Version == "" || res.AcceptedAt <= 0 {
			pending = true
		}
		kinds[res.Kind] = true
		if (res.Kind == "RDS" || res.Kind == "LDS" || res.Kind == "CDS") && res.AcceptedAt > latest {
			latest = res.AcceptedAt
		}
	}
	if pending || !r.Ready || !kinds["LDS"] || !kinds["CDS"] || !kinds["EDS"] || r.Available < 1 {
		return "Pending", 0
	}
	return "Ready", latest
}
func classify(view ServiceView, r workload.Report, observed time.Time) string {
	state, latest := accepted(r)
	if state != "Ready" {
		return state
	}
	current := view.Policy.Current
	if current.Number == 0 {
		return "Ready"
	}
	status := view.Policy.Status
	if r.Route != routeName(view.UID, current.Number, view.Binding.Policy) || status.State != "Written" || status.Observed != current.Number || status.Digest != current.Digest ||
		observed.Before(current.Created) || latest < current.Created.UnixMilli() || latest > observed.Add(10*time.Second).UnixMilli() {
		return "Unknown"
	}
	if !matchesPolicy(view.Binding, r) {
		return "Different"
	}
	return "Matched"
}

// Compare effective weights as ratios. A single route has weight 1 in the
// SDK and may represent 100% of an Istio subset.
func matchesPolicy(b istio.Binding, r workload.Report) bool {
	policy := b.Policy
	expected := map[string]int64{}
	for _, s := range policy.Subsets {
		if s.Weight > 0 {
			expected[s.Name] = int64(s.Weight)
		}
	}
	if len(policy.Subsets) == 0 {
		expected[""] = 100
	}
	return matchesDestinations(r, b.Name+"."+b.Namespace+".svc.cluster.local", b.ServicePort, policy.TimeoutMillis, policy.MaxRequests, expected)
}
func matchesDestinations(r workload.Report, host string, port uint32, timeout int64, maxRequests int32, expected map[string]int64) bool {
	if timeout != r.TimeoutMillis {
		return false
	}
	limit := int64(maxRequests)
	if limit == 0 {
		limit = 1024
	}
	actual := map[string]int64{}
	var total int64
	prefix := fmt.Sprintf("outbound|%d|", port)
	suffix := "|" + host
	for _, dest := range r.Destinations {
		if dest.Weight == 0 {
			continue
		}
		if dest.MaxRequests != limit || !strings.HasPrefix(dest.Cluster, prefix) || !strings.HasSuffix(dest.Cluster, suffix) {
			return false
		}
		subset := strings.TrimSuffix(strings.TrimPrefix(dest.Cluster, prefix), suffix)
		if _, ok := expected[subset]; !ok || actual[subset] != 0 {
			return false
		}
		actual[subset] = dest.Weight
		total += dest.Weight
	}
	if total == 0 || len(actual) != len(expected) {
		return false
	}
	for name, weight := range expected {
		if weight*total != 100*actual[name] {
			return false
		}
	}
	return true
}

// Hit describes the latest successful unary attempt for one weighted destination.
// It does not claim statistical convergence or validate the payload of a call.
type Hit struct {
	Cluster string `json:"cluster"`
	State   string `json:"state"`
	Pod     string `json:"pod,omitempty"`
	Version string `json:"version,omitempty"`
}

func matchesHit(instance Instance, receipt string) bool {
	key, sequence, ok := strings.Cut(receipt, ":")
	if !ok || key == "" || !instance.Available || key != instance.incarnation || instance.Served == nil {
		return false
	}
	n, err := strconv.ParseInt(sequence, 10, 64)
	return err == nil && n > 0 && n <= instance.Served.Successful
}

func evidence(view ServiceView, report workload.Report) []Hit {
	results := []Hit{}
	for _, dest := range report.Destinations {
		if dest.Weight == 0 {
			continue
		}
		hit := Hit{Cluster: dest.Cluster, State: "NoTraffic"}
		switch {
		case (dest.Logical.Errors > 0 || dest.Errors > 0) && (view.Policy.Current.Number != 0 || dest.Logical.Successful == 0 || dest.Successful == 0):
			hit.State = "Errors"
		case dest.Logical.Successful > 0 && dest.Successful > 0:
			hit.State = "Unconfirmed"
			var found *Instance
			for i := range view.Instances {
				candidate := &view.Instances[i]
				if matchesHit(*candidate, dest.LastHit) {
					if found != nil {
						found = nil
						break
					}
					found = candidate
				}
			}
			if found != nil {
				hit.Pod, hit.Version = found.Pod, found.Version
				hit.State = "WrongVersion"
				if len(view.Binding.Policy.Subsets) == 0 {
					hit.State = "Confirmed"
				}
				for _, subset := range view.Binding.Policy.Subsets {
					want := fmt.Sprintf("outbound|%d|%s|%s.%s.svc.cluster.local", view.Binding.ServicePort, subset.Name, view.Binding.Name, view.Binding.Namespace)
					if dest.Cluster == want && found.Version != "" && subset.Labels["version"] == found.Version {
						hit.State = "Confirmed"
					}
				}
			}
		}
		results = append(results, hit)
	}
	return results
}

func verified(hits []Hit) bool {
	for _, hit := range hits {
		if hit.State != "Confirmed" {
			return false
		}
	}
	return len(hits) > 0
}
