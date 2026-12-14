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

package istio

import (
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Compile produces a deterministic, cluster-scoped configuration preview. It
// does not fetch registry state, verify Pod ownership, persist bindings, or apply
// resources. Those belong to source resolvers and the publishing reconciler.
func Compile(binding Binding) (*Preview, error) {
	if err := validateBinding(binding); err != nil {
		return nil, err
	}
	hostname := binding.Name + "." + binding.Namespace + ".svc.cluster.local"
	preview := &Preview{Hostname: hostname}
	add := func(kind string, spec map[string]any) {
		object := map[string]any{
			"apiVersion": "networking.istio.io/v1", "kind": kind, "spec": spec,
			"metadata": map[string]any{
				"name": "dubbo-" + binding.Name, "namespace": binding.Namespace,
				"labels": map[string]any{"app.kubernetes.io/managed-by": "dubbo-admin"},
			},
		}
		preview.Plans = append(preview.Plans, ResourcePlan{
			ClusterID: binding.Source.ClusterID, Operation: "apply",
			Resource: unstructured.Unstructured{Object: object},
		})
	}
	// Istiod already watches native Services and EndpointSlices. Publish only
	// local policies for them. Remote access uses a separate gateway import.
	if RegistryFor(binding.Source.Type) != "" {
		var endpoints []any
		ordered := slices.Clone(binding.Source.endpoints())
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].Address == ordered[j].Address {
				return ordered[i].Port < ordered[j].Port
			}
			return ordered[i].Address < ordered[j].Address
		})
		for _, ep := range ordered {
			if !ep.Ready {
				continue
			}
			endpoints = append(endpoints, map[string]any{
				"address": ep.Address, "network": binding.Source.Network,
				"ports":  map[string]any{"grpc-triple": int64(ep.Port)},
				"labels": stringMap(ep.Labels),
			})
		}
		if endpoints == nil {
			endpoints = []any{}
		}
		add("ServiceEntry", map[string]any{
			"hosts": []any{hostname}, "location": "MESH_INTERNAL", "resolution": "STATIC",
			"ports":     []any{map[string]any{"name": "grpc-triple", "number": int64(binding.ServicePort), "protocol": "GRPC"}},
			"endpoints": endpoints, "subjectAltNames": stringList(binding.ServerIdentity),
			"exportTo": []any{"."},
		})
	}
	trafficPolicy := map[string]any{"tls": map[string]any{
		"mode": "ISTIO_MUTUAL", "subjectAltNames": stringList(binding.ServerIdentity),
	}}
	if binding.Policy.MaxRequests > 0 {
		trafficPolicy["connectionPool"] = map[string]any{"http": map[string]any{"http2MaxRequests": int64(binding.Policy.MaxRequests)}}
	}
	trafficPolicy["port"] = map[string]any{"number": int64(binding.ServicePort)}
	destinationRule := map[string]any{"host": hostname,
		"trafficPolicy": map[string]any{"portLevelSettings": []any{trafficPolicy}}, "exportTo": []any{"."}}
	var routes, subsets []any
	orderedSubsets := append([]Subset(nil), binding.Policy.Subsets...)
	sort.Slice(orderedSubsets, func(i, j int) bool { return orderedSubsets[i].Name < orderedSubsets[j].Name })
	for _, subset := range orderedSubsets {
		subsets = append(subsets, map[string]any{"name": subset.Name, "labels": stringMap(subset.Labels)})
		routes = append(routes, map[string]any{
			"destination": map[string]any{"host": hostname, "subset": subset.Name, "port": map[string]any{"number": int64(binding.ServicePort)}},
			"weight":      int64(subset.Weight),
		})
	}
	if len(subsets) > 0 {
		destinationRule["subsets"] = subsets
	}
	if len(routes) == 0 {
		routes = []any{map[string]any{"destination": map[string]any{"host": hostname, "port": map[string]any{"number": int64(binding.ServicePort)}}}}
	}
	add("DestinationRule", destinationRule)
	httpRule := map[string]any{"route": routes,
		"match": []any{map[string]any{"port": int64(binding.ServicePort)}}}
	if binding.RouteName != "" {
		httpRule["name"] = binding.RouteName
	}
	if binding.Policy.TimeoutMillis > 0 {
		httpRule["timeout"] = (time.Duration(binding.Policy.TimeoutMillis) * time.Millisecond).String()
	}
	add("VirtualService", map[string]any{
		"hosts": []any{hostname}, "gateways": []any{"mesh"}, "http": []any{httpRule}, "exportTo": []any{"."},
	})
	return preview, nil
}

func (s Source) endpoints() []Endpoint {
	if s.Dual != nil {
		return s.Dual.Endpoints
	}
	return s.Registry().Endpoints
}

