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
	"time"

	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"

	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	core "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

type Instance struct {
	incarnation      string
	MetadataRevision string `json:"metadataRevision,omitempty"`
	SDKVersion       string `json:"sdkVersion,omitempty"`
	Kubernetes       bool   `json:"kubernetes"`
	Nacos            bool   `json:"nacos"`
	ZooKeeper        bool   `json:"zookeeper"`
	published        bool
	Served           *workload.Calls `json:"served,omitempty"`
	Port             uint32          `json:"port"`
	Pod              string          `json:"pod"`
	UID              string          `json:"uid"`
	IP               string          `json:"ip"`
	Version          string          `json:"version"`
	Ready            bool            `json:"ready"`
	Registered       bool            `json:"registered"`
	Available        bool            `json:"available"`
}

type ServiceView struct {
	identityConflict     bool
	ZooKeeperUnavailable bool                `json:"zookeeperUnavailable,omitempty"`
	NacosUnavailable     bool                `json:"nacosUnavailable,omitempty"`
	Coverage             Coverage            `json:"coverage"`
	UID                  string              `json:"uid"`
	Application          string              `json:"application"`
	Binding              istio.Binding       `json:"binding"`
	Contracts            []workload.Contract `json:"contracts"`
	Instances            []Instance          `json:"instances"`
	Consumers            []string            `json:"consumers"`
	Policy               PolicyState         `json:"policy"`
	Error                string              `json:"error,omitempty"`
}

func (v ServiceView) RegistryUnavailable() bool { return v.NacosUnavailable || v.ZooKeeperUnavailable }

func readyPod(pod *core.Pod) bool {
	if pod == nil || pod.DeletionTimestamp != nil || pod.Status.Phase != core.PodRunning || pod.Status.PodIP == "" || pod.Spec.HostNetwork {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == core.PodReady {
			return c.Status == core.ConditionTrue
		}
	}
	return false
}

type directory struct {
	providers map[string][]Record
	callers   map[string][]Record
	policies  map[string]*unstructured.Unstructured
	pods      map[string]*core.Pod
	slices    map[string][]discovery.EndpointSlice
	services  map[string]*core.Service
}

// An existing native Service must explicitly opt in. Normalize only a private
// copy for catalog use. Never patch its selector, labels, ports or ownership.
func serviceBinding(svc *core.Service) (*core.Service, bool) {
	if svc.Labels[manager] == controllerName {
		return svc, true
	}
	app := svc.Annotations["dubbo.apache.org/bind-application"]
	sel := svc.Spec.Selector
	if app == "" || len(sel) != 4 || sel[workload.Managed] != "true" || sel[workload.Service] != svc.Name ||
		sel[workload.Source] != istio.SourceKubernetes || sel[accountKey] == "" || svc.Spec.Type != core.ServiceTypeClusterIP ||
		svc.Spec.ClusterIP == core.ClusterIPNone || svc.Spec.PublishNotReadyAddresses || svc.Annotations["networking.istio.io/exportTo"] != "." ||
		len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].TargetPort.IntVal <= 0 || svc.Spec.Ports[0].Protocol != core.ProtocolTCP ||
		!(svc.Spec.Ports[0].Name == "grpc" || strings.HasPrefix(svc.Spec.Ports[0].Name, "grpc-")) {
		return svc, false
	}
	bound := svc.DeepCopy()
	if bound.Labels == nil {
		bound.Labels = map[string]string{}
	}
	bound.Labels[manager] = controllerName
	bound.Labels[workload.Service] = svc.Name
	bound.Labels[workload.Source] = istio.SourceKubernetes
	bound.Annotations[workload.Application] = app
	return bound, true
}

