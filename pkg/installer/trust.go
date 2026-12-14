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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type keyPair struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func (k keyPair) issue(name string, ca bool) (keyPair, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return keyPair{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return keyPair{}, err
	}
	now := time.Now()
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-time.Minute * 10), NotAfter: now.AddDate(1, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, IsCA: ca, BasicConstraintsValid: true}
	if ca {
		tpl.KeyUsage |= x509.KeyUsageCertSign | x509.KeyUsageCRLSign
		tpl.NotAfter = now.AddDate(3, 0, 0)
		tpl.MaxPathLenZero = true
	} else {
		tpl.DNSNames = []string{name}
		tpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
		if strings.HasSuffix(name, ".svc") {
			tpl.DNSNames = append(tpl.DNSNames, name+".cluster.local")
			tpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}
	}
	if k.cert == nil {
		if !ca {
			return keyPair{}, fmt.Errorf("no signing authority")
		}
		tpl.MaxPathLenZero = false
		tpl.MaxPathLen = 1
		tpl.NotAfter = now.AddDate(10, 0, 0)
		k = keyPair{tpl, key}
	}
	if tpl.NotAfter.After(k.cert.NotAfter) {
		return keyPair{}, fmt.Errorf("issuer renewal required")
	}
	raw, err := x509.CreateCertificate(rand.Reader, tpl, k.cert, &key.PublicKey, k.key)
	if err != nil {
		return keyPair{}, err
	}
	cert, err := x509.ParseCertificate(raw)
	return keyPair{cert, key}, err
}
func (k keyPair) certificate() string { return encodedPEM("CERTIFICATE", k.cert.Raw) }
func (k keyPair) private() (string, error) {
	data, err := x509.MarshalPKCS8PrivateKey(k.key)
	if err != nil {
		return "", err
	}
	return encodedPEM("PRIVATE KEY", data), nil
}
func encodedPEM(kind string, data []byte) string {
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}))
}
func decodePEM(data string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, fmt.Errorf("invalid encoded credential")
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("invalid PEM credential")
	}
	return block.Bytes, nil
}
func readPair(obj *unstructured.Unstructured, certName, keyName string) (keyPair, error) {
	read := func(k string) ([]byte, error) {
		value, _, _ := unstructured.NestedString(obj.Object, "data", k)
		return decodePEM(value)
	}
	raw, err := read(certName)
	if err != nil {
		return keyPair{}, err
	}
	cert, err := x509.ParseCertificate(raw)
	if err != nil {
		return keyPair{}, err
	}
	raw, err = read(keyName)
	if err != nil {
		return keyPair{}, err
	}
	key, err := x509.ParsePKCS8PrivateKey(raw)
	if err != nil {
		return keyPair{}, err
	}
	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok || !ec.PublicKey.Equal(cert.PublicKey) {
		return keyPair{}, fmt.Errorf("mismatched installation credentials")
	}
	return keyPair{cert, ec}, nil
}

// The two installation roots are distinct. They are never mounted in a Pod.
// Issued workload intermediates are unique to each Istiod. Controllers receive
// only their own management certificate and the public management root.
type trust struct {
	mesh, management keyPair
}

