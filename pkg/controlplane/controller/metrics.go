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
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	auth "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const MetricsAudience = "dubbo.apache.org/metrics"

// Each process owns its own counters. Only the elected publisher has a
// directory snapshot. No service names, users, tokens or workload labels become
// time series. Scrapes never trigger registry reads or reconciliation.
type metrics struct {
	leader, requests, denied, failed, rounds, errors, success, elapsed atomic.Int64
	snapshot                                                           atomic.Pointer[totals]
}
type totals struct {
	services, unavailable, ready, expected, matched, rejected, verified, registries, zooKeeperUnavailable, pending, failed int
}

func (m *metrics) observe(views []ServiceView) {
	t := &totals{services: len(views)}
	for _, v := range views {
		if v.ZooKeeperUnavailable {
			t.zooKeeperUnavailable++
		}
		if v.NacosUnavailable {
			t.registries++
		}
		if v.Error != "" {
			t.unavailable++
			continue
		}
		ready := 0
		for _, instance := range v.Instances {
			if instance.Available {
				ready++
			}
		}
		if ready == 0 {
			t.unavailable++
		}
		t.ready += ready
		t.expected += v.Coverage.Expected
		t.matched += v.Coverage.Matched
		t.rejected += v.Coverage.Rejected
		t.verified += v.Coverage.Verified
		if r, s := v.Policy.Current, v.Policy.Status; r.Number > 0 {
			if s.Observed != r.Number || r.Digest != s.Digest || s.State == "" {
				t.pending++
			} else if s.State == "Failed" {
				t.failed++
			}
		}
	}
	m.snapshot.Store(t)
}

// Metrics uses a separate projected token audience. Neither workload tokens nor
// the more privileged Admin credential are needed by a monitor.
func (p *Platform) Metrics(account string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" || account == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		result, err := p.Kube.AuthenticationV1().TokenReviews().Create(ctx, &auth.TokenReview{Spec: auth.TokenReviewSpec{Token: token, Audiences: []string{MetricsAudience}}}, metav1.CreateOptions{})
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if !result.Status.Authenticated || result.Status.Error != "" || !slices.Contains(result.Status.Audiences, MetricsAudience) || result.Status.User.Username != account {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		write := func(name, kind string, value any) {
			fmt.Fprintf(w, "# TYPE dubbo_controller_%s %s\ndubbo_controller_%s %v\n", name, kind, name, value)
		}
		m := &p.metrics
		write("leader", "gauge", m.leader.Load())
		write("sync_requests_total", "counter", m.requests.Load())
		write("sync_denied_total", "counter", m.denied.Load())
		write("sync_unavailable_total", "counter", m.failed.Load())
		write("reconciliations_total", "counter", m.rounds.Load())
		write("reconciliation_errors_total", "counter", m.errors.Load())
		write("last_success_timestamp_seconds", "gauge", m.success.Load())
		write("last_reconciliation_seconds", "gauge", float64(m.elapsed.Load())/1e9)
		if t := m.snapshot.Load(); t != nil && m.leader.Load() == 1 {
			write("services", "gauge", t.services)
			write("unavailable_services", "gauge", t.unavailable)
			write("unavailable_nacos_snapshots", "gauge", t.registries)
			write("unavailable_zookeeper_snapshots", "gauge", t.zooKeeperUnavailable)
			write("available_instances", "gauge", t.ready)
			write("consumer_bindings", "gauge", t.expected)
			write("matched_bindings", "gauge", t.matched)
			write("rejected_bindings", "gauge", t.rejected)
			write("confirmed_bindings", "gauge", t.verified)
			write("pending_policies", "gauge", t.pending)
			write("failed_policies", "gauge", t.failed)
		}
	})
}
