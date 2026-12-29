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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic/fake"
	ktest "k8s.io/client-go/testing"
)

func newManager(t *testing.T) (manager, Options, *fake.FakeDynamicClient) {
	t.Helper()
	o, err := LoadOptions("kubernetes", "", []string{"istio.mode=existing"})
	if err != nil {
		t.Fatal(err)
	}
	base := resourceID{"apps/v1", "Deployment", o.Istio.Namespace, "istiod"}.object()
	base.Object["spec"] = map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "discovery", "image": "docker.io/istio/pilot:" + IstioVersion}}}}}
	markReady(base)
	cm := resourceID{"v1", "ConfigMap", o.Istio.Namespace, "istio-sidecar-injector"}.object()
	cm.Object["data"] = map[string]any{"config": "templates:\n  grpc-agent: GRPC_XDS_BOOTSTRAP /etc/istio/proxy/grpc-bootstrap.json"}
	hook := resourceID{"admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration", "", "istio-sidecar-injector"}.object()
	hook.Object["webhooks"] = []any{map[string]any{
		"clientConfig": map[string]any{"caBundle": "Y2E=", "service": map[string]any{"name": "istiod", "namespace": o.Istio.Namespace}},
		"rules":        []any{map[string]any{"operations": []any{"CREATE"}, "apiGroups": []any{""}, "apiVersions": []any{"v1"}, "resources": []any{"pods"}}},
	}}
	objects := []runtime.Object{base, cm, hook}
	for _, name := range []string{"serviceentries.networking.istio.io", "destinationrules.networking.istio.io", "virtualservices.networking.istio.io", "peerauthentications.security.istio.io"} {
		crd := resourceID{"apiextensions.k8s.io/v1", "CustomResourceDefinition", "", name}.object()
		markReady(crd)
		objects = append(objects, crd)
	}
	c := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Group: "platform.dubbo.apache.org", Version: "v1alpha1", Resource: "dubboworkloads"}: "DubboWorkloadList",
		{Group: "platform.dubbo.apache.org", Version: "v1alpha1", Resource: "dubbopolicies"}:  "DubboPolicyList",
		{Group: "platform.dubbo.apache.org", Version: "v1alpha1", Resource: "dubbobindings"}:  "DubboBindingList",
		{Version: "v1", Resource: "services"}:                                                 "ServiceList",
		{Group: "networking.istio.io", Version: "v1", Resource: "gateways"}:                   "GatewayList",
		{Group: "networking.istio.io", Version: "v1", Resource: "virtualservices"}:            "VirtualServiceList",
		{Group: "networking.istio.io", Version: "v1", Resource: "destinationrules"}:           "DestinationRuleList",
		{Group: "networking.istio.io", Version: "v1", Resource: "serviceentries"}:             "ServiceEntryList",
		{Version: "v1", Resource: "resourcequotas"}:                                           "ResourceQuotaList",
		{Version: "v1", Resource: "pods"}:                                                     "PodList", {Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
	}, objects...)
	c.PrependReactor("create", "*", func(a ktest.Action) (bool, runtime.Object, error) {
		obj := a.(ktest.CreateAction).GetObject().(*unstructured.Unstructured)
		obj.SetUID(types.UID(obj.GetName() + "-owned"))
		obj.SetResourceVersion("1")
		markReady(obj)
		return false, nil, nil
	})
	c.PrependReactor("create", "selfsubjectaccessreviews", func(a ktest.Action) (bool, runtime.Object, error) {
		obj := a.(ktest.CreateAction).GetObject().(*unstructured.Unstructured)
		obj.Object["status"] = map[string]any{"allowed": true}
		return true, obj, nil
	})
	return manager{client: c, out: io.Discard, system: o.Namespace}, o, c
}
func markReady(obj *unstructured.Unstructured) {
	switch obj.GetKind() {
	case "CustomResourceDefinition":
		obj.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Established", "status": "True"}}}
	case "Deployment":
		obj.Object["status"] = map[string]any{"updatedReplicas": int64(1), "availableReplicas": int64(1), "replicas": int64(1), "observedGeneration": int64(1)}
	}
}
func TestInstallResumeAndRemove(t *testing.T) {
	m, o, c := newManager(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fail := true
	c.PrependReactor("create", "deployments", func(a ktest.Action) (bool, runtime.Object, error) {
		if fail {
			fail = false
			return true, nil, errors.New("interruption")
		}
		return false, nil, nil
	})
	if err := m.install(ctx, "install", o, nil); err == nil || !strings.Contains(err.Error(), "interruption") {
		t.Fatal(err)
	}
	state, err := m.read(ctx)
	if err != nil || state == nil || state.Phase != "Installing" {
		t.Fatal(err)
	}
	certs, err := m.credentials(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.install(ctx, "install", o, state); err != nil {
		t.Fatal(err)
	}
	state, err = m.read(ctx)
	if err != nil || state.Phase != "Ready" || state.Previous != nil {
		t.Fatal(err)
	}
	if err = m.status(ctx, state, false); err != nil {
		t.Fatal(err)
	}
	c.ClearActions()
	if err = m.install(ctx, "install", o, state); err != nil {
		t.Fatal(err)
	}
	for _, a := range c.Actions() {
		if a.GetResource().Resource == "selfsubjectaccessreviews" {
			continue
		}
		if a.GetVerb() == "create" || a.GetVerb() == "patch" || a.GetVerb() == "delete" {
			t.Errorf("unexpected replay %s %s", a.GetVerb(), a.GetResource())
		}
	}
	current, err := m.credentials(ctx, o)
	if err != nil || current.Password != certs.Password || current.Key != certs.Key || current.CA != certs.CA {
		t.Fatal("credentials changed")
	}
	newer := o
	newer.Images.Admin = "local/admin:v2"
	if _, err = plan("install", newer, state); err == nil {
		t.Fatal("install silently upgraded")
	}
	upgrade, err := plan("upgrade", newer, state)
	if err != nil || upgrade.Previous == nil || *upgrade.Previous != o {
		t.Fatal(err)
	}
	undo, err := plan("rollback", *upgrade.Previous, &upgrade)
	if err != nil || undo.Current != o || undo.Previous == nil || *undo.Previous != newer {
		t.Fatal(err)
	}
	dep := probeDeployment(o, "guard", "inventory", "kubernetes")
	if err = unstructured.SetNestedField(dep.Object, "true", "spec", "template", "metadata", "labels", "dubbo.apache.org/managed"); err != nil {
		t.Fatal(err)
	}
	r := identify(dep)
	if _, err = m.api(r).Create(ctx, dep, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = m.uninstall(ctx, state); err == nil || !strings.Contains(err.Error(), "unenroll") {
		t.Fatal(err)
	}
	if err = m.api(r).Delete(ctx, r.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = m.uninstall(ctx, state); err != nil {
		t.Fatal(err)
	}
	for _, r := range []resourceID{{"apps/v1", "Deployment", "istio-system", "istiod"}, {"v1", "Secret", o.Namespace, "dubbo-controller-tls"}, {"v1", "Namespace", "", o.Apps}} {
		if got, err := m.get(ctx, r); err != nil || got == nil {
			t.Fatal("missing retained", r)
		}
	}
	if got, err := m.get(ctx, resourceID{"admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration", "", o.Namespace + "-dubbo-agent"}); err != nil || got != nil {
		t.Fatal("enrollment still active")
	}
}

func TestLegacyMultiReplicaUninstall(t *testing.T) {
	ctx := t.Context()
	m, _, client := newManager(t)
	o, err := LoadOptions("production", "", []string{"istio.mode=existing,nacos.mode=disabled,store.type=mysql,store.secret=admin-store"})
	if err != nil {
		t.Fatal(err)
	}

	// Old production records predate the store field entirely.
	current, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&o)
	if err != nil {
		t.Fatal(err)
	}
	delete(current, "store")
	raw, err := json.Marshal(map[string]any{"Current": current, "Phase": "Ready", "Version": Release, "Istio": IstioVersion})
	if err != nil {
		t.Fatal(err)
	}
	obj := resourceID{"v1", "ConfigMap", m.system, stateName}.object()
	mark(obj, o, "installer")
	obj.Object["data"] = map[string]any{"installation.json": string(raw)}
	if err := m.apply(ctx, obj); err != nil {
		t.Fatal(err)
	}

	read := func(phase string) *installation {
		t.Helper()
		state, err := m.read(ctx)
		if err != nil || state == nil || state.Phase != phase {
			t.Fatalf("could not reload %s record: %v", phase, err)
		}
		if _, err := Render(ctx, state.Current, Secrets{}); err == nil || !strings.Contains(err.Error(), "store.type") {
			t.Fatalf("expected shared store validation in %s, got %v", phase, err)
		}
		return state
	}
	interrupted := errors.New("interrupted during cleanup")
	fail := true
	client.PrependReactor("list", "virtualservices", func(ktest.Action) (bool, runtime.Object, error) {
		if fail {
			return true, nil, interrupted
		}
		return false, nil, nil
	})
	if err := m.uninstall(ctx, read("Ready")); !errors.Is(err, interrupted) {
		t.Fatalf("expected interrupted uninstall, got %v", err)
	}
	fail = false
	if err := m.uninstall(ctx, read("Uninstalling")); err != nil {
		t.Fatal(err)
	}
	done := read("Uninstalled")

	// The exception applies only to the replica count during cleanup.
	done.Current.Store.Type = "memory"
	for _, phase := range []string{"Ready", "Installing"} {
		done.Phase = phase
		if err := m.save(ctx, *done); err != nil {
			t.Fatal(err)
		}
		if _, err := m.read(ctx); err == nil {
			t.Fatalf("accepted a multi-replica memory installation in %s", phase)
		}
	}
}

func TestExternalZooKeeperPreflight(t *testing.T) {
	m, _, _ := newManager(t)
	o, err := LoadOptions("kubernetes", "", []string{"istio.mode=existing,source=zookeeper,zookeeper.mode=existing,zookeeper.address=registry:2181,zookeeper.xdsSecret=zk-xds,zookeeper.traditional=false"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var appSecret *unstructured.Unstructured
	for _, ns := range []string{o.Namespace, o.Apps} {
		ref := resourceID{"v1", "Secret", ns, "zk-xds"}
		obj := ref.object()
		password := "dGVzdA=="
		if ns == o.Apps {
			password = "bmV3"
		}
		obj.Object["data"] = map[string]any{"ZOOKEEPER_USERNAME": "dXNlcg==", "ZOOKEEPER_PASSWORD": password}
		appSecret, err = m.api(ref).Create(ctx, obj, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if ns == o.Namespace {
			if err = m.install(ctx, "install", o, nil); err == nil || !strings.Contains(err.Error(), "missing ZooKeeper Secret "+o.Apps) {
				t.Fatal("missing agent secret", err)
			}
		}
	}
	if err = m.install(ctx, "install", o, nil); err == nil || !strings.Contains(err.Error(), "credentials differ") {
		t.Fatal("accepted different credentials", err)
	}
	if err = unstructured.SetNestedField(appSecret.Object, "dGVzdA==", "data", "ZOOKEEPER_PASSWORD"); err != nil {
		t.Fatal(err)
	}
	if _, err = m.api(resourceID{"v1", "Secret", o.Apps, "zk-xds"}).Update(ctx, appSecret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = m.install(ctx, "install", o, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightBeforeAnyWrite(t *testing.T) {
	m, o, c := newManager(t)
	ctx := context.Background()
	foreign := resourceID{"apps/v1", "Deployment", o.Namespace, "dubbo-admin"}
	if _, err := m.api(foreign).Create(ctx, foreign.object(), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	c.ClearActions()
	if err := m.install(ctx, "install", o, nil); err == nil || !strings.Contains(err.Error(), "not owned") {
		t.Fatal(err)
	}
	for _, a := range c.Actions() {
		if a.GetVerb() != "get" {
			t.Fatal("changes made before preflight")
		}
	}
}

func TestPreviewAndProbe(t *testing.T) {
	m, o, _ := newManager(t)
	ctx := context.Background()
	creds, err := generateSecrets(o)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := Render(ctx, o, creds)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = renderRedacted(&out, resources); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{creds.Key, creds.CA, creds.Cert, creds.Session, creds.Password} {
		if strings.Contains(out.String(), key) {
			t.Fatal("credential exposed")
		}
	}
	out.Reset()
	f := flags{profile: "kubernetes", kubeconfig: "/missing", dryRun: true, timeout: time.Second, sets: []string{"istio.mode=existing"}}
	if err = f.execute(ctx, "install", &out); err != nil || !strings.Contains(out.String(), "dubbo-admin-config") {
		t.Fatal(err)
	}
	if _, err := m.read(ctx); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" && r.PostFormValue("password") == "example" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "active", Path: "/"})
			fmt.Fprint(w, `{"code":"Success","data":true}`)
			return
		}
		if _, err := r.Cookie("session"); err != nil || r.URL.Path != "/api/v1/control-plane/targets/local/services" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"code":"Success","data":[{"application":"inventory-test","binding":{"name":"inventory-test","source":{"type":"nacos","clusterId":"local"}},"instances":[{"metadataRevision":"0123456789abcdef0123456789abcdef","available":true,"pod":"inventory-0","served":{"successful":1}}],"consumers":["order-test"],"coverage":{"clients":[{"application":"order-test","state":"Ready","report":{"metadataReads":{"confirmed":1,"center":1}},"hits":[{"state":"Confirmed","pod":"inventory-0"}]}]}}]}`)
	}))
	defer server.Close()
	client, err := login(ctx, server.URL, "example")
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if ready, err := catalogReady(ctx, client, server.URL, "local", "test", "nacos", "disabled"); err != nil || ready {
		t.Fatal("unexpected direct metadata proof", err)
	}
	for _, source := range []string{"kubernetes", "nacos"} {
		ok, err := catalogReady(ctx, client, server.URL, "local", "test", source, "nacos")
		if err != nil || ok != (source == "nacos") {
			t.Fatal(err, ok)
		}
	}
}

func TestMissingTunnelPermissionStopsInstall(t *testing.T) {
	m, o, c := newManager(t)
	c.PrependReactor("create", "selfsubjectaccessreviews", func(a ktest.Action) (bool, runtime.Object, error) {
		obj := a.(ktest.CreateAction).GetObject().(*unstructured.Unstructured)
		sub, _, _ := unstructured.NestedString(obj.Object, "spec", "resourceAttributes", "subresource")
		obj.Object["status"] = map[string]any{"allowed": sub != "portforward"}
		return true, obj, nil
	})
	if err := m.install(context.Background(), "install", o, nil); err == nil || !strings.Contains(err.Error(), "portforward") {
		t.Fatal(err)
	}
	for _, a := range c.Actions() {
		if a.GetVerb() != "get" && a.GetResource().Resource != "selfsubjectaccessreviews" {
			t.Fatal("mutated cluster before access review completed")
		}
	}
}

func TestControllerRenewalPreservesTrust(t *testing.T) {
	m, o, _ := newManager(t)
	ctx := context.Background()
	if err := m.install(ctx, "install", o, nil); err != nil {
		t.Fatal(err)
	}
	before, err := m.controllerCredentials(ctx, o, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	after, err := m.controllerCredentials(ctx, o, time.Now().AddDate(0, 0, 351))
	if err != nil || after.Cert == before.Cert || after.Key == before.Key || after.CA != before.CA {
		t.Fatal("unexpected renewal", err)
	}
	id := resourceID{"v1", "Secret", o.Namespace, "dubbo-workload-issuer"}
	if err = m.api(id).Delete(ctx, id.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.credentials(ctx, o); err == nil {
		t.Fatal("silently reset active trust")
	}
}

func TestEnrollmentOrderAndNamespaceDrift(t *testing.T) {
	m, o, c := newManager(t)
	ctx := context.Background()
	if err := m.install(ctx, "install", o, nil); err != nil {
		t.Fatal(err)
	}
	webhook, active := false, false
	for _, a := range c.Actions() {
		if a.GetResource().Resource == "mutatingwebhookconfigurations" && a.GetVerb() == "create" {
			webhook = true
		}
		var obj runtime.Object
		if a.GetResource().Resource != "namespaces" {
			continue
		}
		switch a.GetVerb() {
		case "create":
			obj = a.(ktest.CreateAction).GetObject()
		case "update":
			obj = a.(ktest.UpdateAction).GetObject()
		default:
			continue
		}
		ns := obj.(*unstructured.Unstructured)
		if ns.GetName() == o.Apps && ns.GetLabels()["dubbo.apache.org/enroll"] != "" {
			if !webhook {
				t.Fatal("enrolled before webhook was installed")
			}
			active = true
		}
	}
	if !active {
		t.Fatal("never enrolled")
	}
	id := resourceID{"v1", "Namespace", "", o.Apps}
	ns, err := m.owned(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	labs := ns.GetLabels()
	labs["unrelated"] = "keep"
	delete(labs, "dubbo.apache.org/enroll")
	ns.SetLabels(labs)
	if _, err = m.api(id).Update(ctx, ns, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	prior, err := m.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.install(ctx, "install", o, prior); err != nil {
		t.Fatal(err)
	}
	ns, err = m.owned(ctx, id)
	if err != nil || ns.GetLabels()["dubbo.apache.org/enroll"] != o.Namespace || ns.GetLabels()["unrelated"] != "keep" {
		t.Fatal("namespace ownership or drift handling failed", err)
	}
}

func TestPruneOnlyThisInstallationsRoutes(t *testing.T) {
	m, o, _ := newManager(t)
	ctx := context.Background()
	for _, owner := range []string{o.Namespace, "foreign"} {
		id := resourceID{"networking.istio.io/v1", "VirtualService", o.Apps, owner}
		obj := id.object()
		obj.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "dubbo-controller", "dubbo.apache.org/installation": owner, "dubbo.apache.org/federation": "import"})
		if _, err := m.api(id).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.removeGenerated(ctx, o); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{o.Namespace, "foreign"} {
		id := resourceID{"networking.istio.io/v1", "VirtualService", o.Apps, owner}
		obj, err := m.get(ctx, id)
		if err != nil || (obj == nil) != (owner == o.Namespace) {
			t.Fatal("unexpected cleanup", id, err)
		}
	}
}

func TestExternalInjectorPreflight(t *testing.T) {
	ctx := context.Background()
	for _, r := range []resourceID{{"v1", "ConfigMap", "istio-system", "istio-sidecar-injector"}, {"admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration", "", "istio-sidecar-injector"}} {
		m, o, _ := newManager(t)
		if err := m.api(r).Delete(ctx, r.Name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := m.install(ctx, "install", o, nil); err == nil || !strings.Contains(err.Error(), "injector") {
			t.Fatal(err)
		}
		if obj, err := m.get(ctx, resourceID{"v1", "Namespace", "", o.Namespace}); err != nil || obj != nil {
			t.Fatal("preflight occurred after writes")
		}
	}
	_, o, _ := newManager(t)
	if _, err := plan("upgrade", o, &installation{Version: "unknown", Istio: IstioVersion, Current: stored(o)}); err == nil {
		t.Fatal("unexpected migration from unknown schema")
	}
}

func TestVerifyZooKeeperMembership(t *testing.T) {
	for _, registered := range []bool{false, true} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"code":"Success","data":[{"application":"inventory-test","binding":{"name":"inventory-test","source":{"type":"zookeeper","clusterId":"local"}},"instances":[{"metadataRevision":"0123456789abcdef0123456789abcdef","available":true,"zookeeper":%t,"pod":"inventory-0","served":{"successful":1}}],"consumers":["order-test"],"coverage":{"clients":[{"application":"order-test","state":"Ready","report":{"metadataReads":{"confirmed":1,"center":1}},"hits":[{"state":"Confirmed","pod":"inventory-0"}]}]}}]}`, registered)
		}))
		ok, err := catalogReady(context.Background(), s.Client(), s.URL, "local", "test", "zookeeper", "zookeeper")
		s.Close()
		if err != nil || ok != registered {
			t.Fatal("ZooKeeper membership", registered, err, ok)
		}
	}
}

func TestProbeEvidenceAndMutualStartup(t *testing.T) {
	_, o, _ := newManager(t)
	if modes, err := startupModes("all"); err != nil || len(modes) != 3 {
		t.Fatal(modes, err)
	}
	for _, role := range []string{"order", "inventory"} {
		obj := scenarioDeployment(o, "verify-test", role, "kubernetes", "mutual")
		list, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
		app := list[0].(map[string]any)
		if app["readinessProbe"] != nil || app["args"].([]any)[0] != "mutual-"+role || obj.GetLabels()[probeKey+"-mutual"] != "true" {
			t.Fatal("circular readiness dependency")
		}
	}
	grant := controller.ProbeGrant{Consumer: "east", Provider: "west", Service: "inventory-verify-test"}
	addr := "192.0.2.10:15443"
	for _, tc := range []struct {
		expiry  time.Duration
		success int
		want    bool
	}{
		{time.Minute, 1, true}, {-time.Minute, 1, false}, {time.Minute, 0, false},
	} {
		expiry := time.Now().Add(tc.expiry)
		side := controller.BridgeSide{Direction: "import", State: "Current", Expires: &expiry, Items: []controller.Projection{{Service: grant.Service, Gateway: addr, Routes: 1, Clients: &controller.GatewayClients{Expected: 1, Matched: 1, WithSuccess: tc.success}}}}
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/control-plane/targets/east/bridges" {
				t.Error(r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "Success", "data": controller.BridgeStatus{Peer: "west", Sides: []controller.BridgeSide{side}}})
		}))
		ok, err := gatewayReady(context.Background(), s.Client(), s.URL, grant, addr)
		s.Close()
		if err != nil || ok != tc.want {
			t.Fatal(tc, err, ok)
		}
	}
}

