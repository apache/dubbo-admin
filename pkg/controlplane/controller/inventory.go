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

	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/dynamic"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const podUIDLabel = "dubbo.apache.org/pod-uid"

// A registry outage or identity conflict cannot authorize new endpoints.
// Retain only previously accepted endpoints with a live matching identity.
// This update deliberately leaves all routes and other policy fields alone.
func (t target) pruneUnavailable(ctx context.Context, view ServiceView, state *inventorySnapshot) error {
	live := state.byName["ServiceEntry/dubbo-"+view.Binding.Name]
	if live == nil {
		return nil
	}
	refs := live.GetOwnerReferences()
	if !labels.SelectorFromSet(t.owner).Matches(labels.Set(live.GetLabels())) || live.GetDeletionTimestamp() != nil ||
		len(refs) != 1 || refs[0].Kind != "Service" || string(refs[0].UID) != view.UID {
		return fmt.Errorf("cannot prune foreign ServiceEntry %s", live.GetName())
	}
	eligible := map[string]Instance{}
	useLastSnapshot := view.RegistryUnavailable() && view.Policy.Current.Authority != istio.SourceKubernetes
	for _, instance := range view.Instances {
		if instance.Available || (useLastSnapshot && instance.Ready && instance.published) {
			eligible[instance.UID] = instance
		}
	}
	endpoints, _, err := unstructured.NestedSlice(live.Object, "spec", "endpoints")
	if err != nil {
		return err
	}
	retained := make([]any, 0, len(endpoints))
	for _, raw := range endpoints {
		ep, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		uid, _, _ := unstructured.NestedString(ep, "labels", podUIDLabel)
		member, ok := eligible[uid]
		port, _, _ := unstructured.NestedInt64(ep, "ports", "grpc-triple")
		version, _, _ := unstructured.NestedString(ep, "labels", "version")
		if ok && uid != "" && member.IP == ep["address"] && int64(member.Port) == port && member.Version == version {
			retained = append(retained, ep)
		}
	}
	if len(retained) < len(endpoints) {
		next := live.DeepCopy()
		if err := unstructured.SetNestedSlice(next.Object, retained, "spec", "endpoints"); err != nil {
			return err
		}
		op := change{client: t.client.Resource(resourceFor("ServiceEntry")).Namespace(t.namespace), before: live, after: next}
		if err := op.commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

// A reconciliation pass reads each Istio kind once. Resource versions still
// guard every mutation, including deletion. A retry always takes a fresh list.
type inventorySnapshot struct {
	byName    map[string]*unstructured.Unstructured
	byService map[string][]*unstructured.Unstructured
	byHost    map[string][]*unstructured.Unstructured
}

func readInventory(ctx context.Context, client dynamic.Interface, ns string) (*inventorySnapshot, error) {
	state := &inventorySnapshot{byName: map[string]*unstructured.Unstructured{}, byService: map[string][]*unstructured.Unstructured{}, byHost: map[string][]*unstructured.Unstructured{}}
	for _, kind := range kinds {
		list, err := client.Resource(resourceFor(kind)).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			obj := &list.Items[i]
			state.byName[kind+"/"+obj.GetName()] = obj
			name := obj.GetLabels()[workload.Service]
			state.byService[name] = append(state.byService[name], obj)
			for _, host := range meshHosts(obj, ns) {
				state.byHost[host] = append(state.byHost[host], obj)
			}
		}
	}
	return state, nil
}

// Restrict the check to mesh-visible resources in the managed namespace.
// Gateway-only VirtualServices can intentionally share a backend DNS name.
func meshHosts(obj *unstructured.Unstructured, ns string) []string {
	if obj.GetKind() == "Gateway" {
		return nil
	}
	field := func(key string) []string {
		list, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", key)
		return list
	}
	export := field("exportTo")
	if len(export) > 0 && !slices.Contains(export, ".") && !slices.Contains(export, "*") && !slices.Contains(export, ns) {
		return nil
	}
	if obj.GetKind() == "VirtualService" {
		gateways := field("gateways")
		if len(gateways) > 0 && !slices.Contains(gateways, "mesh") {
			return nil
		}
	}
	hosts := field("hosts")
	if obj.GetKind() == "DestinationRule" {
		name, _, _ := unstructured.NestedString(obj.Object, "spec", "host")
		hosts = []string{name}
	}
	for i, host := range hosts {
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if host != "*" && !strings.Contains(host, ".") {
			host += "." + ns + ".svc.cluster.local"
		}
		hosts[i] = host
	}
	return hosts
}

func (state *inventorySnapshot) checkHost(host string, owner map[string]string) error {
	selector := labels.SelectorFromSet(owner)
	check := func(pattern string) error {
		for _, obj := range state.byHost[pattern] {
			if !selector.Matches(labels.Set(obj.GetLabels())) {
				return fmt.Errorf("mesh host %s conflicts with %s %s/%s (%s)", host, obj.GetKind(), obj.GetNamespace(), obj.GetName(), pattern)
			}
		}
		return nil
	}
	if err := check(host); err != nil {
		return err
	}
	for i, r := range host {
		if r == '.' {
			if err := check("*" + host[i:]); err != nil {
				return err
			}
		}
	}
	return check("*")
}
