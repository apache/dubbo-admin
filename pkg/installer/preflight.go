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
	"fmt"
	"reflect"
	"slices"
	"strings"

	admission "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"
)

// A digest alone only describes the last write. Check the fields in the
// current manifest, allowing server-populated fields to coexist with them.
func containsDesired(live, desired any) bool {
	switch next := desired.(type) {
	case map[string]any:
		current, ok := live.(map[string]any)
		if !ok {
			return false
		}
		for key, want := range next {
			got, found := current[key]
			if !found && want == nil {
				continue
			}
			if !found || !containsDesired(got, want) {
				return false
			}
		}
		return true
	case []any:
		current, ok := live.([]any)
		if !ok || len(current) != len(next) {
			return false
		}
		for i, want := range next {
			if !containsDesired(current[i], want) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(live, desired)
	}
}

// Review the actual resource types, including the temporary verification
// workloads and console tunnel. A review grants no permission itself.
func (m manager) permissions(ctx context.Context, next installation, objects []*unstructured.Unstructured) error {
	o := next.Current
	type access struct{ namespace, group, resource, verb string }
	seen := map[access]bool{}
	var required []access
	need := func(ns, group, resource, verbs string) {
		for _, verb := range strings.Fields(verbs) {
			item := access{ns, group, resource, verb}
			if !seen[item] {
				seen[item] = true
				required = append(required, item)
			}
		}
	}
	for _, obj := range objects {
		id := identify(obj)
		gvr := id.resource()
		verbs := "get patch create"
		if id.Kind == "Namespace" {
			verbs = "get create update"
		}
		need(id.Namespace, gvr.Group, gvr.Resource, verbs)
	}
	for _, id := range next.obsoleteResources() {
		need(id.Namespace, id.resource().Group, id.resource().Resource, "get delete")
	}
	need(o.Namespace, "", "configmaps", "get create update")
	need(o.Apps, "apps", "deployments", "create get delete")
	need(o.Apps, "", "services", "get delete")
	need(o.Apps, "platform.dubbo.apache.org", "dubboworkloads", "list")
	if o.Federation == nil || o.Federation.Link.Console {
		need(o.Namespace, "", "pods", "list")
		need(o.Namespace, "apps", "replicasets", "get")
		need(o.Namespace, "", "pods/portforward", "create")
	}
	if o.Federation != nil {
		need(o.Apps, "", "configmaps", "get create delete")
		need(o.Apps, "platform.dubbo.apache.org", "dubboexchanges", "get")
	}
	review := resourceID{"authorization.k8s.io/v1", "SelfSubjectAccessReview", "", ""}
	for _, a := range required {
		resource, sub, _ := strings.Cut(a.resource, "/")
		obj := review.object()
		obj.Object["spec"] = map[string]any{"resourceAttributes": map[string]any{"namespace": a.namespace, "group": a.group, "resource": resource, "subresource": sub, "verb": a.verb}}
		result, err := m.api(review).Create(ctx, obj, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("review installation access: %w", err)
		}
		ok, _, _ := unstructured.NestedBool(result.Object, "status", "allowed")
		if !ok {
			return fmt.Errorf("installation requires %s on %s/%s in scope %q", a.verb, a.group, a.resource, a.namespace)
		}
	}
	return nil
}

func (m manager) checkInjector(ctx context.Context, o Options, pilot string) error {
	name := "istio-sidecar-injector" + strings.TrimPrefix(pilot, "istiod")
	cm, err := m.get(ctx, resourceID{"v1", "ConfigMap", o.Istio.Namespace, name})
	if err != nil {
		return err
	}
	if cm == nil || cm.GetDeletionTimestamp() != nil {
		return fmt.Errorf("missing Istio injector configuration %s", name)
	}
	data, _, _ := unstructured.NestedString(cm.Object, "data", "config")
	var config struct{ Templates map[string]string }
	if yaml.Unmarshal([]byte(data), &config) != nil ||
		!strings.Contains(config.Templates["grpc-agent"], "GRPC_XDS_BOOTSTRAP") ||
		!strings.Contains(config.Templates["grpc-agent"], "/etc/istio/proxy/grpc-bootstrap.json") ||
		(o.Federation != nil && config.Templates["gateway"] == "") {
		return fmt.Errorf("injector %s lacks required grpc-agent bootstrap or gateway template", name)
	}

	obj, err := m.get(ctx, resourceID{"admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration", "", name})
	if err != nil {
		return err
	}
	var hooks admission.MutatingWebhookConfiguration
	if obj == nil || obj.GetDeletionTimestamp() != nil || runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &hooks) != nil {
		return fmt.Errorf("missing or invalid injector webhook %s", name)
	}
	ns := labels.Set{"kubernetes.io/metadata.name": o.Apps, "dubbo.apache.org/enroll": o.Namespace}
	if o.Istio.Revision != "" {
		ns["istio.io/rev"] = o.Istio.Revision
	} else {
		ns["istio-injection"] = "enabled"
	}
	if o.ExistingNamespaces {
		live, err := m.get(ctx, resourceID{"v1", "Namespace", "", o.Apps})
		if err != nil {
			return err
		}
		if live == nil {
			return fmt.Errorf("missing application namespace")
		}
		ns = live.GetLabels()
	}
	for _, hook := range hooks.Webhooks {
		svc := hook.ClientConfig.Service
		if svc == nil || svc.Name != pilot || svc.Namespace != o.Istio.Namespace || len(hook.ClientConfig.CABundle) == 0 {
			continue
		}
		matches := func(sel *metav1.LabelSelector, set labels.Set) bool {
			if sel == nil {
				return true
			}
			match, err := metav1.LabelSelectorAsSelector(sel)
			return err == nil && match.Matches(set)
		}
		if !matches(hook.NamespaceSelector, ns) || !matches(hook.ObjectSelector, labels.Set{"sidecar.istio.io/inject": "true", "dubbo.apache.org/managed": "true"}) {
			continue
		}
		for _, rule := range hook.Rules {
			if (slices.Contains(rule.Operations, admission.Create) || slices.Contains(rule.Operations, admission.OperationAll)) &&
				(slices.Contains(rule.Resources, "pods") || slices.Contains(rule.Resources, "*")) &&
				(slices.Contains(rule.APIGroups, "") || slices.Contains(rule.APIGroups, "*")) &&
				(slices.Contains(rule.APIVersions, "v1") || slices.Contains(rule.APIVersions, "*")) {
				return nil
			}
		}
	}
	return fmt.Errorf("no trusted Istio Pod injector for %s in namespace %s", pilot, o.Apps)
}
