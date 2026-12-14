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
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
)

// Query the target server instead of inferring compatibility from the
// kubectl client. The checks below require no cluster writes.
func checkServer(ctx context.Context, cfg *rest.Config, w io.Writer, o Options) error {
	d, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return err
	}
	var server version.Info
	data, err := d.RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return fmt.Errorf("query Kubernetes version: %w", err)
	}
	if json.Unmarshal(data, &server) != nil || !strings.HasPrefix(server.GitVersion, "v") {
		return fmt.Errorf("missing Kubernetes server version")
	}
	fmt.Fprintf(w, "Kubernetes %s  Dubbo %s  application namespace %s  source %s\n", server.GitVersion, Release, o.Apps, o.Source)
	apis := []string{"apps/v1", "apiextensions.k8s.io/v1", "admissionregistration.k8s.io/v1", "authentication.k8s.io/v1", "authorization.k8s.io/v1", "coordination.k8s.io/v1", "discovery.k8s.io/v1", "networking.k8s.io/v1", "rbac.authorization.k8s.io/v1"}
	if o.Replicas >= 2 {
		apis = append(apis, "policy/v1")
	}
	if o.Istio.Mode == "existing" {
		apis = append(apis, "networking.istio.io/v1", "security.istio.io/v1")
	}
	for _, api := range apis {
		if err = d.RESTClient().Get().AbsPath("/apis/" + api).Do(ctx).Error(); err != nil {
			return fmt.Errorf("required API %s unavailable: %w", api, err)
		}
	}
	return nil
}

func (m manager) checkIngress(ctx context.Context, o Options) error {
	driver, err := m.get(ctx, resourceID{"networking.k8s.io/v1", "IngressClass", "", o.Console.IngressClass})
	if err != nil {
		return err
	}
	if driver == nil || driver.GetDeletionTimestamp() != nil {
		return fmt.Errorf("missing IngressClass %s", o.Console.IngressClass)
	}
	secret, err := m.get(ctx, resourceID{"v1", "Secret", o.Namespace, o.Console.TLSSecret})
	if err != nil {
		return err
	}
	if secret == nil || secret.GetDeletionTimestamp() != nil || secret.GetLabels()[Owner] != "" || secret.Object["type"] != "kubernetes.io/tls" {
		return fmt.Errorf("expected external TLS Secret %s/%s", o.Namespace, o.Console.TLSSecret)
	}
	decode := func(key string) []byte {
		value, _, _ := unstructured.NestedString(secret.Object, "data", key)
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil
		}
		return raw
	}
	pair, err := tls.X509KeyPair(decode("tls.crt"), decode("tls.key"))
	if err != nil {
		return fmt.Errorf("invalid console certificate or key")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.VerifyHostname(o.Console.Host) != nil || time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
		return fmt.Errorf("console certificate not valid for %s", o.Console.Host)
	}
	return nil
}
