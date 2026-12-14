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
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

func TestTwoSitesAndPeerTrust(t *testing.T) {
	f := flags{profile: "multicluster", file: "../../docs/examples/platform-multicluster.yaml"}
	sites, err := f.topology()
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
	sites, err := (&flags{profile: "multicluster", file: "../../docs/examples/platform-multicluster.yaml"}).topology()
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
