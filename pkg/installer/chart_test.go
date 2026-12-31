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
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
	configyaml "sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/config/app"
)

type helmLookup struct{ dynamic.Interface }

func (c helmLookup) GetClientFor(apiVersion, kind string) (dynamic.NamespaceableResourceInterface, bool, error) {
	return c.Resource(resourceID{API: apiVersion, Kind: kind}.resource()), !clusterScoped(kind), nil
}

func platformChart(t *testing.T) (helmLookup, func(map[string]any, bool) (string, error)) {
	const system = "dubbo-system"
	const apps = "dubbo-apps"
	ctx := context.Background()
	db := helmLookup{fake.NewSimpleDynamicClient(runtime.NewScheme())}
	for ns, labels := range map[string]map[string]string{
		system: {"istio-injection": "disabled"},
		apps:   {"dubbo.apache.org/enroll": system, "istio-injection": "enabled"},
	} {
		id := resourceID{"v1", "Namespace", "", ns}
		obj := id.object()
		obj.SetLabels(labels)
		if _, err := db.Resource(id.resource()).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	render := func(opts map[string]any, upgrade bool) (string, error) {
		c, err := loader.Load("../../charts/dubbo-admin")
		if err != nil {
			t.Fatal(err)
		}
		if c.Metadata.AppVersion != Release || c.Metadata.Version != Release || len(c.CRDObjects()) != 1 {
			t.Fatal("update chart metadata and CRDs with the CLI")
		}
		caps := chartutil.DefaultCapabilities.Copy()
		caps.APIVersions = append(caps.APIVersions, "security.istio.io/v1/PeerAuthentication", "networking.istio.io/v1/VirtualService", "networking.istio.io/v1/ServiceEntry", "networking.istio.io/v1/DestinationRule")
		release := chartutil.ReleaseOptions{Name: "dubbo-admin", Namespace: system, IsInstall: !upgrade, IsUpgrade: upgrade}
		vals, err := chartutil.ToRenderValues(c, opts, release, caps)
		if err != nil {
			return "", err
		}
		files, err := engine.RenderWithClientProvider(c, vals, db)
		return files["dubbo-admin/templates/platform.yaml"], err
	}
	return db, render
}

// The mounted paths are absolute inside the Linux container. Supply the
// drive when running the host-side config validator on Windows.
func validateRenderedConfig(cfg app.AdminConfig) error {
	for i := range cfg.Platform {
		target := &cfg.Platform[i]
		for _, path := range []*string{&target.CAFile, &target.TokenFile} {
			if strings.HasPrefix(*path, "/") && !filepath.IsAbs(*path) {
				*path = filepath.VolumeName(os.TempDir()) + *path
			}
		}
	}
	return cfg.Validate()
}

func TestPlatformChart(t *testing.T) {
	const system = "dubbo-system"
	const apps = "dubbo-apps"
	ctx := context.Background()
	db, render := platformChart(t)
	store := map[string]any{"type": "postgres", "secret": "admin-store"}
	refDB := resourceID{"v1", "Secret", system, "admin-store"}
	storeSecret := refDB.object()
	storeSecret.Object["data"] = map[string]any{"DUBBO_ADMIN_STORE_ADDRESS": "dGVzdA=="}
	if _, err := db.Resource(refDB.resource()).Namespace(system).Create(ctx, storeSecret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []map[string]any{
		{"apps": system}, {"typo": true},
		{"metadataCenter": map[string]any{"mode": "zookeeper"}},
		{"metadataCenter": map[string]any{"mode": "disabled", "secret": "orphan"}},
		{"metadataCenter": map[string]any{"mode": "unknown"}},
		{"profile": "production", "store": store, "nacos": map[string]any{"mode": "disabled"}, "zookeeper": map[string]any{"mode": "managed"}},
		{"profile": "production", "replicas": 1, "nacos": map[string]any{"mode": "disabled"}},
		{"grafana": map[string]any{"mode": "managed"}},
		{"jaeger": map[string]any{"mode": "existing", "url": "http://user:pass@host"}},
		{"zookeeper": map[string]any{"mode": "existing", "address": "localhost:99999"}},
		{"nacos": map[string]any{"mode": "existing"}},
		{"nacos": map[string]any{"mode": "disabled"}, "source": "nacos"},
		{"nacos": map[string]any{"traditionalGroup": "DUBBO_XDS"}},
	} {
		if _, err := render(opts, false); err == nil {
			t.Fatalf("accepted invalid options %v", opts)
		}
	}
	initial, err := render(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(initial, "- -metadata-center") {
		t.Fatal("missing automatic metadata configuration")
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(initial), 4096)
	storedSecrets := map[string]map[string]string{}
	for {
		obj := new(unstructured.Unstructured)
		if err := decoder.Decode(obj); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if obj.GetKind() == "Namespace" || obj.GetName() == "istiod" || obj.GetLabels()[Owner] != "" {
			t.Fatal("unexpected ownership", obj.GetName())
		}
		if obj.GetKind() != "Secret" {
			continue
		}
		data, _, _ := unstructured.NestedStringMap(obj.Object, "data")
		if data == nil {
			data = map[string]string{}
		}
		plain, _, _ := unstructured.NestedStringMap(obj.Object, "stringData")
		for k, v := range plain {
			data[k] = base64.StdEncoding.EncodeToString([]byte(v))
		}
		if obj.GetName() == "dubbo-admin-config" {
			cfg := app.DefaultAdminConfig()
			if err := configyaml.UnmarshalStrict([]byte(plain["dubbo-admin.yaml"]), &cfg); err != nil {
				t.Fatal(err)
			}
			if err := validateRenderedConfig(cfg); err != nil {
				t.Fatal(err)
			}
			if cfg.Store.Type != "memory" || cfg.Console.Auth.Password != plain["password"] || len(cfg.Discovery) != 1 || len(cfg.Platform) != 1 {
				t.Fatal("invalid chart console")
			}
		}
		storedSecrets[obj.GetName()] = data
		delete(obj.Object, "stringData")
		if err := unstructured.SetNestedStringMap(obj.Object, data, "data"); err != nil {
			t.Fatal(err)
		}
		obj.SetAnnotations(map[string]string{"meta.helm.sh/release-name": "dubbo-admin", "meta.helm.sh/release-namespace": system})
		if _, err := db.Resource(identify(obj).resource()).Namespace(system).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(storedSecrets) != 4 {
		t.Fatal("missing credentials")
	}
	decode := func(s string) []byte {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cert := storedSecrets["dubbo-controller-tls"]
	pair, err := tls.X509KeyPair(decode(cert["tls.crt"]), decode(cert["tls.key"]))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(decode(storedSecrets["dubbo-workload-issuer"]["ca.crt"]))
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "dubbo-controller.dubbo-system.svc", Roots: roots}); err != nil {
		t.Fatal(err)
	}
	upgraded, err := render(nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if initial != upgraded {
		t.Fatal("upgrade changed existing credentials or configuration")
	}
	demo, err := render(map[string]any{"profile": "demo", "source": "zookeeper"}, true)
	if err != nil || strings.Count(demo, "kind: Deployment") != 7 ||
		!strings.Contains(demo, "zookeeper://dubbo-zookeeper.dubbo-system.svc:2181") ||
		!strings.Contains(demo, "- -zookeeper") || !strings.Contains(demo, "dubbo-dashboards") {
		t.Fatal("demo components", err)
	}
	production, err := render(map[string]any{"profile": "production", "store": store, "nacos": map[string]any{"mode": "disabled"}}, true)
	if err != nil || strings.Count(production, "replicas: 2") != 2 || !strings.Contains(production, "250m") || strings.Contains(production, "dubbo-zookeeper") {
		t.Fatal("unexpected production settings", err)
	}
	noNacos, err := render(map[string]any{"nacos": map[string]any{"mode": "disabled"}}, true)
	if err != nil || strings.Contains(noNacos, "dubbo-nacos") || strings.Contains(noNacos, "type: nacos2") {
		t.Fatal("failed to disable Nacos", err)
	}
	rotated, err := render(map[string]any{"controllerTLSRevision": 2}, true)
	if err != nil || strings.Contains(rotated, cert["tls.crt"]) || !strings.Contains(rotated, cert["ca.crt"]) {
		t.Fatal("renewal failed to preserve issuer or change leaf", err)
	}
	for _, ns := range []string{system, apps} {
		ref := resourceID{"v1", "Secret", ns, "credentials"}
		secret := ref.object()
		secret.Object["data"] = map[string]any{"NACOS_USERNAME": "dXNlcg==", "NACOS_PASSWORD": "dGVzdA=="}
		if _, err := db.Resource(ref.resource()).Namespace(ns).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	external, err := render(map[string]any{"source": "nacos", "nacos": map[string]any{"mode": "existing", "secret": "credentials", "address": "registry.example.org:8848", "traditional": true}}, true)
	if err != nil || !strings.Contains(external, "NACOS_PASSWORD") || !strings.Contains(external, "type: nacos2") || strings.Contains(external, "dubbo-nacos") {
		t.Fatal("external credential references missing", err)
	}
	if strings.Contains(external, "- -metadata-center") {
		t.Fatal("implicit app credentials")
	}
	metadataValues := map[string]any{"metadataCenter": map[string]any{"secret": "reports"}, "nacos": map[string]any{"mode": "existing", "secret": "credentials", "address": "registry.example.org:8848"}}
	if _, err := render(metadataValues, true); err == nil {
		t.Fatal("missing app metadata Secret")
	}
	reportRef := resourceID{"v1", "Secret", apps, "reports"}
	creds := reportRef.object()
	creds.Object["data"] = map[string]any{"NACOS_USERNAME": "dXNlcg==", "NACOS_PASSWORD": "dGVzdA=="}
	if _, err := db.Resource(reportRef.resource()).Namespace(apps).Create(ctx, creds, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, err := render(metadataValues, true); err != nil || !strings.Contains(data, "- -metadata-secret") || !strings.Contains(data, "reports") || strings.Contains(data, "dGVzdA==") {
		t.Fatal("metadata Secret reference", err)
	}
	zk := map[string]any{"profile": "production", "store": store, "source": "zookeeper", "nacos": map[string]any{"mode": "disabled"},
		"zookeeper": map[string]any{"mode": "existing", "address": "zk.example.org:2181", "xdsSecret": "zk-xds", "traditional": false}}
	for _, ns := range []string{system, apps} {
		ref := resourceID{"v1", "Secret", ns, "zk-xds"}
		secret := ref.object()
		secret.Object["data"] = map[string]any{"ZOOKEEPER_USERNAME": "dXNlcg==", "ZOOKEEPER_PASSWORD": "dGVzdA=="}
		if _, err := db.Resource(ref.resource()).Namespace(ns).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	external, err = render(zk, true)
	if err != nil || !strings.Contains(external, "- -zookeeper-secret") || !strings.Contains(external, "zk.example.org:2181") || strings.Contains(external, "zookeeper://") || strings.Contains(external, "dGVzdA==") {
		t.Fatal("failed to isolate ZooKeeper xDS registration", err)
	}
	ref := resourceID{"v1", "Secret", apps, "zk-xds"}
	secret := ref.object()
	secret.Object["data"] = map[string]any{"ZOOKEEPER_USERNAME": "dXNlcg==", "ZOOKEEPER_PASSWORD": "bmV3"}
	if _, err := db.Resource(ref.resource()).Namespace(apps).Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := render(zk, true); err == nil || !strings.Contains(err.Error(), "differ between namespaces") {
		t.Fatal("mismatched xDS credentials", err)
	}
	id := resourceID{"v1", "Secret", system, "dubbo-controller-tls"}
	if err := db.Resource(id.resource()).Namespace(system).Delete(ctx, id.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := render(nil, true); err == nil {
		t.Fatal("silently replaced missing TLS secret")
	}
}
