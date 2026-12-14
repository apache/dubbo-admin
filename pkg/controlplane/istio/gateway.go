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
	"crypto/sha256"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

// GatewayImport is one consumer namespace's view of an exported Triple service.
// The resolver must validate pod UID, port, source membership and service account
// before declaring a provider. No remote pod addresses go into consumer resources.
type GatewayImport struct {
	RouteName                                    string
	Name, Consumer, Provider, Account, GatewayIP string
	ServicePort, GatewayPort                     uint32
	Providers                                    []GatewayProvider
	GatewaySelector                              map[string]string
	TimeoutMillis                                int64
	MaxRequests                                  int32
}

type GatewayProvider struct {
	UID, IP string
	Port    uint32
	Weight  int
}

type resource = map[string]any

// GatewayPlan keeps the two write targets explicit, even for identical namespaces.
type GatewayPlan struct {
	Provider []resource     `json:"provider"`
	Consumer []resource     `json:"consumer"`
	Routes   []GatewayRoute `json:"-"`
}

// CompileGateway preserves the flat list used by the single-cluster probe.
func CompileGateway(g GatewayImport) ([]map[string]any, error) {
	plan, err := CompileGatewayPlan(g)
	if err != nil {
		return nil, err
	}
	return append(plan.Provider, plan.Consumer...), nil
}

// CompileGatewayPlan uses a per-workload SNI for both metadata and business RPCs.
// A non-nil empty snapshot withdraws all endpoints. Missing data is an error.
func CompileGatewayPlan(g GatewayImport) (*GatewayPlan, error) {
	if g.Providers == nil {
		return nil, fmt.Errorf("missing provider snapshot")
	}
	selector := g.GatewaySelector
	if selector == nil {
		selector = map[string]string{"app": "bridge"}
	}
	if len(selector) == 0 || validateLabels(selector) != nil {
		return nil, fmt.Errorf("invalid gateway selector")
	}
	if err := validateGateway(g); err != nil {
		return nil, err
	}
	host := g.Host()
	var resources []resource
	add := func(ns, kind, name string, spec resource) {
		spec["exportTo"] = []string{"."}
		if kind == "Gateway" {
			delete(spec, "exportTo")
		}
		resources = append(resources, resource{"apiVersion": "networking.istio.io/v1", "kind": kind,
			"metadata": resource{"namespace": ns, "name": name}, "spec": spec})
	}
	gateway := "gw-" + g.Name
	add(g.Provider, "Gateway", gateway, resource{
		"selector": stringMap(selector),
		"servers": []resource{{"port": resource{"number": g.GatewayPort, "name": "tls-triple", "protocol": "TLS"},
			"hosts": []string{"./*." + host}, "tls": resource{"mode": "PASSTHROUGH"}}}})
	providers := append([]GatewayProvider(nil), g.Providers...)
	sort.Slice(providers, func(i, j int) bool { return providers[i].UID < providers[j].UID })
	projected := []GatewayRoute{}
	sum := 0
	seen := map[string]bool{}
	for _, p := range providers {
		if strings.TrimSpace(p.UID) == "" || seen[p.UID] || !validIP(p.IP) || p.IP == g.GatewayIP || p.Port < 1 || p.Port > 65535 || p.Weight < 1 || p.Weight > 100 {
			return nil, fmt.Errorf("invalid or duplicated gateway backend")
		}
		seen[p.UID] = true
		sum += p.Weight
		digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%s", host, g.ServicePort, p.UID)))
		subset := fmt.Sprintf("p%d-%x", p.Port, digest[:16])
		sni := subset + "." + host
		backend := subset + ".backend." + host
		add(g.Provider, "ServiceEntry", subset, resource{
			"hosts": []string{backend}, "resolution": "STATIC", "location": "MESH_INTERNAL",
			"ports":     []resource{{"number": p.Port, "name": "tcp-triple", "protocol": "TCP"}},
			"endpoints": []resource{{"address": p.IP}}})
		// The gateway must pass the original TLS record through, never originate a second TLS session.
		add(g.Provider, "DestinationRule", subset, resource{"host": backend,
			"workloadSelector": resource{"matchLabels": stringMap(selector)},
			"trafficPolicy":    resource{"tls": resource{"mode": "DISABLE"}}})
		add(g.Provider, "VirtualService", subset, resource{"hosts": []string{sni}, "gateways": []string{gateway},
			"tls": []resource{{"match": []resource{{"port": g.GatewayPort, "sniHosts": []string{sni}}},
				"route": []resource{{"destination": resource{"host": backend, "port": resource{"number": p.Port}}}}}}})
		projected = append(projected, GatewayRoute{Subset: subset, Weight: p.Weight})

	}
	if len(providers) > 0 && sum != 100 {
		return nil, fmt.Errorf("expected total weight 100, got %d", sum)
	}
	consumer, err := CompileImport(g, projected)
	return &GatewayPlan{Provider: resources, Consumer: consumer, Routes: projected}, err
}

