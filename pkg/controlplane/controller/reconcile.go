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
	"encoding/json"
	"fmt"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

type Controller struct {
	Sources            Sources
	Provider, Consumer dynamic.Interface
}

type change struct {
	client        dynamic.ResourceInterface
	before, after *unstructured.Unstructured
}

type target struct {
	client    dynamic.Interface
	namespace string
	owner     map[string]string
	desired   []map[string]any
}

var kinds = []string{"VirtualService", "DestinationRule", "ServiceEntry", "Gateway"}

func resourceFor(kind string) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "networking.istio.io", Version: "v1", Resource: map[string]string{
		"Gateway": "gateways", "VirtualService": "virtualservices",
		"DestinationRule": "destinationrules", "ServiceEntry": "serviceentries",
	}[kind]}
}

// Reconcile reads an entire snapshot before computing any writes. Each call
// starts from Kubernetes state so retries also repair partial publications.
func (c Controller) Reconcile(ctx context.Context, e Export, apply bool) (*istio.GatewayPlan, error) {
	if c.Sources.Kubernetes == nil || (apply && (c.Provider == nil || c.Consumer == nil)) {
		return nil, fmt.Errorf("missing Kubernetes client for the requested operation")
	}
	plan, err := c.Sources.Resolve(ctx, e)
	if err != nil {
		return nil, err
	}
	owner := func(side string) map[string]string {
		return map[string]string{"app.kubernetes.io/managed-by": "dubbo-controller",
			"dubbo.apache.org/export": e.ID, "dubbo.apache.org/side": side}
	}
	provider := target{c.Provider, e.Provider, owner("provider"), plan.Provider}
	consumer := target{c.Consumer, e.Consumer, owner("consumer"), plan.Consumer}
	for _, side := range []target{provider, consumer} {
		for _, raw := range side.desired {
			raw["metadata"].(map[string]any)["labels"] = side.owner
		}
	}
	if !apply {
		return plan, nil
	}
	// Check both clusters for conflicting names before modifying either one.
	pUp, pDel, err := provider.diff(ctx)
	if err != nil {
		return nil, fmt.Errorf("provider preflight: %w", err)
	}
	cUp, cDel, err := consumer.diff(ctx)
	if err != nil {
		return nil, fmt.Errorf("consumer preflight: %w", err)
	}
	// Install gateway routes before advertising them. Withdraw imports before
	// cleaning up removed backends. On a failed write never advance to pruning.
	for _, batch := range [][]change{pUp, cUp, cDel, pDel} {
		for _, item := range batch {
			if err := item.commit(ctx); err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

func (t target) diff(ctx context.Context) (upserts, removals []change, err error) {
	state, err := readInventory(ctx, t.client, t.namespace)
	if err != nil {
		return nil, nil, err
	}
	return t.changes(state)
}

func (t target) changes(state *inventorySnapshot) (upserts, removals []change, err error) {
	selector := labels.SelectorFromSet(t.owner)
	keep := make(map[string]bool)
	for _, raw := range t.desired {
		// Convert Go slices/maps and unsigned ports to Kubernetes JSON types.
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, nil, err
		}
		obj := new(unstructured.Unstructured)
		if err := obj.UnmarshalJSON(data); err != nil {
			return nil, nil, err
		}
		kind, name := obj.GetKind(), obj.GetName()
		gvr := resourceFor(kind)
		if gvr.Resource == "" || obj.GetNamespace() != t.namespace || name == "" {
			return nil, nil, fmt.Errorf("invalid target %s/%s", kind, name)
		}
		keep[kind+"/"+name] = true
		client := t.client.Resource(gvr).Namespace(t.namespace)
		for _, host := range meshHosts(obj, t.namespace) {
			if err := state.checkHost(host, t.owner); err != nil {
				return nil, nil, err
			}
		}
		live := state.byName[kind+"/"+name]
		if live == nil {
			upserts = append(upserts, change{client: client, after: obj})
			continue
		}
		if !selector.Matches(labels.Set(live.GetLabels())) || live.GetDeletionTimestamp() != nil {
			return nil, nil, fmt.Errorf("refusing to take over %s %s/%s", kind, t.namespace, name)
		}
		if len(obj.GetOwnerReferences()) > 0 && !reflect.DeepEqual(live.GetOwnerReferences(), obj.GetOwnerReferences()) {
			return nil, nil, fmt.Errorf("owner reference mismatch for %s %s/%s", kind, t.namespace, name)
		}
		if !reflect.DeepEqual(live.Object["spec"], obj.Object["spec"]) {
			updated := live.DeepCopy()
			updated.Object["spec"] = obj.Object["spec"]
			upserts = append(upserts, change{client, live, updated})
		}
	}
	for _, obj := range state.byService[t.owner[workload.Service]] {
		kind := obj.GetKind()
		if keep[kind+"/"+obj.GetName()] || obj.GetDeletionTimestamp() != nil || !selector.Matches(labels.Set(obj.GetLabels())) {
			continue
		}
		if uid := t.owner["dubbo.apache.org/service-uid"]; uid != "" {
			refs := obj.GetOwnerReferences()
			if len(refs) != 1 || string(refs[0].UID) != uid || refs[0].Kind != "Service" {
				return nil, nil, fmt.Errorf("refusing to prune mismatched %s %s", kind, obj.GetName())
			}
		}
		if obj.GetUID() == "" || obj.GetResourceVersion() == "" {
			return nil, nil, fmt.Errorf("cannot prune unidentified %s %s", kind, obj.GetName())
		}
		client := t.client.Resource(resourceFor(kind)).Namespace(t.namespace)
		removals = append(removals, change{client: client, before: obj})
	}
	return upserts, removals, nil
}

func (c change) commit(ctx context.Context) error {
	switch {
	case c.after == nil:
		uid, version := c.before.GetUID(), c.before.GetResourceVersion()
		err := c.client.Delete(ctx, c.before.GetName(), metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version}})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	case c.before == nil:
		_, err := c.client.Create(ctx, c.after, metav1.CreateOptions{FieldManager: "dubbo-controller"})
		return err
	default:
		_, err := c.client.Update(ctx, c.after, metav1.UpdateOptions{FieldManager: "dubbo-controller"})
		return err
	}
}

// A receipt is evidence for one API object at read time, never an xDS ACK.
// Normalize numeric types by hashing the wire JSON on both sides.
func (t target) receipts(ctx context.Context, snapshot *inventorySnapshot) ([]ResourceReceipt, error) {
	result := make([]ResourceReceipt, 0, len(t.desired))
	selector := labels.SelectorFromSet(t.owner)
	for _, raw := range t.desired {
		desired := &unstructured.Unstructured{Object: raw}
		kind, name := desired.GetKind(), desired.GetName()
		var live *unstructured.Unstructured
		if snapshot != nil {
			live = snapshot.byName[kind+"/"+name]
			if live == nil {
				return result, fmt.Errorf("missing receipt for %s %s", kind, name)
			}
		} else {
			var err error
			live, err = t.client.Resource(resourceFor(kind)).Namespace(t.namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return result, err
			}
		}
		digest := fingerprint(live.Object["spec"])
		if live.GetUID() == "" || live.GetResourceVersion() == "" || live.GetDeletionTimestamp() != nil ||
			!selector.Matches(labels.Set(live.GetLabels())) || digest != fingerprint(raw["spec"]) {
			return result, fmt.Errorf("%s %s changed after publication", kind, name)
		}
		result = append(result, ResourceReceipt{Kind: kind, Name: name, UID: string(live.GetUID()), ResourceVersion: live.GetResourceVersion(), Digest: digest})
	}
	return result, nil
}