func (p *Platform) directory(ctx context.Context) (directory, error) {
	d := directory{pods: map[string]*core.Pod{}, slices: map[string][]discovery.EndpointSlice{}, services: map[string]*core.Service{}}
	var err error
	records, err := p.Records(ctx)
	if err != nil {
		return d, err
	}
	idx, err := p.mappingIndex(ctx, records)
	if err != nil {
		return d, err
	}
	d.providers, d.callers = map[string][]Record{}, map[string][]Record{}
	for _, record := range records {
		if len(record.Declaration.Providers) != 0 {
			d.providers[record.Service] = append(d.providers[record.Service], record)
		}
		// A consumer may resolve multiple interfaces to one service. Attribute
		// its report once, and never to a disabled or ambiguous alternative.
		seen := map[string]bool{}
		for _, b := range idx.resolve(record).Bindings {
			if !seen[b.Target] && b.GatewayIdentity == "" {
				d.callers[b.Target] = append(d.callers[b.Target], record)
				seen[b.Target] = true
			}
		}
	}
	policies, err := p.Dynamic.Resource(Policies).Namespace(p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return d, err
	}
	d.policies = map[string]*unstructured.Unstructured{}
	for i := range policies.Items {
		policy := &policies.Items[i]
		d.policies[policy.GetName()] = policy
	}
	pods, err := p.Kube.CoreV1().Pods(p.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.Set{workload.Managed: "true"}.String()})
	if err != nil {
		return d, err
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		d.pods[string(pod.UID)] = pod
	}
	slices, err := p.Kube.DiscoveryV1().EndpointSlices(p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return d, err
	}
	for _, slice := range slices.Items {
		name := slice.Labels[discovery.LabelServiceName]
		d.slices[name] = append(d.slices[name], slice)
	}
	services, err := p.Kube.CoreV1().Services(p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return d, err
	}
	for i := range services.Items {
		svc := &services.Items[i]
		if svc.Labels[manager] == controllerName && svc.Labels[InstallationLabel] != p.Installation {
			unmanaged := svc.DeepCopy()
			delete(unmanaged.Labels, manager)
			d.services[svc.Name] = unmanaged
			continue
		}
		if bound, ok := serviceBinding(svc); ok {
			svc = bound
		}
		d.services[svc.Name] = svc
	}
	return d, nil
}

// A naming SDK lookup can retry for longer than an Admin request. Share a
// deadline across the catalog and bound the number of SDK calls still
// running after their callers have timed out. Never convert a timeout to
// a successful empty snapshot.
const membershipTimeout = 2 * time.Second

func lookupMembers[T any](ctx context.Context, p *Platform, read func() T) T {
	var missing T
	if ctx.Err() != nil {
		return missing
	}
	if p.pendingLookups.Add(1) > 8 {
		p.pendingLookups.Add(-1)
		return missing
	}
	result := make(chan T, 1)
	go func() {
		defer p.pendingLookups.Add(-1)
		result <- read()
	}()
	select {
	case <-ctx.Done():
		return missing
	case members := <-result:
		return members
	}
}

func (p *Platform) membership(ctx context.Context, application string) []nacosmodel.Instance {
	return lookupMembers(ctx, p, func() []nacosmodel.Instance {
		members, err := p.Nacos.SelectAllInstances(vo.SelectAllInstancesParam{ServiceName: application, GroupName: p.NacosGroup})
		if err != nil || !p.Nacos.ServerHealthy() {
			return nil
		}
		return members
	})
}

func (p *Platform) registeredPods(ctx context.Context, view *ServiceView, port uint32) (map[string]string, error) {
	if istio.RegistryFor(view.Binding.Source.Type) == istio.SourceZooKeeper {
		name := view.Application
		members := lookupMembers(ctx, p, func() map[string]string {
			result, err := p.ZooKeeper.Members(name, port)
			if err != nil {
				return nil
			}
			return result
		})
		view.ZooKeeperUnavailable = members == nil
		return members, nil
	}
	members := p.membership(ctx, view.Application)
	if members == nil {
		view.NacosUnavailable = true
		return nil, nil
	}
	pods := map[string]string{}
	for _, member := range members {
		uid := member.Metadata[podUIDLabel]
		if uid != "" && member.Healthy && member.Enable && member.Weight > 0 && member.Port == uint64(port) && (member.Metadata["protocol"] == "" || member.Metadata["protocol"] == "tri") {
			if old, ok := pods[uid]; ok && old != member.Ip {
				return nil, fmt.Errorf("inconsistent Nacos Pod identity")
			}
			pods[uid] = member.Ip
		}
	}
	return pods, nil
}

func (p *Platform) Catalog(ctx context.Context) ([]ServiceView, error) {
	d, err := p.directory(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, membershipTimeout)
	defer cancel()
	views := []ServiceView{}
	for _, svc := range d.services {
		if svc.Labels[manager] != controllerName || svc.Labels[workload.Service] == "" {
			continue
		}
		view, err := p.describe(ctx, d, svc)
		if err != nil {
			view.Error = err.Error()
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Binding.Name < views[j].Binding.Name })
	return views, nil
}

