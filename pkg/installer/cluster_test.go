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

package installer

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
)

func TestClusterDiscovery(t *testing.T) {
	_, o, _ := newManager(t)
	for _, removed := range []string{"", "/apis/discovery.k8s.io/v1"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				t.Error("unexpected mutation")
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/version":
				fmt.Fprint(w, `{"gitVersion":"v1.34.0-test"}`)
			case removed:
				w.WriteHeader(404)
			default:
				fmt.Fprint(w, `{"kind":"APIResourceList"}`)
			}
		}))
		var out bytes.Buffer
		err := checkServer(context.Background(), &rest.Config{Host: server.URL, QPS: 200, Burst: 30}, &out, o)
		server.Close()
		if !strings.Contains(out.String(), "v1.34.0-test") || (err == nil) != (removed == "") {
			t.Fatal(err, out.String())
		}
	}
}

func TestOptInIngress(t *testing.T) {
	m, o, _ := newManager(t)
	ctx := context.Background()
	before := o
	o.Console.Host = "admin.example.org"
	if err := o.Validate(); err == nil {
		t.Fatal("accepted unprotected host")
	}
	o.Console.TLSSecret = "console-tls"
	o.Console.IngressClass = "private"
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := m.checkIngress(ctx, o); err == nil {
		t.Fatal("expected missing ingress class")
	}
	id := resourceID{"networking.k8s.io/v1", "IngressClass", "", "private"}
	if _, err := m.api(id).Create(ctx, id.object(), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := m.checkIngress(ctx, o); err == nil {
		t.Fatal("expected missing TLS material")
	}
	issuer, err := keyPair{}.issue("test", true)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := issuer.issue(o.Console.Host, false)
	if err != nil {
		t.Fatal(err)
	}
	key, err := leaf.private()
	if err != nil {
		t.Fatal(err)
	}
	secretID := resourceID{"v1", "Secret", o.Namespace, o.Console.TLSSecret}
	obj := secretID.object()
	obj.Object["type"] = "kubernetes.io/tls"
	obj.Object["data"] = map[string]any{"tls.crt": leaf.certificate(), "tls.key": key}
	if _, err = m.api(secretID).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = m.checkIngress(ctx, o); err != nil {
		t.Fatal(err)
	}
	resources, err := Render(ctx, o, Secrets{})
	if err != nil {
		t.Fatal(err)
	}
	var ingress *unstructured.Unstructured
	for _, r := range resources {
		if r.GetKind() == "Ingress" {
			ingress = r
		}
	}
	if ingress == nil || priority(ingress) != 8 {
		t.Fatal("ingress must wait for Admin")
	}
	if err = m.apply(ctx, ingress); err != nil {
		t.Fatal(err)
	}
	o.Console.Host = "wrong.example.org"
	if err = m.checkIngress(ctx, o); err == nil {
		t.Fatal("accepted mismatched certificate")
	}
	if err = m.removeObsoleteResources(ctx, installation{Current: before, Previous: &o}); err != nil {
		t.Fatal(err)
	}
	if live, err := m.get(ctx, identify(ingress)); err != nil || live != nil {
		t.Fatal("retained external access")
	}
	if live, err := m.get(ctx, secretID); err != nil || live == nil {
		t.Fatal("lost external secret")
	}
}

func TestProbeQuotaPreflight(t *testing.T) {
	m, o, _ := newManager(t)
	ctx := context.Background()
	id := resourceID{"v1", "ResourceQuota", o.Apps, "limit"}
	obj := id.object()
	obj.Object["status"] = map[string]any{"hard": map[string]any{"pods": "4", "requests.cpu": "450m"}, "used": map[string]any{"pods": "2", "requests.cpu": "300m"}}
	if _, err := m.api(id).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := m.install(ctx, "install", o, nil); err == nil || !strings.Contains(err.Error(), "requests.cpu") {
		t.Fatal(err)
	}
	if live, err := m.get(ctx, resourceID{"v1", "Namespace", "", o.Namespace}); err != nil || live != nil {
		t.Fatal("wrote resources before quota check")
	}
}