func (m manager) roots(ctx context.Context, o Options) (trust, *unstructured.Unstructured, error) {
	var result trust
	r := resourceID{"v1", "Secret", o.Namespace, "dubbo-federation-issuer"}
	obj, err := m.owned(ctx, r)
	if err != nil {
		return result, nil, err
	}
	if obj != nil {
		result.management, err = readPair(obj, "management.crt", "management.key")
		if err != nil {
			return result, nil, err
		}
		if o.Istio.ExistingCACerts {
			if _, found, _ := unstructured.NestedFieldNoCopy(obj.Object, "data", "mesh.key"); found || !validRoot(result.management, "management", time.Now()) {
				return result, nil, fmt.Errorf("unexpected or invalid management trust anchor")
			}
			return result, obj, nil
		}
		result.mesh, err = readPair(obj, "mesh.crt", "mesh.key")
		if err != nil {
			return result, nil, err
		}
		if result.mesh.key.PublicKey.Equal(result.management.cert.PublicKey) {
			return result, nil, fmt.Errorf("mesh and management trust anchors must be distinct")
		}
		for name, root := range map[string]keyPair{"mesh": result.mesh, "management": result.management} {
			if !validRoot(root, name, time.Now()) {
				return result, nil, fmt.Errorf("invalid or expiring %s trust anchor, restore or rotate it", name)
			}
		}
		return result, obj, nil
	}
	obj = r.object()
	mark(obj, o, "installer")
	obj.Object["type"] = "Opaque"
	data := map[string]string{}
	for name, pair := range map[string]*keyPair{"mesh": &result.mesh, "management": &result.management} {
		if name == "mesh" && o.Istio.ExistingCACerts {
			continue
		}
		*pair, err = keyPair{}.issue("dubbo-"+name+"-root", true)
		if err != nil {
			return result, nil, err
		}
		data[name+".crt"] = pair.certificate()
		data[name+".key"], err = pair.private()
		if err != nil {
			return result, nil, err
		}
	}
	err = unstructured.SetNestedStringMap(obj.Object, data, "data")
	return result, obj, err
}
func (m manager) siteCredentials(ctx context.Context, o Options, roots trust) (Secrets, error) {
	return m.siteCredentialsAt(ctx, o, roots, time.Now())
}

func validRoot(root keyPair, name string, now time.Time) bool {
	years := 1
	if name == "mesh" {
		years = 3
	}
	return root.cert.IsCA && root.cert.Subject.CommonName == "dubbo-"+name+"-root" &&
		root.cert.CheckSignatureFrom(root.cert) == nil && !now.Before(root.cert.NotBefore) &&
		now.AddDate(years, 0, 0).Before(root.cert.NotAfter)
}

func (m manager) siteCredentialsAt(ctx context.Context, o Options, roots trust, now time.Time) (Secrets, error) {
	s, err := m.credentials(ctx, o)
	if err != nil {
		return s, err
	}
	get := func(issuer keyPair, name string, r resourceID, ca bool, cert, key string) (keyPair, error) {
		obj, err := m.owned(ctx, r)
		if err != nil {
			return keyPair{}, err
		}
		if obj != nil {
			pair, err := readPair(obj, cert, key)
			if err != nil {
				return keyPair{}, err
			}
			if pair.cert.CheckSignatureFrom(issuer.cert) != nil || pair.cert.Subject.CommonName != name || pair.cert.IsCA != ca ||
				now.Before(pair.cert.NotBefore) || (!ca && pair.cert.VerifyHostname(name) != nil) {
				return keyPair{}, fmt.Errorf("unexpected trust or identity for %s", r)
			}
			if !renewalDue(pair.cert, now) {
				return pair, nil
			}
		}
		return issuer.issue(name, ca)
	}
	if o.Istio.Mode == "managed" && !o.Istio.ExistingCACerts {
		intermediate, err := get(roots.mesh, "istio-"+o.Cluster, resourceID{"v1", "Secret", o.Istio.Namespace, "cacerts"}, true, "ca-cert.pem", "ca-key.pem")
		if err != nil {
			return s, err
		}
		s.Root = roots.mesh.certificate()
		s.Intermediate = intermediate.certificate()
		s.IntermediateKey, err = intermediate.private()
		if err != nil {
			return s, err
		}
	}
	peer, err := get(roots.management, o.Cluster+".controller.dubbo.mesh", resourceID{"v1", "Secret", o.Namespace, "dubbo-federation"}, false, "tls.crt", "tls.key")
	if err != nil {
		return s, err
	}
	s.PeerCA = roots.management.certificate()
	s.PeerCert = peer.certificate()
	s.PeerKey, err = peer.private()
	return s, err
}