func TestProbeStartsWithSubscriptionAndOwnedAdmin(t *testing.T) {
	m, o, _ := newManager(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	consumer := resourceID{"platform.dubbo.apache.org/v1alpha1", "DubboWorkload", o.Apps, "consumer-uid"}
	obj := consumer.object()
	obj.SetLabels(map[string]string{"dubbo.apache.org/service": "order-verify", "app.kubernetes.io/managed-by": "dubbo-controller"})
	obj.Object["spec"] = map[string]any{"service": "order-verify", "uid": consumer.Name, "expires": time.Now().Add(time.Minute).Format(time.RFC3339),
		"declaration": map[string]any{"application": "order-verify", "started": true, "references": []any{map[string]any{"group": "verify", "protocol": "tri"}}}}
	if _, err := m.api(consumer).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := m.awaitSubscription(ctx, o, "verify"); err != nil {
		t.Fatal(err)
	}

	dep := resourceID{"apps/v1", "Deployment", o.Namespace, "dubbo-admin"}.object()
	dep.SetUID("deployment-id")
	rs := resourceID{"apps/v1", "ReplicaSet", o.Namespace, "dubbo-admin-123"}
	child := rs.object()
	child.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(dep, dep.GroupVersionKind())})
	child, err := m.api(rs).Create(ctx, child, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pod := resourceID{"v1", "Pod", o.Namespace, "any"}.object()
	pod.SetLabels(map[string]string{"app": "dubbo-admin"})
	if ok, err := m.adminReplica(ctx, pod, dep); ok || err != nil {
		t.Fatal("accepted label alone", err)
	}
	pod.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(child, child.GroupVersionKind())})
	if ok, err := m.adminReplica(ctx, pod, dep); !ok || err != nil {
		t.Fatal("cannot select owned pod", err)
	}
	dep.SetUID("replaced")
	if ok, err := m.adminReplica(ctx, pod, dep); ok || err != nil {
		t.Fatal("accepted obsolete pod", err)
	}
}