type GatewayRoute struct {
	Subset string `json:"subset"`
	Weight int    `json:"weight"`
}

func (g GatewayImport) Host() string { return g.Name + "." + g.Provider + ".dubbo.mesh" }
func (g GatewayImport) Identity() string {
	return "spiffe://cluster.local/ns/" + g.Provider + "/sa/" + g.Account
}

func validIP(raw string) bool {
	ip, err := netip.ParseAddr(raw)
	return err == nil && ip.IsGlobalUnicast() && ip.Zone() == "" && !ip.Is4In6()
}

func validateGateway(g GatewayImport) error {
	for _, part := range []string{g.Name, g.Consumer, g.Provider, g.Account} {
		if len(validation.IsDNS1123Label(part)) != 0 {
			return fmt.Errorf("invalid import label %q", part)
		}
	}
	if g.ServicePort == 0 || g.ServicePort > 65535 || g.GatewayPort == 0 || g.GatewayPort > 65535 || !validIP(g.GatewayIP) {
		return fmt.Errorf("invalid gateway or port")
	}
	if g.RouteName != "" && len(validation.IsDNS1123Label(g.RouteName)) != 0 {
		return fmt.Errorf("invalid gateway route name")
	}
	if g.TimeoutMillis < 0 || g.TimeoutMillis > 86400000 || g.MaxRequests < 0 {
		return fmt.Errorf("invalid gateway policy")
	}
	return nil
}

var routeIdentity = regexp.MustCompile(`^p([1-9][0-9]{0,4})-[0-9a-f]{32}$`)

// CompileImport accepts only the public, per-instance routing tokens. Neither
// the provider Pod UID nor its network address is needed in a consumer cluster.
func CompileImport(g GatewayImport, projected []GatewayRoute) ([]map[string]any, error) {
	if err := validateGateway(g); err != nil {
		return nil, err
	}
	if projected == nil || len(projected) > 100 {
		return nil, fmt.Errorf("missing or oversized import")
	}
	host := g.Host()
	san := g.Identity()
	var subsets, routes, resources []resource
	seen := map[string]bool{}
	sum := 0
	for _, r := range projected {
		match := routeIdentity.FindStringSubmatch(r.Subset)
		if match == nil || (len(match[1]) == 5 && match[1] > "65535") || r.Weight < 1 || r.Weight > 100 || seen[r.Subset] {
			return nil, fmt.Errorf("invalid gateway route")
		}
		seen[r.Subset] = true
		sum += r.Weight
		subsets = append(subsets, resource{"name": r.Subset})
		routes = append(routes, resource{"destination": resource{"host": host, "port": resource{"number": g.ServicePort}, "subset": r.Subset}, "weight": r.Weight})
	}
	if len(projected) > 0 && sum != 100 {
		return nil, fmt.Errorf("expected total weight 100, got %d", sum)
	}
	add := func(ns, kind, name string, spec resource) {
		spec["exportTo"] = []string{"."}
		resources = append(resources, resource{"apiVersion": "networking.istio.io/v1", "kind": kind, "metadata": resource{"namespace": ns, "name": name}, "spec": spec})
	}
	endpoints := []resource{}
	dr := resource{"host": host, "trafficPolicy": resource{"tls": resource{"mode": "ISTIO_MUTUAL"}}}
	if len(projected) > 0 {
		endpoints = append(endpoints, resource{"address": g.GatewayIP, "ports": resource{"grpc-triple": g.GatewayPort}})
		dr["subsets"] = subsets
		if g.MaxRequests > 0 {
			dr["trafficPolicy"].(resource)["connectionPool"] = resource{"http": resource{"http2MaxRequests": g.MaxRequests}}
		}
	}
	add(g.Consumer, "ServiceEntry", g.Name, resource{
		"hosts": []string{host}, "resolution": "STATIC", "location": "MESH_INTERNAL", "subjectAltNames": []string{san},
		"ports":     []resource{{"number": g.ServicePort, "name": "grpc-triple", "protocol": "GRPC"}},
		"endpoints": endpoints})
	add(g.Consumer, "DestinationRule", g.Name, dr)
	if len(projected) > 0 {
		rule := resource{"match": []resource{{"port": g.ServicePort}}, "route": routes}
		if g.RouteName != "" {
			rule["name"] = g.RouteName
		}
		if g.TimeoutMillis > 0 {
			rule["timeout"] = (time.Duration(g.TimeoutMillis) * time.Millisecond).String()
		}
		add(g.Consumer, "VirtualService", g.Name, resource{"hosts": []string{host}, "http": []resource{rule}})
	}
	return resources, nil
}
