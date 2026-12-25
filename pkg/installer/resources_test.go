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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

func TestRenderProfiles(t *testing.T) {
	for _, profile := range []string{"minimal", "kubernetes", "default", "dev", "demo", "production"} {
		t.Run(profile, func(t *testing.T) {
			settings := []string{"istio.mode=existing"}
			if profile == "production" {
				t.Setenv("DUBBO_ADMIN_STORE_ADDRESS", "test-dsn")
				settings = append(settings, "store.type=postgres,store.secret=admin-store", "nacos.address=nacos.example.org:8848,nacos.secret=existing-nacos")
			}
			o, err := LoadOptions(profile, "", settings)
			if err != nil {
				t.Fatal(err)
			}
			s, err := generateSecrets(o)
			if err != nil {
				t.Fatal(err)
			}
			all, err := Render(context.Background(), o, s)
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]bool{}
			for _, obj := range all {
				if obj.GetNamespace() == o.Istio.Namespace || obj.GetLabels()[Owner] != o.Namespace {
					t.Fatal(obj.GetName())
				}
				if obj.GetKind() == "Deployment" {
					found[obj.GetName()] = true
				}
				if obj.GetName() == "dubbo-admin-config" {
					raw, _, _ := unstructured.NestedString(obj.Object, "data", "dubbo-admin.yaml")
					content, err := base64.StdEncoding.DecodeString(raw)
					if err != nil {
						t.Fatal(err)
					}
					cfg := app.DefaultAdminConfig()
					if err := yaml.UnmarshalStrict(content, &cfg); err != nil {
						t.Fatal(err)
					}
					if err := validateRenderedConfig(cfg); err != nil {
						t.Fatal(err)
					}
					if cfg.Store.Type != o.Store.Type || cfg.Console.Auth.Password != s.Password || len(cfg.Platform) != 1 || cfg.Platform[0].Endpoint != o.endpoint() {
						t.Fatal("console configuration mismatch")
					}
					if profile == "demo" {
						if len(cfg.Discovery) != 2 || cfg.Platform[0].Zookeeper != "local-zookeeper" || cfg.Platform[0].Traditional != "local-traditional" ||
							!strings.Contains(string(content), "http://dubbo-prometheus.dubbo-system.svc:9090") || !strings.Contains(string(content), "http://127.0.0.1:3000/d/") {
							t.Fatal("demo did not enable both registries and the dashboards")
						}
					} else if (profile == "default" || profile == "dev") != (len(cfg.Discovery) == 1) {
						t.Fatal("unexpected Nacos governor")
					}
					if profile == "default" && (cfg.Discovery[0].Properties.PlatformNacos.Group == o.Nacos.Group || cfg.Discovery[0].ID != cfg.Platform[0].Traditional) {
						t.Fatal("registration authorities not isolated")
					}
					found["config"] = true
				}
				if profile == "kubernetes" && obj.GetKind() != "CustomResourceDefinition" && strings.Contains(fmt.Sprint(obj.Object), "nacos") {
					t.Fatal(obj.GetName())
				}
			}
			for _, name := range []string{"dubbo-zookeeper", "dubbo-prometheus", "dubbo-grafana", "dubbo-jaeger"} {
				if found[name] != (profile == "demo") {
					t.Fatal(profile, name, found)
				}
			}
			if !found["config"] || !found["dubbo-admin"] || !found["dubbo-controller"] || found["dubbo-nacos"] != o.Nacos.Traditional {
				t.Fatal(found)
			}
		})
	}
}

func TestPinnedCharts(t *testing.T) {
	path := os.Getenv("DUBBO_ISTIO_ARCHIVE")
	if path == "" {
		t.Skip("set DUBBO_ISTIO_ARCHIVE to test offline Istio distribution")
	}
	o, err := LoadOptions("kubernetes", "", []string{"istio.archive=" + path, "replicas=2,store.type=mysql,store.secret=admin-store"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := generateSecrets(o)
	if err != nil {
		t.Fatal(err)
	}
	objects, err := Render(context.Background(), o, s)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	budget := requestBudget{}
	for _, obj := range objects {
		if err := budget.add(obj, nil); err != nil {
			t.Fatalf("%s: %v", identify(obj), err)
		}
		kinds[obj.GetKind()]++
		if obj.GetKind() == "Deployment" {
			spread, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "topologySpreadConstraints")
			n, _, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas")
			if len(spread) == 0 || n != 2 {
				t.Fatalf("availability on %s: replicas %d spread %v", obj.GetName(), n, spread)
			}
		}
		if obj.GetKind() == "Deployment" && obj.GetName() == "istiod" {
			if !strings.Contains(fmt.Sprint(obj.Object), "docker.io/istio/pilot:"+IstioVersion) {
				t.Fatal("missing stock pilot image")
			}
			kinds["pilot"]++
		}
	}
	t.Log(kinds)
	if kinds["PodDisruptionBudget"] != 3 || kinds["pilot"] != 1 || kinds["CustomResourceDefinition"] < 10 || kinds["MutatingWebhookConfiguration"] < 2 {
		t.Fatal("missing stock chart resources")
	}
}

func TestBadOptions(t *testing.T) {
	for _, setting := range []string{"istio.mdoe=managed", "apps=dubbo-system", "profile=kubernetes,source=nacos", "profile=production", "nacos.address=foo", "nacos.group=DEFAULT_GROUP", "images.admin=a:latest", "replicas=0"} {
		if _, err := LoadOptions("", "", []string{setting}); err == nil {
			t.Errorf("accepted %s", setting)
		}
	}
}

// A fake dynamic client does not prune unknown fields. Exercise the field
// contract separately so an admission round trip cannot erase policy reviews.
func TestPersistedIntentSchema(t *testing.T) {
	o, err := LoadOptions("kubernetes", "", []string{"istio.mode=existing"})
	if err != nil {
		t.Fatal(err)
	}
	resources, err := Render(context.Background(), o, Secrets{})
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]any{"DubboWorkload": controller.Record{}, "DubboPolicy": controller.PolicyState{}, "DubboBinding": controller.Mapping{}}
	for _, obj := range resources {
		if obj.GetKind() != "CustomResourceDefinition" {
			continue
		}
		kind, _, _ := unstructured.NestedString(obj.Object, "spec", "names", "kind")
		sample, ok := expected[kind]
		if !ok {
			continue
		}
		versions, _, _ := unstructured.NestedSlice(obj.Object, "spec", "versions")
		props, ok, err := unstructured.NestedMap(versions[0].(map[string]any), "schema", "openAPIV3Schema", "properties", "spec", "properties")
		if err != nil || !ok {
			t.Fatal(kind, err)
		}
		typ := reflect.TypeOf(sample)
		for i := 0; i < typ.NumField(); i++ {
			name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
			if name == "-" || name == "status" {
				continue
			}
			if _, ok := props[name]; !ok {
				t.Errorf("%s.spec.%s will be pruned", kind, name)
			}
			delete(props, name)
		}
		if len(props) > 0 {
			t.Errorf("%s extra schema properties: %v", kind, props)
		}
		required, _, _ := unstructured.NestedStringSlice(versions[0].(map[string]any), "schema", "openAPIV3Schema", "properties", "spec", "required")
		data, _ := json.Marshal(sample)
		fields := map[string]any{}
		if err = json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range required {
			if _, ok := fields[key]; !ok {
				t.Errorf("missing %s.%s", kind, key)
			}
		}
		delete(expected, kind)
	}
	if len(expected) > 0 {
		t.Fatalf("missing types %v", expected)
	}
}
