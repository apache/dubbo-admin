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
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	configyaml "sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/config/store"
)

const storeSecretName = "admin-store"

func TestAdminStoreValidation(t *testing.T) {
	_, render := platformChart(t)
	for _, opts := range []map[string]any{
		{"profile": "production", "nacos": map[string]any{"mode": "disabled"}},
		{"replicas": 3},
		{"store": map[string]any{"type": "mysql"}},
		{"store": map[string]any{"type": "postgres", "secret": "bad..name"}},
		{"store": map[string]any{"type": "memory", "secret": "orphan"}},
		{"store": map[string]any{"type": "unknown", "secret": "db"}},
		{"store": map[string]any{"type": "postgres", "address": "inline"}},
	} {
		if _, err := render(opts, false); err == nil || !strings.Contains(err.Error(), "store") {
			t.Errorf("Helm accepted %v or failed for the wrong reason: %v", opts, err)
		}
		path := filepath.Join(t.TempDir(), "values.yaml")
		data, err := configyaml.Marshal(opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOptions("", path, nil); err == nil {
			t.Errorf("installer accepted %v", opts)
		}
	}
}

func TestStoreOnConsoleSiteOnly(t *testing.T) {
	f := flags{profile: "multicluster", file: "../../docs/examples/platform-multicluster.yaml"}
	sites, err := f.topology("install")
	if err != nil {
		t.Fatal(err)
	}
	remote := sites[1].options
	remote.Replicas = 2
	if err := remote.Validate(); err != nil {
		t.Fatal(err)
	}
	remote.Store.Type, remote.Store.Secret = "mysql", storeSecretName
	if remote.Validate() == nil {
		t.Fatal("database credentials accepted on a controller-only site")
	}
}

func TestAdminStoreUpgrade(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newManager(t)
	o, err := LoadOptions("production", "", []string{"istio.mode=existing,nacos.mode=disabled,store.type=mysql,store.secret=admin-store"})
	if err != nil {
		t.Fatal(err)
	}
	old := o
	old.Store.Type, old.Store.Secret = "", ""
	if err := m.save(ctx, installation{Current: old, Version: Release, Istio: IstioVersion}); err != nil {
		t.Fatal(err)
	}
	state, err := m.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next, err := plan("upgrade", o, state)
	if err != nil {
		t.Fatal(err)
	}
	if next.Previous == nil {
		t.Fatal("upgrade lost previous settings")
	}
	if _, err := Render(ctx, *next.Previous, Secrets{}); err == nil || !strings.Contains(err.Error(), "store.type") {
		t.Fatalf("expected rollback to reject multi-replica memory store: %v", err)
	}
	chart, render := platformChart(t)
	opts := map[string]any{"profile": "production", "nacos": map[string]any{"mode": "disabled"}, "store": map[string]any{"type": "mysql", "secret": storeSecretName}}
	for _, value := range []string{"absent", "missing-key", "", "ICA=", "dGVzdA=="} {
		if value != "absent" {
			id := resourceID{"v1", "Secret", o.Namespace, storeSecretName}
			obj := id.object()
			if value != "missing-key" {
				obj.Object["data"] = map[string]any{store.AddressEnvVar: value}
			}
			for _, c := range []manager{m, {client: chart}} {
				if value == "missing-key" {
					if _, err := c.api(id).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
				} else if _, err := c.api(id).Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
		}
		_, helmErr := render(opts, false)
		for _, err := range []error{helmErr, m.preflight(ctx, next, nil)} {
			if value == "dGVzdA==" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), store.AddressEnvVar) {
				t.Fatalf("expected missing store credentials: %v", err)
			}
		}
	}
}

func TestProductionAdminStore(t *testing.T) {
	for _, dialect := range []string{"mysql", "postgres"} {
		for _, renderer := range []string{"installer", "helm"} {
			t.Run(dialect+"/"+renderer, func(t *testing.T) {
				objects := productionResources(t, t.Context(), renderer, dialect)
				cfg := app.DefaultAdminConfig()
				if err := configyaml.UnmarshalStrict(adminConfigYAML(t, objects), &cfg); err != nil {
					t.Fatal(err)
				}
				if cfg.Store.Type != dialect || cfg.Store.Address != "" || cfg.Console == nil {
					t.Fatal("expected shared store with external DSN")
				}
				checkStoreReference(t, objects)
				t.Run("replicas", func(t *testing.T) {
					testAdminReplicas(t, objects, cfg)
				})
			})
		}
	}
}

