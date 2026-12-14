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
	"sort"

	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// Count additional requested resources. Admission defaults, Istio sidecars,
// rolling surge and scoped quotas may impose additional costs at deployment.
type requestBudget map[string]core.ResourceList

func (b requestBudget) add(dep, live *unstructured.Unstructured) error {
	if dep.GetKind() != "Deployment" {
		return nil
	}
	var next, old apps.Deployment
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(dep.Object, &next); err != nil {
		return err
	}
	if live != nil {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(live.Object, &old); err != nil {
			return err
		}
	}
	ns := next.Namespace
	if b[ns] == nil {
		b[ns] = core.ResourceList{}
	}
	accumulate := func(key core.ResourceName, q resource.Quantity) {
		prev := b[ns][key]
		prev.Add(q)
		b[ns][key] = prev
	}
	for _, item := range []struct {
		d    *apps.Deployment
		sign int64
	}{{&next, 1}, {&old, -1}} {
		if item.d.Spec.Replicas == nil {
			continue
		}
		n := int64(*item.d.Spec.Replicas) * item.sign
		accumulate(core.ResourcePods, *resource.NewQuantity(n, resource.DecimalSI))
		for _, container := range item.d.Spec.Template.Spec.Containers {
			for name, quota := range map[core.ResourceName]core.ResourceName{core.ResourceCPU: core.ResourceRequestsCPU, core.ResourceMemory: core.ResourceRequestsMemory} {
				q := container.Resources.Requests[name].DeepCopy()
				q.Mul(n)
				accumulate(quota, q)
			}
		}
	}
	return nil
}

func (m manager) checkQuotas(ctx context.Context, o Options, b requestBudget) error {
	for _, role := range []string{"order", "inventory"} {
		if err := b.add(probeDeployment(o, "verify-budget", role, o.Source), nil); err != nil {
			return err
		}
	}
	var namespaces []string
	for ns := range b {
		namespaces = append(namespaces, ns)
	}
	sort.Strings(namespaces)
	for _, ns := range namespaces {
		requests := b[ns]
		for k, v := range requests {
			if v.Sign() < 0 {
				requests[k] = resource.Quantity{}
			}
		}
		fmt.Fprintf(m.out, "Additional requests in %s (minimum, includes verification)  Pods %s  CPU %s  memory %s\n", ns, requests.Name(core.ResourcePods, resource.DecimalSI), requests.Name(core.ResourceRequestsCPU, resource.DecimalSI), requests.Name(core.ResourceRequestsMemory, resource.BinarySI))
		list, err := m.api(resourceID{"v1", "ResourceQuota", ns, ""}).List(ctx, metav1.ListOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if apierrors.IsForbidden(err) {
			if o.Profile == "production" {
				return fmt.Errorf("cannot review ResourceQuota in production namespace %s", ns)
			}
			fmt.Fprintf(m.out, "ResourceQuota unavailable in %s, check capacity separately\n", ns)
			continue
		}
		if err != nil {
			return err
		}
		for _, obj := range list.Items {
			var q core.ResourceQuota
			if err = runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &q); err != nil {
				return err
			}
			if len(q.Spec.Scopes) != 0 || q.Spec.ScopeSelector != nil {
				continue
			}
			for k, hard := range q.Status.Hard {
				key := k
				switch k {
				case core.ResourceCPU:
					key = core.ResourceRequestsCPU
				case core.ResourceMemory:
					key = core.ResourceRequestsMemory
				}
				want, ok := requests[key]
				if !ok || want.IsZero() {
					continue
				}
				left := hard.DeepCopy()
				left.Sub(q.Status.Used[k])
				if left.Cmp(want) < 0 {
					return fmt.Errorf("ResourceQuota %s/%s has %s %s free, need at least %s", ns, q.Name, left.String(), k, want.String())
				}
			}
		}
	}
	return nil
}
