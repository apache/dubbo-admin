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
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"text/template"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/apache/dubbo-admin/charts"
)

//go:embed namespaces.yaml.tmpl
var namespaces string

//go:embed federation.yaml.tmpl
var federation string

type Secrets struct {
	Access                                                                                  *consoleAccess
	AccessVersion                                                                           string
	PeerCert, PeerKey, PeerCA, Root, Intermediate, IntermediateKey                          string
	CA, IssuerKey, Cert, Key, Password, Session, NacosToken, NacosIdentity, GrafanaPassword string
}

func secretValue() (string, error) {
	data := make([]byte, 36)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func generateSecrets(o Options) (Secrets, error) {
	var s Secrets
	for _, v := range []*string{&s.Password, &s.Session, &s.NacosToken, &s.NacosIdentity, &s.GrafanaPassword} {
		value, err := secretValue()
		if err != nil {
			return s, err
		}
		*v = value
	}
	s.NacosToken = strings.NewReplacer("-", "+", "_", "/").Replace(s.NacosToken)
	root, err := keyPair{}.issue("dubbo-workload-ca", true)
	if err != nil {
		return s, err
	}
	s.CA = root.certificate()
	s.IssuerKey, err = root.private()
	if err != nil {
		return s, err
	}
	err = s.issueController(o, root)
	return s, err
}

func (s *Secrets) issueController(o Options, issuer keyPair) error {
	leaf, err := issuer.issue("dubbo-controller."+o.Namespace+".svc", false)
	if err != nil {
		return err
	}
	s.Cert = leaf.certificate()
	s.Key, err = leaf.private()
	return err
}

func clusterScoped(kind string) bool {
	switch kind {
	case "Namespace", "ClusterRole", "ClusterRoleBinding", "CustomResourceDefinition", "ValidatingWebhookConfiguration", "MutatingWebhookConfiguration":
		return true
	default:
		return false
	}
}

func mark(obj *unstructured.Unstructured, o Options, component string) {
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[Owner] = o.Namespace
	labels[Component] = component
	labels[VersionLabel] = Release
	obj.SetLabels(labels)
}

func priority(obj *unstructured.Unstructured) int {
	if obj.GetKind() == "Ingress" || obj.GetKind() == "Deployment" && obj.GetName() == "dubbo-eastwest" {
		return 8
	}
	if obj.GetKind() == "Namespace" {
		return 0
	}
	if obj.GetKind() == "Secret" && (obj.GetName() == "cacerts" || obj.GetName() == "dubbo-federation-issuer") {
		return 2
	}
	if obj.GetKind() == "CustomResourceDefinition" {
		return 1
	}
	component := obj.GetLabels()[Component]
	switch component {
	case "base":
		return 2
	case "istiod":
		return 3
	}
	switch obj.GetKind() {
	case "ServiceAccount", "Secret", "ConfigMap":
		return 4
	case "Role", "RoleBinding", "ClusterRole", "ClusterRoleBinding", "PeerAuthentication", "Service", "NetworkPolicy":
		return 5
	case "Deployment":
		return 6
	case "MutatingWebhookConfiguration":
		return 7
	}
	return 5
}

func Render(ctx context.Context, o Options, s Secrets) ([]*unstructured.Unstructured, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	objects, err := renderIstio(ctx, o)
	if err != nil {
		return nil, err
	}
	// Renewing a signing intermediate must trigger a rollout even when the
	// image and chart have not changed. Use only the public certificate.
	if s.Intermediate != "" && o.Istio.Mode == "managed" {
		for _, obj := range objects {
			if obj.GetKind() == "Deployment" && obj.GetLabels()[Component] == "istiod" {
				if err := unstructured.SetNestedField(obj.Object, fmt.Sprintf("%x", sha256.Sum256([]byte(s.Intermediate))),
					"spec", "template", "metadata", "annotations", "platform.dubbo.apache.org/issuer"); err != nil {
					return nil, err
				}
			}
		}
	}
	funcs := template.FuncMap{
		"toJson":    func(value any) string { raw, _ := json.Marshal(value); return string(raw) },
		"sha256sum": func(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) },
		"host":      func(value string) string { h, _, _ := net.SplitHostPort(value); return h },
		"port":      func(value string) string { _, port, _ := net.SplitHostPort(value); return port },
		"quote":     func(value string) string { data, _ := json.Marshal(value); return string(data) },
		"base64":    func(value string) string { return base64.StdEncoding.EncodeToString([]byte(value)) },
	}
	tpl, err := template.New("platform").Funcs(funcs).Option("missingkey=error").Parse(namespaces + charts.CRDs + charts.Addons + charts.Platform + federation)
	if err != nil {
		return nil, err
	}
	buf := new(bytes.Buffer)
	backend, err := o.reportBackend()
	if err != nil {
		return nil, err
	}
	args := struct {
		ReportBackend string
		ReportSecret  string
		Options
		Secrets               Secrets
		Endpoint              string
		CredentialKeys        []string
		ControllerTLSRevision string
		MonitorNamespaces     []string
		Dashboards            map[string]string
	}{
		Options:       stored(o).resolved(),
		ReportBackend: backend, ReportSecret: o.MetadataCenter.Secret,
		MonitorNamespaces: []string{o.Namespace, o.Apps},
		Dashboards:        map[string]string{},
		Secrets:           s,
		Endpoint:          o.endpoint(),
		CredentialKeys:    []string{"NACOS_USERNAME", "NACOS_PASSWORD"},
	}
	if o.Grafana.Mode == "managed" {
		for kind, enabled := range map[string]bool{"metrics": o.Prometheus.Mode != "disabled", "traces": o.Jaeger.Mode != "disabled"} {
			if !enabled {
				continue
			}
			for _, dim := range []string{"application", "instance", "service"} {
				name := "dubbo-" + dim + "-" + kind + ".json"
				data, err := charts.Dashboards.ReadFile("dubbo-admin/files/dashboards/" + name)
				if err != nil {
					return nil, err
				}
				args.Dashboards[name] = strings.TrimSpace(string(data))
			}
		}
	}
	if err := tpl.Execute(buf, args); err != nil {
		return nil, err
	}
	decoder := yaml.NewYAMLOrJSONDecoder(buf, 4096)
	for {
		obj := new(unstructured.Unstructured)
		err := decoder.Decode(obj)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("render Dubbo resources: %w", err)
		}
		if obj.GetKind() == "" {
			continue
		}
		if obj.GetKind() == "Secret" {
			plaintext, ok, err := unstructured.NestedStringMap(obj.Object, "stringData")
			if err != nil {
				return nil, err
			}
			if ok {
				data := map[string]string{}
				for k, v := range plaintext {
					data[k] = base64.StdEncoding.EncodeToString([]byte(v))
				}
				delete(obj.Object, "stringData")
				if err := unstructured.SetNestedStringMap(obj.Object, data, "data"); err != nil {
					return nil, err
				}
			}
		}
		if o.Federation != nil && !o.Federation.Link.Console && (obj.GetName() == "dubbo-admin" || obj.GetName() == "dubbo-admin-config") {
			continue
		}
		mark(obj, o, "dubbo")
		objects = append(objects, obj)
	}
	objects, err = availability(o, objects)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, obj := range objects {
		key := strings.Join([]string{obj.GetAPIVersion(), obj.GetKind(), obj.GetNamespace(), obj.GetName()}, "/")
		if obj.GetName() == "" || seen[key] || clusterScoped(obj.GetKind()) != (obj.GetNamespace() == "") {
			return nil, fmt.Errorf("invalid resource identity %s", key)
		}
		seen[key] = true
	}
	sort.SliceStable(objects, func(a, b int) bool { return priority(objects[a]) < priority(objects[b]) })
	return objects, nil
}