func TestRedactedTrafficDiagnostic(t *testing.T) {
	opts := Options{Cluster: "local", Apps: "apps", Federation: &SiteOptions{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/control-plane/targets/local/services":
			fmt.Fprint(w, `{"code":"Success","data":[{"binding":{"name":"inventory","source":{"type":"nacos"}},"error":"private-info","instances":[{"ip":"private-info","ready":true}],"coverage":{"clients":[{"state":"Ready","pod":"private-info","hits":[{"state":"Confirmed"}]}]}}]}`)
		case "/api/v1/control-plane/targets/local/bindings":
			fmt.Fprint(w, `{"code":"Success","data":[{"state":"Ambiguous","consumer":{"account":"private-info"}}]}`)
		case "/api/v1/control-plane/targets/local/bridges":
			fmt.Fprint(w, `{"code":"Success","data":{"sides":[{"direction":"import","state":"Expired","items":[{"service":"inventory","gateway":"private-info","clients":{"rejected":2}}]}]}}`)
		default:
			http.Error(w, "private-info", http.StatusForbidden)
		}
	}))
	defer server.Close()
	var buf bytes.Buffer
	if err := diagnoseTraffic(context.Background(), &buf, server.Client(), server.URL, opts); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, term := range []string{"inventory", "conflictOrError=true", "Confirmed", "Ambiguous", "Expired", "rejected=2"} {
		if !strings.Contains(out, term) {
			t.Fatal(out)
		}
	}
	opts.Cluster = "other"
	err := diagnoseTraffic(context.Background(), &buf, server.Client(), server.URL, opts)
	if err == nil || strings.Contains(err.Error()+buf.String(), "private-info") {
		t.Fatal("sensitive output in diagnostic")
	}
}

