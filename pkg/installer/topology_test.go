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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

func TestTwoSitesAndPeerTrust(t *testing.T) {
	f := flags{profile: "multicluster", file: "../../docs/examples/platform-multicluster.yaml"}
	sites, err := f.topology("install")
	if err != nil {
		t.Fatal(err)
	}
	if !sites[0].options.Federation.Link.Console || sites[1].options.Federation.Link.Console || sites[0].options.Source != "nacos" || sites[1].options.Nacos.Mode != "disabled" {
		t.Fatal("wrong site roles")
	}
	manager, _, _ := newManager(t)
	ctx := context.Background()
	roots, issuer, err := manager.roots(ctx, sites[0].options)
	if err != nil {
		t.Fatal(err)
	}
	if err = manager.apply(ctx, issuer); err != nil {
		t.Fatal(err)
	}
	reuse, _, err := manager.roots(ctx, sites[0].options)
	if err != nil || reuse.mesh.certificate() != roots.mesh.certificate() {
		t.Fatal("installation replaced its own issuer", err)
	}
	var keys []Secrets
	for i, s := range sites {
		o := s.options
		creds, err := manager.siteCredentials(ctx, o, roots)
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, creds)
		data, err := decodePEM(creds.Intermediate)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(data)
		if err != nil || cert.CheckSignatureFrom(roots.mesh.cert) != nil || cert.CheckSignatureFrom(roots.management.cert) == nil {
			t.Fatal("incorrect trust domain")
		}
		if archive := os.Getenv("DUBBO_ISTIO_ARCHIVE"); archive != "" {
			o.Istio.Archive = archive
			objects, err := Render(ctx, o, creds)
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]bool{}
			for _, obj := range objects {
				found[obj.GetKind()+"/"+obj.GetName()] = true
				if obj.GetKind() == "Deployment" && obj.GetName() == "istiod" {
					if hash, _, _ := unstructured.NestedString(obj.Object, "spec", "template", "metadata", "annotations", "platform.dubbo.apache.org/issuer"); len(hash) != 64 {
						t.Fatal("missing Istiod rollout annotation")
					}
				}
				if obj.GetName() == "cacerts" && priority(obj) >= 3 {
					t.Fatal("trust established after pilot")
				}
				if obj.GetKind() == "Deployment" {
					raw, err := obj.MarshalJSON()
					if err != nil || strings.Contains(string(raw), creds.PeerKey) || strings.Contains(string(raw), "dubbo-federation-issuer") {
						t.Fatal("private key in workload")
					}
				}
			}
			if found["Deployment/dubbo-admin"] != (i == 0) || found["Deployment/dubbo-nacos"] != (i == 0) || !found["Deployment/dubbo-eastwest"] || !found["Secret/cacerts"] {
				t.Fatal(found)
			}
		}
	}
	if keys[0].IntermediateKey == keys[1].IntermediateKey || keys[0].Root != keys[1].Root || keys[0].PeerKey == keys[1].PeerKey || keys[0].Root == keys[0].PeerCA {
		t.Fatal("unexpected cross-site credentials")
	}
	dir := t.TempDir()
	for k, v := range map[string]string{"tls.crt": keys[1].PeerCert, "tls.key": keys[1].PeerKey, "peer-ca.crt": keys[1].PeerCA} {
		content, _ := base64.StdEncoding.DecodeString(v)
		if err = os.WriteFile(dir+"/"+k, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	o := sites[1].options
	platform := &controller.Platform{Namespace: o.Apps, Cluster: o.Cluster, Network: o.Network}
	server, err := platform.Peer(o.Federation.Link, dir)
	if err != nil {
		t.Fatal(err)
	}
	peer := httptest.NewUnstartedServer(server.Handler)
	peer.TLS = server.TLSConfig
	peer.StartTLS()
	defer peer.Close()
	for i, s := range keys {
		cert, _ := base64.StdEncoding.DecodeString(s.PeerCert)
		key, _ := base64.StdEncoding.DecodeString(s.PeerKey)
		client, err := tls.X509KeyPair(cert, key)
		if err != nil {
			t.Fatal(err)
		}
		pool := x509.NewCertPool()
		pool.AddCert(roots.management.cert)
		cfg := &tls.Config{Certificates: []tls.Certificate{client}, RootCAs: pool, ServerName: o.Cluster + ".controller.dubbo.mesh", MinVersion: tls.VersionTLS13}
		conn, err := tls.Dial("tcp", peer.Listener.Addr().String(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = conn.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
		buf := make([]byte, 128)
		n, err := conn.Read(buf)
		conn.Close()
		if (i == 0 && (err != nil || !strings.Contains(string(buf[:n]), "403"))) || (i == 1 && err == nil) {
			t.Fatalf("management identity %d: %q %v", i, string(buf[:n]), err)
		}
	}
}

func TestFederationRenewal(t *testing.T) {
	sites, err := (&flags{profile: "multicluster", file: "../../docs/examples/platform-multicluster.yaml"}).topology("install")
	if err != nil {
		t.Fatal(err)
	}
	m, _, _ := newManager(t)
	ctx := context.Background()
	o := sites[0].options
	roots, issuer, err := m.roots(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.siteCredentials(ctx, o, roots)
	if err != nil {
		t.Fatal(err)
	}
	intermediate := resourceID{"v1", "Secret", o.Istio.Namespace, "cacerts"}.object()
	mark(intermediate, o, "dubbo")
	intermediate.Object["data"] = map[string]any{"ca-cert.pem": first.Intermediate, "ca-key.pem": first.IntermediateKey}
	peer := resourceID{"v1", "Secret", o.Namespace, "dubbo-federation"}.object()
	mark(peer, o, "dubbo")
	peer.Object["data"] = map[string]any{"tls.crt": first.PeerCert, "tls.key": first.PeerKey}
	for _, obj := range []*unstructured.Unstructured{intermediate, peer} {
		if err := m.apply(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	second, err := m.siteCredentialsAt(ctx, o, roots, now)
	if err != nil || second.Intermediate != first.Intermediate || second.PeerCert != first.PeerCert {
		t.Fatal("early rotation", err)
	}
	when := now.AddDate(3, 0, -45)
	if certificateStatus(intermediate, when) != "CertificateRenewalDue" || certificateStatus(peer, when) != "InvalidCertificate" || certificateStatus(issuer, now.AddDate(7, 0, 0)) != "TrustAnchorRotationDue" {
		t.Fatal("incorrect renewal warning")
	}
	next, err := m.siteCredentialsAt(ctx, o, roots, when)
	if err != nil || next.Intermediate == first.Intermediate || next.PeerCert == first.PeerCert || next.Root != first.Root || next.PeerCA != first.PeerCA {
		t.Fatal("incorrect renewal", err)
	}
	data := issuer.Object["data"].(map[string]any)
	data["management.key"] = data["mesh.key"]
	data["management.crt"] = data["mesh.crt"]
	if err = m.apply(ctx, issuer); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.roots(ctx, o); err == nil {
		t.Fatal("aliased trust anchors accepted")
	}
}

func TestLegacyMultiReplicaCLI(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	data, err := os.ReadFile("../../docs/examples/platform-multicluster.yaml")
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(string(data), "cluster: cluster-a", "cluster: cluster-a\n      replicas: 2", 1)
	multi := write("multi.yaml", legacy)
	single := write("single.yaml", "profile: production\nnacos:\n  mode: disabled\n")

	// Stop at the installation lookup. The CLI must reach it before deciding
	// how to handle existing state, without contacting a real cluster.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/namespaces/kube-system":
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":"site-a"}}`)
		case "GET /api/v1/namespaces/dubbo-system/configmaps/dubbo-installation":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`)
		default:
			t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer api.Close()
	kubeconfig := write("kubeconfig", fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: local
  cluster: {server: %s}
contexts:
- name: cluster-a
  context: {cluster: local}
current-context: cluster-a
`, api.URL))
	run := func(file, action, want string, extra ...string) {
		t.Helper()
		cmd := &cobra.Command{Use: "dubbo-admin", SilenceErrors: true, SilenceUsage: true}
		cmd.AddCommand(Commands()...)
		cmd.SetOut(io.Discard)
		args := []string{action, "-f", file}
		if action != "manifest" {
			args = append(args, "--kubeconfig", kubeconfig)
		}
		cmd.SetArgs(append(args, extra...))
		if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s %s %v: got %v, want %q", action, filepath.Base(file), extra, err, want)
		}
	}
	for _, file := range []string{multi, single} {
		lookup := "no installation found in dubbo-system"
		if file == multi {
			lookup = "no installation on cluster-a"
		}
		run(file, "uninstall", lookup, "--yes")
		run(file, "restore", lookup, "--yes", "--snapshot", filepath.Join(dir, "snapshot"))
		for _, action := range []string{"backup", "status", "verify", "diagnose"} {
			run(file, action, lookup)
		}
		for _, action := range []string{"install", "upgrade", "rollback", "manifest"} {
			run(file, action, "multiple Admin replicas require")
		}
		for _, action := range []string{"install", "upgrade"} {
			run(file, action, "multiple Admin replicas require", "--dry-run")
		}
		run(file, "backup", "store.secret requires", "--set", "store.secret=orphan")
	}
	run(multi, "uninstall", "review both contexts")
	run(single, "uninstall", "review status and pass --yes")
	run(multi, "backup", "require independent clusters", "--set", "network=shared")
}