func (p *Platform) describe(ctx context.Context, d directory, svc *core.Service) (ServiceView, error) {
	name, source, account := svc.Labels[workload.Service], svc.Labels[workload.Source], svc.Spec.Selector[accountKey]
	view := ServiceView{UID: string(svc.UID), Application: svc.Annotations[workload.Application],
		Binding: istio.Binding{Name: name, Namespace: p.Namespace, DataPlane: istio.DataPlaneXDS,
			Source:         istio.Source{ClusterID: p.Cluster, Network: p.Network, Type: source},
			ServerIdentity: []string{"spiffe://cluster.local/ns/" + p.Namespace + "/sa/" + account}},
		Contracts: []workload.Contract{}, Instances: []Instance{}, Consumers: []string{}}
	if svc.UID == "" || svc.DeletionTimestamp != nil || svc.Spec.PublishNotReadyAddresses || svc.Spec.Selector[workload.Managed] != "true" ||
		svc.Spec.Selector[workload.Service] != name || svc.Spec.Selector[workload.Source] != source || account == "" || view.Application == "" ||
		len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].TargetPort.IntVal < 1 || svc.Spec.Ports[0].Protocol != core.ProtocolTCP {
		return view, fmt.Errorf("invalid managed Service %s", svc.Name)
	}
	port := svc.Spec.Ports[0].TargetPort.IntVal
	view.Binding.ServicePort = uint32(svc.Spec.Ports[0].Port)
	var err error
	view.Policy, err = p.decodePolicy(d.policies[name], view.UID)
	if err != nil {
		return view, err
	}
	view.Binding.Policy = view.Policy.Current.Policy
	view.Binding.RouteName = routeName(view.UID, view.Policy.Current.Number, view.Binding.Policy)
	slices := map[string]string{}
	var members map[string]string
	registry := istio.RegistryFor(source)
	if source == istio.SourceKubernetes || istio.IsDual(source) {
		slices = d.endpointMembership(svc, p.Namespace, port)
	}
	switch source {
	case istio.SourceKubernetes:
		if svc.Name != name || d.services["inbound-"+name] != nil && d.services["inbound-"+name].Labels[workload.Service] == name {
			return view, fmt.Errorf("conflicting Service ownership")
		}
		view.Binding.Source.Kubernetes = &istio.KubernetesSource{ServiceName: name}
	case istio.SourceDual, istio.SourceNacos, istio.SourceZooKeeper, istio.SourceDualZooKeeper:
		if svc.Name != "inbound-"+name || d.services[name] != nil || !availableSource(source, p.Nacos != nil && p.NacosGroup != "", p.ZooKeeper != nil) {
			return view, fmt.Errorf("conflicting %s binding or unavailable source", registry)
		}
		if istio.IsDual(source) {
			if view.Policy.Current.Authority == "" {
				view.Policy.Current.Authority = istio.SourceKubernetes
			}
			view.Binding.Source.Dual = &istio.DualSource{Authority: view.Policy.Current.Authority, Endpoints: []istio.Endpoint{}}
		} else {
			binding := &istio.RegistrySource{ServiceName: view.Application, Endpoints: []istio.Endpoint{}}
			if registry == istio.SourceZooKeeper {
				binding.DiscoveryID = p.ZooKeeper.Root()
				view.Binding.Source.ZooKeeper = binding
			} else {
				binding.DiscoveryID = p.NacosGroup
				view.Binding.Source.Nacos = binding
			}
		}
		lookup, cancel := context.WithTimeout(ctx, membershipTimeout)
		members, err = p.registeredPods(lookup, &view, uint32(port))
		cancel()
		if err != nil {
			return view, err
		}
	default:
		return view, fmt.Errorf("unknown service source")
	}
	contracts := map[workload.Contract]bool{}
	for _, r := range d.providers[name] {
		pod := d.pods[r.UID]
		if pod == nil || pod.Name != r.Pod || pod.DeletionTimestamp != nil {
			continue
		}
		if r.ServiceUID != view.UID || r.ServicePort != int32(view.Binding.ServicePort) || r.Account != account || pod.Spec.ServiceAccountName != account || r.Source != source || r.Declaration.Port != port ||
			r.Declaration.Application != view.Application || !labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(pod.Labels)) {
			// Still inspect every other member so the writer can withdraw only
			// ineligible endpoints without waiting for this lease to expire.
			view.identityConflict = true
			continue
		}
		item := Instance{incarnation: r.Declaration.Incarnation, MetadataRevision: r.Declaration.MetadataRevision, SDKVersion: r.Declaration.SDKVersion, Served: r.Declaration.Served, Port: uint32(port), Pod: r.Pod, UID: r.UID, IP: pod.Status.PodIP, Version: pod.Labels["version"], Ready: readyPod(pod),
			published:  r.Declaration.Ready,
			Kubernetes: slices[r.UID] != "" && slices[r.UID] == pod.Status.PodIP,
		}
		registered := members[r.UID] != "" && members[r.UID] == pod.Status.PodIP
		item.Nacos = registry == istio.SourceNacos && registered
		item.ZooKeeper = registry == istio.SourceZooKeeper && registered
		item.Registered = item.Kubernetes || registered
		item.Available = r.Declaration.Ready && item.Ready && item.Registered
		view.Instances = append(view.Instances, item)
		if !r.Declaration.Ready {
			continue
		}
		for _, c := range r.Declaration.Providers {
			if !contracts[c] {
				view.Contracts = append(view.Contracts, c)
				contracts[c] = true
			}
		}
		if reg := view.Binding.Source.Registry(); item.Available && reg != nil {
			epLabels := map[string]string{"security.istio.io/tlsMode": "istio", podUIDLabel: item.UID}
			if item.Version != "" {
				epLabels["version"] = item.Version
			}
			reg.Endpoints = append(reg.Endpoints,
				istio.Endpoint{Address: item.IP, Port: uint32(port), Ready: true, Labels: epLabels})
		}
	}
	sort.Slice(view.Instances, func(i, j int) bool { return view.Instances[i].UID < view.Instances[j].UID })
	if istio.IsDual(source) {
		if err := view.selectAuthority(view.Policy.Current.Authority, false); err != nil {
			return view, err
		}
	}
	consumers := map[string]bool{}
	callers := d.callers[fmt.Sprintf("tri://%s.%s.svc.cluster.local:%d", name, p.Namespace, view.Binding.ServicePort)]
	for _, r := range callers {
		for _, ref := range r.Declaration.References {
			if contracts[ref] && !consumers[r.Declaration.Application] {
				view.Consumers = append(view.Consumers, r.Declaration.Application)
				consumers[r.Declaration.Application] = true
			}
		}
	}
	view.Coverage = coverage(view, callers, contracts)
	sort.Strings(view.Consumers)
	if view.identityConflict {
		return view, fmt.Errorf("declaration does not match Service and Pod identity")
	}
	return view, nil
}