// Preserve the chart's own disruption budget. Spread replicas when the
// scheduler has multiple nodes, without excluding single-node installations.
func availability(o Options, objects []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
	if o.Replicas < 2 {
		return objects, nil
	}
	for _, d := range objects {
		if d.GetKind() != "Deployment" || d.GetName() == "dubbo-nacos" || isAddon(d.GetName()) {
			continue
		}
		selector, ok, err := unstructured.NestedMap(d.Object, "spec", "selector")
		if err != nil || !ok || len(selector) == 0 {
			return nil, fmt.Errorf("missing selector for %s", identify(d))
		}
		constraints := []any{map[string]any{"maxSkew": int64(1), "topologyKey": "kubernetes.io/hostname", "whenUnsatisfiable": "ScheduleAnyway", "labelSelector": selector}}
		if err := unstructured.SetNestedSlice(d.Object, constraints, "spec", "template", "spec", "topologySpreadConstraints"); err != nil {
			return nil, err
		}
		if d.GetLabels()[Component] != "dubbo" {
			continue
		}
		obj := resourceID{"policy/v1", "PodDisruptionBudget", d.GetNamespace(), d.GetName()}.object()
		mark(obj, o, "dubbo")
		obj.Object["spec"] = map[string]any{"maxUnavailable": int64(1), "selector": selector}
		objects = append(objects, obj)
	}
	return objects, nil
}

func isAddon(name string) bool {
	switch name {
	case "dubbo-zookeeper", "dubbo-prometheus", "dubbo-grafana", "dubbo-jaeger":
		return true
	}
	return false
}