// The signing key lives in an installer-only Secret. Only the leaf and public
// trust anchor are mounted, so a routine renewal does not change SDK trust.
func (m manager) controllerCredentials(ctx context.Context, o Options, now time.Time) (Secrets, error) {
	s, err := generateSecrets(o)
	if err != nil {
		return s, err
	}
	root, err := m.owned(ctx, resourceID{"v1", "Secret", o.Namespace, "dubbo-workload-issuer"})
	if err != nil {
		return s, err
	}
	live, err := m.owned(ctx, resourceID{"v1", "Secret", o.Namespace, "dubbo-controller-tls"})
	if err != nil {
		return s, err
	}
	if root == nil {
		if live != nil {
			return s, fmt.Errorf("restore the workload issuer before updating the controller certificate")
		}
		return s, nil
	}
	issuer, err := readPair(root, "ca.crt", "ca.key")
	if err != nil || !issuer.cert.IsCA || issuer.cert.CheckSignatureFrom(issuer.cert) != nil || now.Before(issuer.cert.NotBefore) || now.AddDate(1, 0, 0).After(issuer.cert.NotAfter) {
		return s, fmt.Errorf("invalid or expiring workload CA, restore or rotate the trust anchor")
	}
	s.CA = issuer.certificate()
	s.IssuerKey, err = issuer.private()
	if err != nil {
		return s, err
	}
	if live != nil {
		pair, err := readPair(live, "tls.crt", "tls.key")
		ca, _, _ := unstructured.NestedString(live.Object, "data", "ca.crt")
		if err != nil || ca != s.CA || pair.cert.IsCA || pair.cert.CheckSignatureFrom(issuer.cert) != nil || pair.cert.VerifyHostname("dubbo-controller."+o.Namespace+".svc") != nil || now.Before(pair.cert.NotBefore) {
			return s, fmt.Errorf("unexpected controller trust or serving identity")
		}
		if now.AddDate(0, 0, 30).Before(pair.cert.NotAfter) {
			s.Cert = pair.certificate()
			s.Key, err = pair.private()
			return s, err
		}
	}
	err = s.issueController(o, issuer)
	return s, err
}

func renewalDue(cert *x509.Certificate, now time.Time) bool {
	days := 30
	if cert.IsCA {
		days = 60
	}
	return !now.AddDate(0, 0, days).Before(cert.NotAfter)
}

func certificateStatus(obj *unstructured.Unstructured, now time.Time) string {
	var pairs [][2]string
	switch obj.GetName() {
	case "dubbo-controller-tls", "dubbo-federation":
		pairs = [][2]string{{"tls.crt", "tls.key"}}
	case "cacerts":
		pairs = [][2]string{{"ca-cert.pem", "ca-key.pem"}}
	case "dubbo-workload-issuer":
		pairs = [][2]string{{"ca.crt", "ca.key"}}
	case "dubbo-federation-issuer":
		pairs = [][2]string{{"management.crt", "management.key"}}
		if _, ok, _ := unstructured.NestedFieldNoCopy(obj.Object, "data", "mesh.crt"); ok {
			pairs = append(pairs, [2]string{"mesh.crt", "mesh.key"})
		}
	}
	status := "Ready"
	for _, names := range pairs {
		pair, err := readPair(obj, names[0], names[1])
		if err != nil || now.Before(pair.cert.NotBefore) || !now.Before(pair.cert.NotAfter) || pair.cert.IsCA != (names[0] != "tls.crt") {
			return "InvalidCertificate"
		}
		if strings.HasSuffix(obj.GetName(), "-issuer") {
			if pair.cert.CheckSignatureFrom(pair.cert) != nil {
				return "InvalidCertificate"
			}
			years := 1
			if names[0] == "mesh.crt" {
				years = 3
			}
			if !now.AddDate(years, 0, 60).Before(pair.cert.NotAfter) {
				status = "TrustAnchorRotationDue"
			}
		} else if renewalDue(pair.cert, now) {
			status = "CertificateRenewalDue"
		}
	}
	return status
}
