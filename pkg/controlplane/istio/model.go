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

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

const (
	SourceNacos         = "nacos"
	SourceZooKeeper     = "zookeeper"
	SourceDualZooKeeper = "dual-zookeeper"
	SourceDual          = "dual"
	SourceKubernetes    = "kubernetes"
	DataPlaneXDS        = "native-xds"
)

// Binding separates endpoint authority from the data plane that executes policy.
// This compiler handles native Triple xDS; traditional registry rule publication
// continues through the existing governor implementations.
type Binding struct {
	RouteName      string   `json:"-"`
	Name           string   `json:"name"`
	Namespace      string   `json:"namespace"`
	ServicePort    uint32   `json:"servicePort"`
	DataPlane      string   `json:"dataPlane"`
	Source         Source   `json:"source"`
	ServerIdentity []string `json:"serverIdentities"`
	Policy         Policy   `json:"policy"`
}

// Source describes one cluster's membership of a logical service. Registry
// snapshots must come from the named discovery source; Kubernetes remains the
// authority for native Service endpoints, so no endpoints are copied for it.
type Source struct {
	Type       string            `json:"type"`
	ClusterID  string            `json:"clusterId"`
	Network    string            `json:"network"`
	Dual       *DualSource       `json:"dual,omitempty"`
	ZooKeeper  *RegistrySource   `json:"zookeeper,omitempty"`
	Nacos      *RegistrySource   `json:"nacos,omitempty"`
	Kubernetes *KubernetesSource `json:"kubernetes,omitempty"`
}

// RegistryFor preserves the original "dual" label for Kubernetes plus Nacos.
func RegistryFor(source string) string {
	switch source {
	case SourceNacos, SourceDual:
		return SourceNacos
	case SourceZooKeeper, SourceDualZooKeeper:
		return SourceZooKeeper
	}
	return ""
}

func IsDual(source string) bool { return source == SourceDual || source == SourceDualZooKeeper }

func (s Source) Registry() *RegistrySource {
	if RegistryFor(s.Type) == SourceZooKeeper {
		return s.ZooKeeper
	}
	return s.Nacos
}

// DualSource represents an explicit migration. A single ServiceEntry is the
// only outbound authority. The inbound Service supplies local EndpointSlices.
type DualSource struct {
	Authority string     `json:"authority"`
	Endpoints []Endpoint `json:"endpoints"`
}

// Retain the original API for callers constructing Nacos bindings.
type NacosSource = RegistrySource

type RegistrySource struct {
	DiscoveryID string     `json:"discoveryId"`
	ServiceName string     `json:"serviceName"`
	Endpoints   []Endpoint `json:"endpoints"`
}

type KubernetesSource struct {
	ServiceName string `json:"serviceName"`
}

type Endpoint struct {
	Address string            `json:"address"`
	Port    uint32            `json:"port"`
	Ready   bool              `json:"ready"`
	Labels  map[string]string `json:"labels,omitempty"`
}

type Policy struct {
	TimeoutMillis int64    `json:"timeoutMillis,omitempty"`
	MaxRequests   int32    `json:"maxRequests,omitempty"`
	Subsets       []Subset `json:"subsets,omitempty"`
}

type Subset struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	Weight int32             `json:"weight"`
}

// ResourcePlan describes one standard Istio object and its target cluster.
type ResourcePlan struct {
	ClusterID string                    `json:"clusterId"`
	Operation string                    `json:"operation"`
	Resource  unstructured.Unstructured `json:"resource"`
}

type Preview struct {
	Hostname string         `json:"hostname"`
	Plans    []ResourcePlan `json:"plans"`
}
