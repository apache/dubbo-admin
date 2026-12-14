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
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

func (m manager) deleteObject(ctx context.Context, id resourceID, obj *unstructured.Unstructured) error {
	if obj.GetUID() == "" || obj.GetResourceVersion() == "" || obj.GetName() != id.Name || obj.GetNamespace() != id.Namespace {
		return fmt.Errorf("unknown identity for %s", id)
	}
	err := m.api(id).Delete(ctx, id.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr.To(obj.GetUID()), ResourceVersion: ptr.To(obj.GetResourceVersion())}, PropagationPolicy: ptr.To(metav1.DeletePropagationForeground)})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("remove %s: %w", id, err)
	}
	return nil
}

// Remove admission first, then stop the writer. Wait for foreground deletion
// before pruning its generated traffic resources, including peer imports.
func (m manager) stopController(ctx context.Context, state installation) error {
	for _, id := range []resourceID{
		{"admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration", "", state.Current.Namespace + "-dubbo-agent"},
		{"apps/v1", "Deployment", state.Current.Namespace, "dubbo-controller"},
	} {
		obj, err := m.owned(ctx, id)
		if err != nil {
			return err
		}
		if obj == nil {
			continue
		}
		if err = m.deleteObject(ctx, id, obj); err != nil {
			return err
		}
		if err = wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
			live, err := m.get(ctx, id)
			return live == nil, err
		}); err != nil {
			return err
		}
	}
	return nil
}

func (m manager) removeGenerated(ctx context.Context, o Options) error {
	selector := labels.SelectorFromSet(labels.Set{controller.InstallationLabel: o.Namespace, "app.kubernetes.io/managed-by": "dubbo-controller"})
	// Retain the Service identity with the policy history and pinned consumer
	// bindings. Recreating a Service with the same name must never inherit them.
	for _, kind := range []string{"VirtualService", "Gateway", "DestinationRule", "ServiceEntry"} {
		version := "networking.istio.io/v1"
		id := resourceID{version, kind, o.Apps, ""}
		list, err := m.api(id).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		for i := range list.Items {
			item := &list.Items[i]
			if !selector.Matches(labels.Set(item.GetLabels())) {
				continue
			}
			if item.GetLabels()["dubbo.apache.org/service"] == "" && item.GetLabels()["dubbo.apache.org/federation"] == "" {
				continue
			}
			id.Name = item.GetName()
			if err = m.deleteObject(ctx, id, item); err != nil {
				return err
			}
			fmt.Fprintf(m.out, "Removed %s\n", id)
		}
	}
	return nil
}
