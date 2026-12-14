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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
	auth "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktest "k8s.io/client-go/testing"
)

func TestControllerMetrics(t *testing.T) {
	p := newPlatform()
	const monitor = "system:serviceaccount:system:dubbo-monitor"
	p.Kube.(*fake.Clientset).PrependReactor("create", "tokenreviews", func(action ktest.Action) (bool, runtime.Object, error) {
		obj := action.(ktest.CreateAction).GetObject().(*auth.TokenReview)
		if len(obj.Spec.Audiences) != 1 || obj.Spec.Audiences[0] != MetricsAudience {
			t.Fatal(obj.Spec.Audiences)
		}
		obj.Status = auth.TokenReviewStatus{Authenticated: true, Audiences: []string{MetricsAudience}, User: auth.UserInfo{Username: monitor}}
		switch obj.Spec.Token {
		case "workload":
			obj.Status.Audiences = []string{workload.Audience}
		case "console":
			obj.Status.User.Username = "system:serviceaccount:system:dubbo-admin"
		}
		return true, obj, nil
	})
	scrape := func(token string, want int) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		result := httptest.NewRecorder()
		p.Metrics(monitor).ServeHTTP(result, request)
		if result.Code != want {
			t.Fatalf("HTTP %d, expected %d", result.Code, want)
		}
		return result.Body.String()
	}
	scrape("", 401)
	scrape("console", 403)
	scrape("workload", 403)
	registeredService(t, p, "private-app")
	if err := p.ReconcileAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(scrape("test-monitor", 200), "dubbo_controller_services") {
		t.Fatal("follower reported directory")
	}
	p.metrics.leader.Store(1)
	body := scrape("test-monitor", 200)
	if !strings.Contains(body, "dubbo_controller_reconciliations_total 1\n") || !strings.Contains(body, "dubbo_controller_services 1\n") || strings.Contains(body, "private-app") || strings.Contains(body, "test-monitor") {
		t.Fatal(body)
	}
}