func (d directory) endpointMembership(svc *core.Service, namespace string, port int32) map[string]string {
	registered := map[string]string{}
	for _, slice := range d.slices[svc.Name] {
		owner := metav1.GetControllerOf(&slice)
		if owner == nil || owner.UID != svc.UID || owner.Kind != "Service" || slice.DeletionTimestamp != nil {
			continue
		}
		for _, sp := range slice.Ports {
			if sp.Port == nil || *sp.Port != port || sp.Protocol != nil && *sp.Protocol != core.ProtocolTCP {
				continue
			}
			for _, ep := range slice.Endpoints {
				if ep.Conditions.Ready == nil || !*ep.Conditions.Ready || ep.Conditions.Terminating != nil && *ep.Conditions.Terminating {
					continue
				}
				ref := ep.TargetRef
				if ref == nil || ref.Kind != "Pod" || ref.Namespace != namespace {
					continue
				}
				pod := d.pods[string(ref.UID)]
				if pod == nil || pod.Name != ref.Name {
					continue
				}
				for _, ip := range ep.Addresses {
					if pod.Status.PodIP == ip {
						registered[string(ref.UID)] = ip
					}
				}
			}
		}
	}

	return registered
}

// selectAuthority rebuilds the sole ServiceEntry from an authenticated Pod
// inventory. The same Pod observed in both sources contributes one address.
// Preview copies the affected fields so it cannot modify the current snapshot.
func (view *ServiceView) selectAuthority(authority string, changing bool) error {
	if !istio.IsDual(view.Binding.Source.Type) {
		if authority != "" {
			return fmt.Errorf("source selection requires dual registration")
		}
		return nil
	}
	if authority == "" {
		authority = view.Policy.Current.Authority
	}
	registry := istio.RegistryFor(view.Binding.Source.Type)
	if authority != istio.SourceKubernetes && authority != registry && authority != "union" {
		return fmt.Errorf("invalid endpoint authority")
	}
	if changing && view.RegistryUnavailable() && authority != istio.SourceKubernetes {
		return fmt.Errorf("%s snapshot unavailable", registry)
	}
	dual := &istio.DualSource{Authority: authority, Endpoints: []istio.Endpoint{}}
	view.Binding.Source.Dual = dual
	view.Instances = append([]Instance{}, view.Instances...)
	for i := range view.Instances {
		item := &view.Instances[i]
		registered := (registry == istio.SourceZooKeeper && item.ZooKeeper) || (registry == istio.SourceNacos && item.Nacos)
		item.Registered = (authority != registry && item.Kubernetes) || (authority != istio.SourceKubernetes && registered)
		item.Available = item.Ready && item.published && item.Registered
		if !item.Available {
			continue
		}
		labels := map[string]string{"security.istio.io/tlsMode": "istio", podUIDLabel: item.UID}
		if item.Version != "" {
			labels["version"] = item.Version
		}
		dual.Endpoints = append(dual.Endpoints, istio.Endpoint{Address: item.IP, Port: item.Port, Labels: labels, Ready: true})
	}
	if changing && authority != view.Policy.Current.Authority && len(dual.Endpoints) == 0 {
		return fmt.Errorf("target source has no available instance")
	}
	return nil
}
