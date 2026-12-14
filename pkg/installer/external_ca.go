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
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Stock Istiod consumes the cacerts Secret in its own namespace. The installer
// validates that Secret in place. Only public certificate material leaves this function.
func (m manager) meshCertificates(ctx context.Context, o Options, now time.Time) (root, intermediate *x509.Certificate, err error) {
	id := resourceID{"v1", "Secret", o.Istio.Namespace, "cacerts"}
	obj, err := m.get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if obj == nil || obj.GetDeletionTimestamp() != nil || obj.GetLabels()[Owner] != "" {
		return nil, nil, fmt.Errorf("expected operator-managed %s", id)
	}
	read := func(name string) []byte {
		value, _, _ := unstructured.NestedString(obj.Object, "data", name)
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil
		}
		return raw
	}
	single := func(raw []byte) *x509.Certificate {
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) > 0 {
			return nil
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || cert.KeyUsage&x509.KeyUsageCertSign == 0 || renewalDue(cert, now) {
			return nil
		}
		return cert
	}
	root = single(read("root-cert.pem"))
	raw := read("ca-cert.pem")
	intermediate = single(raw)
	if root == nil || intermediate == nil || root.CheckSignatureFrom(root) != nil || root.Equal(intermediate) ||
		bytes.Equal(root.RawSubjectPublicKeyInfo, intermediate.RawSubjectPublicKeyInfo) || now.Before(root.NotBefore) {
		return nil, nil, fmt.Errorf("invalid or expiring external mesh CA in %s", id)
	}
	if _, err = tls.X509KeyPair(raw, read("ca-key.pem")); err != nil {
		return nil, nil, fmt.Errorf("invalid intermediate key pair in %s", id)
	}
	chain := read("cert-chain.pem")
	pool := x509.NewCertPool()
	signers := x509.NewCertPool()
	pool.AddCert(root)
	var list []*x509.Certificate
	for len(bytes.TrimSpace(chain)) > 0 {
		block, rest := pem.Decode(chain)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, nil, fmt.Errorf("invalid cert-chain.pem in %s", id)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || renewalDue(cert, now) {
			return nil, nil, fmt.Errorf("invalid signing chain in %s", id)
		}
		if len(list) == 0 && !intermediate.Equal(cert) || len(list) > 0 && list[len(list)-1].CheckSignatureFrom(cert) != nil {
			return nil, nil, fmt.Errorf("unexpected signing chain in %s", id)
		}
		list = append(list, cert)
		if len(list) > 1 && !root.Equal(cert) {
			signers.AddCert(cert)
		}
		chain = rest
	}
	chains, err := intermediate.Verify(x509.VerifyOptions{Roots: pool, Intermediates: signers, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	if err != nil || len(list) == 0 || len(chains) != 1 {
		return nil, nil, fmt.Errorf("cannot verify mesh trust chain in %s", id)
	}
	expected := chains[0]
	if !list[len(list)-1].Equal(root) {
		expected = expected[:len(expected)-1]
	}
	if len(list) != len(expected) {
		return nil, nil, fmt.Errorf("unexpected certificate count in %s", id)
	}
	for i, c := range list {
		if !expected[i].Equal(c) {
			return nil, nil, fmt.Errorf("invalid chain order in %s", id)
		}
	}
	return root, intermediate, nil
}

// Pin the root, not the issuer. A renewed intermediate must trigger a rollout.
// Persist fingerprints only. A new root needs a coordinated trust migration.
func (m manager) useExternalCA(ctx context.Context, next *installation, prior *installation, s *Secrets) error {
	if !next.Current.Istio.ExistingCACerts {
		return nil
	}
	root, issuer, err := m.meshCertificates(ctx, next.Current, time.Now())
	if err != nil {
		return err
	}
	next.MeshRoot = fmt.Sprintf("%x", sha256.Sum256(root.Raw))
	next.MeshIssuer = fmt.Sprintf("%x", sha256.Sum256(issuer.Raw))
	if prior != nil && prior.MeshRoot != next.MeshRoot {
		return fmt.Errorf("external mesh root changed, coordinated trust rotation required")
	}
	s.Intermediate = encodedPEM("CERTIFICATE", issuer.Raw)
	return nil
}

func checkSiteTrust(a, b installation, first, second string) error {
	if a.MeshRoot == "" || a.MeshRoot != b.MeshRoot {
		return fmt.Errorf("both Istiod sites must share the same external mesh root")
	}
	public := func(data string) ([]byte, error) {
		der, err := decodePEM(data)
		if err != nil {
			return nil, err
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, err
		}
		return cert.RawSubjectPublicKeyInfo, nil
	}
	x, err := public(first)
	if err != nil {
		return err
	}
	y, err := public(second)
	if err != nil {
		return err
	}
	if bytes.Equal(x, y) {
		return fmt.Errorf("use distinct intermediate signing keys for the two sites")
	}
	return nil
}