func validateBinding(b Binding) error {
	if len(validation.IsDNS1035Label(b.Name)) != 0 || len(validation.IsDNS1123Label(b.Namespace)) != 0 {
		return fmt.Errorf("name and namespace must be valid Kubernetes service and namespace names")
	}
	if b.ServicePort == 0 || b.ServicePort > 65535 {
		return fmt.Errorf("servicePort must be between 1 and 65535")
	}
	if b.DataPlane != DataPlaneXDS {
		return fmt.Errorf("this compiler requires dataPlane %q", DataPlaneXDS)
	}
	if strings.TrimSpace(b.Source.ClusterID) == "" || b.Source.ClusterID != strings.TrimSpace(b.Source.ClusterID) ||
		strings.TrimSpace(b.Source.Network) == "" || b.Source.Network != strings.TrimSpace(b.Source.Network) {
		return fmt.Errorf("source clusterId and network are required")
	}
	switch b.Source.Type {
	case SourceDual, SourceNacos, SourceZooKeeper, SourceDualZooKeeper:
		if IsDual(b.Source.Type) {
			dual := b.Source.Dual
			if dual == nil || b.Source.Nacos != nil || b.Source.ZooKeeper != nil || b.Source.Kubernetes != nil || (dual.Authority != SourceKubernetes && dual.Authority != RegistryFor(b.Source.Type) && dual.Authority != "union") {
				return fmt.Errorf("dual registration requires an explicit endpoint authority")
			}
		} else if reg := b.Source.Registry(); b.Source.Dual != nil || reg == nil || b.Source.Nacos != nil && b.Source.ZooKeeper != nil || b.Source.Kubernetes != nil || reg.DiscoveryID == "" || reg.ServiceName == "" {
			return fmt.Errorf("registry source requires discoveryId and serviceName and cannot include another source")
		}
		seen := map[string]bool{}
		for _, ep := range b.Source.endpoints() {
			ip, err := netip.ParseAddr(ep.Address)
			if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLoopback() || ep.Port == 0 || ep.Port > 65535 {
				return fmt.Errorf("registry endpoints require a Pod IP and port between 1 and 65535")
			}
			key := fmt.Sprintf("%s:%d", ip.Unmap().String(), ep.Port)
			if seen[key] {
				return fmt.Errorf("duplicate registry endpoint %s", key)
			}
			seen[key] = true
			if err := validateLabels(ep.Labels); err != nil {
				return err
			}
			if ep.Ready && ep.Labels["security.istio.io/tlsMode"] != "istio" {
				return fmt.Errorf("ready registry endpoints must explicitly declare native mTLS with security.istio.io/tlsMode=istio")
			}
		}
	case SourceKubernetes:
		if b.Source.Dual != nil || b.Source.Kubernetes == nil || b.Source.Nacos != nil || b.Source.ZooKeeper != nil || b.Source.Kubernetes.ServiceName != b.Name {
			return fmt.Errorf("Kubernetes source must refer to the binding's native Service name")
		}
	default:
		return fmt.Errorf("unsupported discovery source %q", b.Source.Type)
	}
	if len(b.ServerIdentity) == 0 {
		return fmt.Errorf("serverIdentities must contain verified workload SPIFFE identities")
	}
	for _, identity := range b.ServerIdentity {
		u, err := url.Parse(identity)
		if err != nil || u.Scheme != "spiffe" || u.Host == "" || u.Hostname() != u.Host || u.Opaque != "" ||
			u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("invalid workload SPIFFE identity %q", identity)
		}
		parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "ns" || parts[1] != b.Namespace || parts[2] != "sa" || len(validation.IsDNS1123Subdomain(parts[3])) != 0 {
			return fmt.Errorf("server identity must name a service account in namespace %s", b.Namespace)
		}
	}
	if b.Policy.TimeoutMillis < 0 || b.Policy.TimeoutMillis > int64((24*time.Hour)/time.Millisecond) || b.Policy.MaxRequests < 0 {
		return fmt.Errorf("timeoutMillis must be between 0 and 86400000 and maxRequests cannot be negative")
	}
	seenSubsets := map[string]bool{}
	var weight int64
	for _, subset := range b.Policy.Subsets {
		if len(validation.IsDNS1123Label(subset.Name)) != 0 || seenSubsets[subset.Name] || len(subset.Labels) == 0 || subset.Weight < 0 || subset.Weight > 100 {
			return fmt.Errorf("subsets require unique DNS names, labels, and weights between 0 and 100")
		}
		if err := validateLabels(subset.Labels); err != nil {
			return err
		}
		seenSubsets[subset.Name] = true
		weight += int64(subset.Weight)
	}
	if len(b.Policy.Subsets) > 0 && weight != 100 {
		return fmt.Errorf("subset weights must total 100")
	}
	return nil
}

func validateLabels(labels map[string]string) error {
	for key, value := range labels {
		if len(validation.IsQualifiedName(key)) != 0 || len(validation.IsValidLabelValue(value)) != 0 {
			return fmt.Errorf("invalid Kubernetes label %q=%q", key, value)
		}
	}
	return nil
}

func stringMap(values map[string]string) map[string]any {
	out := make(map[string]any, len(values))
	for k, v := range values {
		out[k] = v
	}
	return out
}

func stringList(values []string) []any {
	ordered := append([]string(nil), values...)
	sort.Strings(ordered)
	out := make([]any, len(ordered))
	for i, value := range ordered {
		out[i] = value
	}
	return out
}
