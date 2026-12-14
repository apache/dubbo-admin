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
	"context"
	"fmt"
	"sort"
	"strings"

	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
)

// Export describes one direction of a Triple gateway binding. Both sources
// may participate. Only the provider-side client is used for discovery.
type Export struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Provider          string            `json:"providerNamespace"`
	Consumer          string            `json:"consumerNamespace"`
	Account           string            `json:"serviceAccount"`
	Selector          map[string]string `json:"podSelector"`
	GatewaySelector   map[string]string `json:"gatewaySelector"`
	GatewayIP         string            `json:"gatewayIP"`
	GatewayPort       uint32            `json:"gatewayPort"`
	ServicePort       uint32            `json:"servicePort"`
	WorkloadPort      uint32            `json:"workloadPort"`
	KubernetesService string            `json:"kubernetesService,omitempty"`
	Nacos             *NacosSource      `json:"nacos,omitempty"`
}

type NacosSource struct {
	Host      string `json:"host"`
	Port      uint64 `json:"port"`
	Namespace string `json:"namespace,omitempty"`
	Group     string `json:"group"`
	Service   string `json:"service"`
}

type Registry interface {
	SelectAllInstances(vo.SelectAllInstancesParam) ([]nacosmodel.Instance, error)
	ServerHealthy() bool
}

func (e Export) binding() istio.GatewayImport {
	return istio.GatewayImport{Name: e.Name, Provider: e.Provider, Consumer: e.Consumer, Account: e.Account,
		GatewaySelector: e.GatewaySelector, GatewayIP: e.GatewayIP, GatewayPort: e.GatewayPort,
		ServicePort: e.ServicePort, Providers: []istio.GatewayProvider{}}
}

func (e Export) Validate() error {
	if len(validation.IsDNS1123Label(e.ID)) != 0 {
		return fmt.Errorf("a unique DNS label id is required")
	}
	if _, err := istio.CompileGatewayPlan(e.binding()); err != nil {
		return err
	}
	if len(e.Selector) == 0 || len(e.GatewaySelector) == 0 || e.WorkloadPort == 0 || e.WorkloadPort > 65535 {
		return fmt.Errorf("podSelector, gatewaySelector and a valid workloadPort are required")
	}
	if _, err := labels.ValidatedSelectorFromSet(e.Selector); err != nil {
		return err
	}
	if e.KubernetesService == "" && e.Nacos == nil {
		return fmt.Errorf("at least one discovery source is required")
	}
	if e.KubernetesService != "" && len(validation.IsDNS1035Label(e.KubernetesService)) != 0 {
		return fmt.Errorf("invalid Kubernetes service name")
	}
	if n := e.Nacos; n != nil && (strings.TrimSpace(n.Service) == "" || strings.TrimSpace(n.Group) == "" ||
		len(validation.IsDNS1123Subdomain(n.Host)) != 0 || n.Port == 0 || n.Port > 64535) {
		return fmt.Errorf("Nacos requires a host, port with room for the gRPC offset, group and service")
	}
	return nil
}

type Sources struct {
	Kubernetes kubernetes.Interface
	Nacos      Registry
}

// Resolve returns no plan on read or identity errors. An authoritative empty
// response, in contrast, compiles to an empty consumer ServiceEntry.
func (s Sources) Resolve(ctx context.Context, e Export) (*istio.GatewayPlan, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	pods, err := s.Kubernetes.CoreV1().Pods(e.Provider).List(ctx, metav1.ListOptions{LabelSelector: labels.Set(e.Selector).String()})
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	byIP := make(map[string]*v1.Pod)
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Status.PodIP == "" || pod.DeletionTimestamp != nil || pod.Status.Phase != v1.PodRunning {
			continue
		}
		if byIP[pod.Status.PodIP] != nil {
			return nil, fmt.Errorf("ambiguous provider IP %s", pod.Status.PodIP)
		}
		byIP[pod.Status.PodIP] = pod
	}
	// An address from a registry is insufficient to authorize a backend.
	// EndpointSlice targets must additionally reference the same Pod UID.
	selected := make(map[string]istio.GatewayProvider)
	add := func(ip string, ref *v1.ObjectReference) error {
		pod := byIP[ip]
		if pod == nil {
			return nil
		}
		if pod.UID == "" || pod.Spec.HostNetwork || pod.Spec.ServiceAccountName != e.Account {
			return fmt.Errorf("invalid provider identity for Pod %s", pod.Name)
		}
		if ref != nil && (ref.Kind != "Pod" || ref.Namespace != e.Provider || ref.Name != pod.Name || ref.UID != pod.UID) {
			return fmt.Errorf("EndpointSlice target does not match Pod %s", pod.Name)
		}
		for _, c := range pod.Status.Conditions {
			if c.Type == v1.PodReady && c.Status == v1.ConditionTrue {
				uid := string(pod.UID)
				selected[uid] = istio.GatewayProvider{UID: uid, IP: ip, Port: e.WorkloadPort}
			}
		}
		return nil
	}
	if e.KubernetesService != "" {
		selector := labels.Set{discovery.LabelServiceName: e.KubernetesService}.String()
		slices, err := s.Kubernetes.DiscoveryV1().EndpointSlices(e.Provider).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return nil, fmt.Errorf("list EndpointSlices: %w", err)
		}
		for _, slice := range slices.Items {
			for _, port := range slice.Ports {
				if port.Port == nil || uint32(*port.Port) != e.WorkloadPort || (port.Protocol != nil && *port.Protocol != v1.ProtocolTCP) {
					continue
				}
				for _, ep := range slice.Endpoints {
					if ep.Conditions.Ready == nil || !*ep.Conditions.Ready || (ep.Conditions.Terminating != nil && *ep.Conditions.Terminating) {
						continue
					}
					if ep.TargetRef == nil {
						return nil, fmt.Errorf("no Pod reference in EndpointSlice %s", slice.Name)
					}
					for _, ip := range ep.Addresses {
						if err := add(ip, ep.TargetRef); err != nil {
							return nil, err
						}
					}
				}
			}
		}
	}
	if n := e.Nacos; n != nil {
		if s.Nacos == nil {
			return nil, fmt.Errorf("missing Nacos client")
		}
		members, err := s.Nacos.SelectAllInstances(vo.SelectAllInstancesParam{ServiceName: n.Service, GroupName: n.Group})
		if err != nil {
			return nil, fmt.Errorf("read Nacos membership: %w", err)
		}
		if !s.Nacos.ServerHealthy() || members == nil {
			return nil, fmt.Errorf("no complete Nacos snapshot")
		}
		for _, m := range members {
			if m.Healthy && m.Enable && m.Weight > 0 && m.Port == uint64(e.WorkloadPort) {
				if err := add(m.Ip, nil); err != nil {
					return nil, err
				}
			}
		}
	}
	g := e.binding()
	for _, p := range selected {
		g.Providers = append(g.Providers, p)
	}
	// This first distribution policy gives every ready workload an equal
	// share, with a deterministic remainder. Never silently drop a provider.
	sort.Slice(g.Providers, func(i, j int) bool { return g.Providers[i].UID < g.Providers[j].UID })
	n := len(g.Providers)
	if n > 100 {
		return nil, fmt.Errorf("cannot allocate positive integer percentages to %d providers", n)
	}
	for i := range g.Providers {
		g.Providers[i].Weight = 100 / n
		if i < 100%n {
			g.Providers[i].Weight++
		}
	}
	return istio.CompileGatewayPlan(g)
}