func TestFirstUpgradePreservesOtherFieldOwners(t *testing.T) {
	m, o, c := newManager(t)
	ctx := context.Background()
	id := resourceID{"apps/v1", "Deployment", m.system, "dubbo-controller"}
	obj := id.object()
	mark(obj, o, "dubbo")
	obj.Object["spec"] = map[string]any{"replicas": int64(1)}
	live := obj.DeepCopy()
	live.SetManagedFields([]metav1.ManagedFieldsEntry{
		{Manager: ManagedBy, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: id.API, FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:spec":{"f:replicas":{}}}`)}},
		{Manager: "external", Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: id.API, FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:metadata":{"f:labels":{"f:team":{}}}}`)}},
	})
	if _, err := m.api(id).Create(ctx, live, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	obj.Object["spec"] = map[string]any{"replicas": int64(2)}
	migrated, applied := false, false
	c.PrependReactor("patch", "deployments", func(a ktest.Action) (bool, runtime.Object, error) {
		p := a.(ktest.PatchAction)
		switch p.GetPatchType() {
		case types.JSONPatchType:
			data := string(p.GetPatch())
			if !strings.Contains(data, `"path":"/metadata/resourceVersion","value":"1"`) || migrated {
				t.Fatal(data)
			}
			migrated = true
			return false, nil, nil
		case types.ApplyPatchType:
			current, err := c.Tracker().Get(id.resource(), id.Namespace, id.Name)
			if err != nil {
				t.Fatal(err)
			}
			owners := current.(*unstructured.Unstructured).GetManagedFields()
			ops := map[string]metav1.ManagedFieldsOperationType{}
			for _, f := range owners {
				ops[f.Manager] = f.Operation
			}
			if !migrated || ops[ManagedBy] != metav1.ManagedFieldsOperationApply || ops["external"] != metav1.ManagedFieldsOperationUpdate {
				t.Fatal(ops)
			}
			applied = true
			return true, obj, nil
		default:
			t.Fatalf("unexpected patch %v", p.GetPatchType())
		}
		return false, nil, nil
	})
	if err := m.apply(ctx, obj); err != nil || !applied {
		t.Fatalf("apply failed: %v", err)
	}
}
