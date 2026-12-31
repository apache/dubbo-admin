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
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	core "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktest "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

// Run against the packaged executable. Neither a registry nor a kubeconfig
// is needed. Only the in-cluster HTTPS origin and mounted identities are replaced.
func TestStandaloneConsole(t *testing.T) { testConsole(t, "") }
func testConsole(t *testing.T, registry string) {
	binary := adminBinary(t)
	profile := "kubernetes"
	sets := []string{"istio.mode=existing"}
	if registry == "zookeeper" {
		sets = append(sets, "zookeeper.mode=existing,zookeeper.address=127.0.0.1:2181")
		if os.Getenv("ZOOKEEPER_USERNAME") != "" {
			sets = append(sets, "zookeeper.secret=test-auth")
		}
	} else if registry != "" {
		profile = "default"
		sets = append(sets, "nacos.mode=existing,nacos.address="+registry+",nacos.traditional=true")
	}
	opts, err := LoadOptions(profile, "", sets)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := generateSecrets(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	objects, err := Render(ctx, opts, credentials)
	if err != nil {
		t.Fatal(err)
	}
	var platform *controller.Platform
	if registry == "" && os.Getenv("DUBBO_BROWSER_TEST") == "1" {
		platform = browserController(t, ctx, opts)
	}
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var op controller.Operation
		if r.Header.Get("Authorization") != "Bearer test-console-identity" || json.NewDecoder(r.Body).Decode(&op) != nil || op.Actor != "local:admin" || op.Namespace != opts.Apps || op.Cluster != opts.Cluster {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if platform != nil {
			action := strings.TrimPrefix(r.URL.Path, controller.OperationPath)
			result, err := platform.Operate(r.Context(), action, op)
			if err == nil && action == "publish" {
				err = platform.ReconcileAll(r.Context())
			}
			if err != nil {
				t.Errorf("controller %s: %v", action, err)
				w.WriteHeader(http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		switch r.URL.Path {
		case controller.OperationPath + "bridges":
			fmt.Fprint(w, `{"sides":[]}`)
		case controller.OperationPath + "catalog", controller.OperationPath + "bindings":
			fmt.Fprint(w, "[]")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer peer.Close()
	origin := startAdmin(t, ctx, binary, peer, objects, credentials)
	client, err := login(ctx, origin, credentials.Password)
	if err != nil {
		t.Fatal(err)
	}
	if registry == "zookeeper" {
		checkZookeeper(t, ctx, opts, client, origin)
	} else if registry != "" {
		checkRegistry(t, ctx, opts, client, origin)
	}
	if platform != nil {
		run := exec.CommandContext(ctx, "node", "../../release/platform/test-console.cjs", origin)
		run.Stdin = strings.NewReader(credentials.Password)
		run.Stdout = os.Stdout
		run.Stderr = os.Stderr
		if err := run.Run(); err != nil {
			t.Fatal(err)
		}
		var summary bytes.Buffer
		if err := diagnoseTraffic(ctx, &summary, client, origin, opts); err != nil ||
			!strings.Contains(summary.String(), "revision=3 writtenState=\"Written\" observedRevision=3") {
			t.Fatalf("missing revision after browser rollback: %s, %v", summary.String(), err)
		}
		v, err := platform.View(ctx, "inventory")
		if err != nil || v.Policy.Current.Number != 3 || v.Policy.Status.Observed != 3 || v.Policy.Status.State != "Written" ||
			v.Policy.Current.Policy.TimeoutMillis != 0 || len(v.Policy.History) != 3 || v.Policy.History[2].Policy.TimeoutMillis != 750 ||
			len(v.Policy.Current.Policy.Subsets) != 2 || v.Policy.Current.Policy.Subsets[0].Weight != 100 || v.Policy.Current.Policy.Subsets[1].Weight != 0 ||
			len(v.Policy.History[2].Policy.Subsets) != 2 || v.Policy.History[2].Policy.Subsets[1].Weight != 10 ||
			v.Policy.Current.Actor != "local:admin" {
			t.Fatalf("browser rollback failed: %+v %v", v.Policy, err)
		}
	}
	for path, want := range map[string]string{
		"/api/v1/control-plane/targets/" + opts.Cluster + "/bridges": `"code":"Success"`,
		"/admin/traffic/xds":                                          "<html",
		"/api/v1/control-plane/targets":                               `"bind":true`,
		"/api/v1/control-plane/targets/" + opts.Cluster + "/services": `"code":"Success"`,
		"/api/v1/control-plane/targets/" + opts.Cluster + "/bindings": `"code":"Success"`,
	} {
		response, err := client.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if err != nil || response.StatusCode != 200 || !bytes.Contains(data, []byte(want)) {
			t.Errorf("unexpected response for %s, status %d", path, response.StatusCode)
		}
	}
}

func adminBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("DUBBO_ADMIN_BINARY")
	if binary == "" {
		t.Skip("set DUBBO_ADMIN_BINARY to an Admin executable with embedded UI")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

func adminConfigYAML(t *testing.T, objects []*unstructured.Unstructured) []byte {
	t.Helper()
	for _, obj := range objects {
		if obj.GetName() != "dubbo-admin-config" {
			continue
		}
		if plain, ok, _ := unstructured.NestedString(obj.Object, "stringData", "dubbo-admin.yaml"); ok {
			return []byte(plain)
		}
		raw, _, _ := unstructured.NestedString(obj.Object, "data", "dubbo-admin.yaml")
		content, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	t.Fatal("missing admin configuration")
	return nil
}

func startAdmin(t *testing.T, ctx context.Context, binary string, peer *httptest.Server, objects []*unstructured.Unstructured, credentials Secrets) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	port := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return ln.Addr().(*net.TCPAddr).Port
	}
	console, diag := port(), port()
	var config map[string]any
	if err := yaml.UnmarshalStrict(adminConfigYAML(t, objects), &config); err != nil {
		t.Fatal(err)
	}
	config["console"].(map[string]any)["port"] = console
	config["log"].(map[string]any)["outputPath"] = filepath.Join(dir, "log")
	config["diagnostics"] = map[string]any{"serverPort": diag}
	target := config["platform"].([]any)[0].(map[string]any)
	target["endpoint"] = peer.URL
	target["tokenFile"] = write("token", []byte("test-console-identity"))
	target["caFile"] = write("ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: peer.Certificate().Raw}))
	data, err := yaml.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	command := exec.CommandContext(ctx, binary, "run", "-c", write("console.yaml", data))
	command.Dir = filepath.Dir(binary)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err = command.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait(); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		logData, _ := os.ReadFile(filepath.Join(dir, "log"))
		logs := output.String() + string(logData)
		for _, v := range []string{credentials.Password, credentials.Session, "test-console-identity", os.Getenv("DUBBO_ADMIN_STORE_ADDRESS")} {
			if v != "" && strings.Contains(logs, v) {
				t.Error("console logs exposed authentication data")
				return
			}
		}
	})
	origin := fmt.Sprintf("http://127.0.0.1:%d", console)
	for {
		select {
		case err := <-done:
			logData, _ := os.ReadFile(filepath.Join(dir, "log"))
			// Only count safe markers. The log may contain dynamic config.
			t.Fatalf("admin stopped early: %v, context %v, log bytes %d, config=%t, bootstrap=%t, startup=%t, error=%t", err, ctx.Err(), len(logData), bytes.Contains(logData, []byte("current config")), bytes.Contains(logData, []byte("bootstrap")), bytes.Contains(logData, []byte("starting Admin")), bytes.Contains(logData, []byte("ERROR")))
		case <-ctx.Done():
			t.Fatal("admin did not start")
		case <-time.After(150 * time.Millisecond):
		}
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/ready", diag))
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			break
		}
	}
	return origin
}

// Exercise the embedded UI, session and real policy implementation against
// local API fakes, without a kubeconfig or network access to a real cluster.
func browserController(t *testing.T, ctx context.Context, opts Options) *controller.Platform {
	t.Helper()
	_, _, dynamic := newManager(t)
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("create", "services", func(action ktest.Action) (bool, runtime.Object, error) {
		s := action.(ktest.CreateAction).GetObject().(*core.Service)
		s.UID = "inventory-uid"
		return false, nil, nil
	})
	p := &controller.Platform{Installation: opts.Namespace, Namespace: opts.Apps, Cluster: opts.Cluster, Network: opts.Network, Dynamic: dynamic, Kube: kube}
	// Keep both declarations live while the browser is starting or waiting for a modal.
	now := time.Now()
	p.Now = func() time.Time { return now }
	slice := &discovery.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "inventory-a", Namespace: opts.Apps, Labels: map[string]string{discovery.LabelServiceName: "inventory"},
		OwnerReferences: []metav1.OwnerReference{{Kind: "Service", Name: "inventory", UID: "inventory-uid", Controller: ptr.To(true)}}},
		Ports: []discovery.EndpointPort{{Port: ptr.To(int32(50051))}}}
	for i, version := range []string{"v1", "v2"} {
		pod := &core.Pod{ObjectMeta: metav1.ObjectMeta{Name: "inventory-" + version, Namespace: opts.Apps, UID: types.UID("pod-inventory-" + version), Labels: map[string]string{workload.Managed: "true", workload.Source: "kubernetes", workload.Service: "inventory", "dubbo.apache.org/account": "inventory", "version": version}}, Spec: core.PodSpec{ServiceAccountName: "inventory"},
			Status: core.PodStatus{PodIP: fmt.Sprintf("192.0.2.%d", i+1), Phase: core.PodRunning, Conditions: []core.PodCondition{{Type: core.PodReady, Status: core.ConditionTrue}}}}
		if _, err := kube.CoreV1().Pods(p.Namespace).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Exchange(ctx, pod, workload.Declaration{Application: "inventory", Port: 50051, Started: true, Ready: true, Providers: []workload.Contract{{Protocol: "tri", Interface: "demo.Inventory"}}}); err != nil {
			t.Fatal(err)
		}
		slice.Endpoints = append(slice.Endpoints, discovery.Endpoint{Addresses: []string{pod.Status.PodIP}, Conditions: discovery.EndpointConditions{Ready: ptr.To(true)}, TargetRef: &core.ObjectReference{Kind: "Pod", Namespace: opts.Apps, Name: pod.Name, UID: pod.UID}})
	}
	if _, err := kube.DiscoveryV1().EndpointSlices(opts.Apps).Create(ctx, slice, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	return p
}
