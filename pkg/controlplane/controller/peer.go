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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const peerPath = "/v1/federation/"
const maxPeerBytes = 8 << 20

func peerDNS(cluster string) string { return cluster + ".controller.dubbo.mesh" }

// The inter-cluster listener has its own trust anchor, distinct from both
// workload mTLS and Kubernetes identities. It never accepts a kubeconfig.
func (p *Platform) Peer(link Link, dir string) (*http.Server, error) {
	if err := link.Validate(); err != nil {
		return nil, err
	}
	if p.Namespace != link.Local.Namespace || p.Cluster != link.Local.Cluster || p.Network != link.Local.Network {
		return nil, fmt.Errorf("unexpected local site")
	}
	pem, err := os.ReadFile(dir + "/peer-ca.crt")
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("invalid management trust anchor")
	}
	pair := func() (*tls.Certificate, error) {
		c, err := tls.LoadX509KeyPair(dir+"/tls.crt", dir+"/tls.key")
		return &c, err
	}
	if _, err = pair(); err != nil {
		return nil, err
	}
	peer := peerDNS(link.Remote.Cluster)
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{IdleConnTimeout: 30 * time.Second, TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: peer, RootCAs: roots,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return pair() },
	}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exchange := func(ctx context.Context, action string, body any) (json.RawMessage, error) {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+link.Remote.Management+peerPath+action, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/json")
		reply, err := client.Do(request)
		if err != nil {
			return nil, fmt.Errorf("management channel to %s unavailable: %w", link.Remote.Cluster, err)
		}
		defer reply.Body.Close()
		if reply.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("peer %s rejected %s (HTTP %d)", link.Remote.Cluster, action, reply.StatusCode)
		}
		data, err = io.ReadAll(io.LimitReader(reply.Body, maxPeerBytes+1))
		if err != nil || len(data) > maxPeerBytes || !json.Valid(data) {
			return nil, fmt.Errorf("invalid peer response")
		}
		return data, nil
	}
	f := &Federation{Link: link}
	f.Pull = func(ctx context.Context) (Exchange, error) {
		data, err := exchange(ctx, "exports", nil)
		var snapshot Exchange
		if err != nil {
			return snapshot, err
		}
		err = workload.Decode(bytes.NewReader(data), &snapshot)
		return snapshot, err
	}
	if f.Console {
		f.Forward = func(ctx context.Context, action string, op Operation) (json.RawMessage, error) {
			if !validOperation(action) || op.Namespace != link.Remote.Namespace || op.Cluster != link.Remote.Cluster {
				return nil, fmt.Errorf("invalid remote operation scope")
			}
			return exchange(ctx, action, op)
		}
	}
	p.Federation = f
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return pair() },
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.VerifiedChains) == 0 || len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("unverified peer")
			}
			return cs.PeerCertificates[0].VerifyHostname(peer)
		}}
	return &http.Server{Addr: ":9443", Handler: p.peerHandler(), TLSConfig: cfg, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 45 * time.Second}, nil
}

func validOperation(action string) bool {
	switch action {
	case "bridges", "catalog", "detail", "preview", "publish", "submit", "review", "bindings", "bind":
		return true
	}
	return false
}
func (p *Platform) peerHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action, ok := strings.CutPrefix(r.URL.Path, peerPath)
		if r.Method != http.MethodPost || !ok || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if action == "exports" {
			obj, snapshot, err := p.bridgeRecord(r.Context(), "export")
			if err != nil || obj == nil || snapshot.Recipient != p.Federation.Remote.Cluster || !p.now().Before(snapshot.Issued.Add(bridgeLease)) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(snapshot)
			return
		}
		if p.Federation.Console || !validOperation(action) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var op Operation
		if err := workload.Decode(http.MaxBytesReader(w, r.Body, 64<<10), &op); err != nil || op.Namespace != p.Namespace || op.Cluster != p.Cluster || strings.TrimSpace(op.Actor) == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err := p.Operate(r.Context(), action, op)
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
}
