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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExample(t *testing.T) {
	data, err := os.ReadFile("../../docs/examples/istio-gateway-export.json")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	e, err := readExport(strings.NewReader(doc))
	if err != nil || e.Nacos == nil || e.KubernetesService == "" || e.Provider != e.Consumer {
		t.Fatalf("bad example: %v", err)
	}
	for _, bad := range []string{
		doc + " {}",
		strings.Replace(doc, "gatewayIP", "gatewayTypo", 1),
		strings.Replace(doc, "orders-east-to-west", "", 1),
		strings.Replace(doc, "192.0.2.10", "127.0.0.1", 1),
		strings.Replace(doc, "17070", "0", 1),
	} {
		if _, err := readExport(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid export")
		}
	}
	if _, err := kubeConfig(""); err == nil {
		t.Fatal("unexpected implicit cluster selection")
	}
}

func TestPreviewReadsOnlyProviderDiscovery(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" {
			t.Errorf("unexpected write %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/apps/pods":
			if r.URL.Query().Get("labelSelector") != "app=orders" {
				t.Error("missing pod selector")
			}
			fmt.Fprint(w, `{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"pod1","namespace":"apps","uid":"u1"},"spec":{"serviceAccountName":"orders"},"status":{"phase":"Running","podIP":"10.1.2.3","conditions":[{"type":"Ready","status":"True"}]}}]}`)
		case "/apis/discovery.k8s.io/v1/namespaces/apps/endpointslices":
			if r.URL.Query().Get("labelSelector") != "kubernetes.io/service-name=orders" {
				t.Error("missing Service filter")
			}
			fmt.Fprint(w, `{"kind":"EndpointSliceList","apiVersion":"discovery.k8s.io/v1","items":[{"ports":[{"port":17070}],"endpoints":[{"conditions":{"ready":true},"addresses":["10.1.2.3"],"targetRef":{"kind":"Pod","namespace":"apps","name":"pod1","uid":"u1"}}]}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	config, kube := filepath.Join(dir, "export.json"), filepath.Join(dir, "kubeconfig")
	cfg := fmt.Sprintf(`{"apiVersion":"v1","kind":"Config","current-context":"test","clusters":[{"name":"mock","cluster":{"server":%q}}],"contexts":[{"name":"test","context":{"cluster":"mock","user":"test"}}],"users":[{"name":"test","user":{}}]}`, server.URL)
	if err := os.WriteFile(kube, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/examples/istio-gateway-export.json")
	if err != nil {
		t.Fatal(err)
	}
	e, err := readExport(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	e.Nacos = nil
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, data, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-config", config, "-provider-kubeconfig", kube}
	var result bytes.Buffer
	if err := run(context.Background(), args, &result); err != nil {
		t.Fatal(err)
	}
	var plan map[string][]json.RawMessage
	if err := json.Unmarshal(result.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan["provider"]) != 4 || len(plan["consumer"]) != 3 || bytes.Contains(plan["consumer"][0], []byte("10.1.2.3")) {
		t.Fatalf("unexpected gateway plan: %s", result.Bytes())
	}
	if err := run(context.Background(), append(args, "-apply"), &result); err == nil || requests.Load() != 2 {
		t.Fatal("unexpected access without explicit consumer client")
	}
}