func checkStoreReference(t *testing.T, objects []*unstructured.Unstructured) {
	t.Helper()
	found := false
	for _, obj := range objects {
		if obj.GetKind() == "Service" && obj.GetName() == "dubbo-admin" {
			if affinity, _, _ := unstructured.NestedString(obj.Object, "spec", "sessionAffinity"); affinity != "" && affinity != "None" {
				t.Fatal("Admin must work without session affinity")
			}
		}
		if obj.GetKind() != "Deployment" {
			continue
		}
		var deployment appsv1.Deployment
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &deployment); err != nil {
			t.Fatal(err)
		}
		if deployment.Name == "dubbo-admin" && (deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 2) {
			t.Fatal("expected two production Admin replicas")
		}
		for _, c := range deployment.Spec.Template.Spec.Containers {
			for _, v := range c.Env {
				if v.Name != store.AddressEnvVar {
					continue
				}
				if found || deployment.Name != "dubbo-admin" || c.Name != "admin" || v.ValueFrom == nil || v.Value != "" {
					t.Fatal("unexpected store credentials")
				}
				ref := v.ValueFrom.SecretKeyRef
				if ref == nil || ref.Name != storeSecretName || ref.Key != store.AddressEnvVar {
					t.Fatal("invalid store Secret reference")
				}
				found = true
			}
		}
	}
	if !found {
		t.Fatal("missing store Secret reference")
	}
}

// Set DUBBO_ADMIN_BINARY and DUBBO_DEPLOY_TEST_MYSQL or DUBBO_DEPLOY_TEST_POSTGRES
// to run two independent processes. Use a dedicated disposable database because
// the binary will migrate the entire resource store, including the auth tables.
func testAdminReplicas(t *testing.T, objects []*unstructured.Unstructured, cfg app.AdminConfig) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	dialect := cfg.Store.Type
	dsn := os.Getenv("DUBBO_DEPLOY_TEST_" + strings.ToUpper(dialect))
	if dsn == "" {
		t.Skip("set a disposable deployment database DSN")
	}
	t.Setenv(store.AddressEnvVar, dsn)
	binary := adminBinary(t)
	peer := httptest.NewTLSServer(http.NotFoundHandler())
	defer peer.Close()
	credentials := Secrets{Password: cfg.Console.Auth.Password, Session: cfg.Console.Auth.SessionSecret}
	a := startAdmin(t, ctx, binary, peer, objects, credentials)
	b := startAdmin(t, ctx, binary, peer, objects, credentials)
	client, err := login(ctx, a, credentials.Password)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse(a + "/api/v1/auth/userinfo")
	cookies := client.Jar.Cookies(origin)
	client.Jar = nil // Replay the same cookie even after logout clears it.
	for _, step := range []struct {
		origin, method, path string
		want                 int
	}{
		{b, "GET", "userinfo", 200},
		{b, "POST", "logout", 200},
		{a, "GET", "userinfo", 401},
		{b, "GET", "userinfo", 401},
	} {
		req, err := http.NewRequestWithContext(ctx, step.method, step.origin+"/api/v1/auth/"+step.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != step.want {
			t.Fatalf("%s %s returned %d, want %d", step.origin, step.path, resp.StatusCode, step.want)
		}
	}
}

func productionResources(t *testing.T, ctx context.Context, renderer, dialect string) []*unstructured.Unstructured {
	t.Helper()
	if renderer == "installer" {
		o, err := LoadOptions("production", "", []string{"istio.mode=existing,nacos.mode=disabled,store.type=" + dialect + ",store.secret=" + storeSecretName})
		if err != nil {
			t.Fatal(err)
		}
		s, err := generateSecrets(o)
		if err != nil {
			t.Fatal(err)
		}
		objects, err := Render(ctx, o, s)
		if err != nil {
			t.Fatal(err)
		}
		return objects
	}
	db, render := platformChart(t)
	id := resourceID{"v1", "Secret", "dubbo-system", storeSecretName}
	obj := id.object()
	obj.Object["data"] = map[string]any{store.AddressEnvVar: "dGVzdA=="}
	if _, err := db.Resource(id.resource()).Namespace(id.Namespace).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	raw, err := render(map[string]any{"profile": "production", "nacos": map[string]any{"mode": "disabled"}, "store": map[string]any{"type": dialect, "secret": storeSecretName}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "dGVzdA==") {
		t.Fatal("rendered DSN")
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096)
	var objects []*unstructured.Unstructured
	for {
		obj := new(unstructured.Unstructured)
		if err := decoder.Decode(obj); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, obj)
	}
	return objects
}
