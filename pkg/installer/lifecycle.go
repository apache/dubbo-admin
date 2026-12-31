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
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/csaupgrade"
	"k8s.io/utils/ptr"
)

const (
	stateName = "dubbo-installation"
	digestKey = "platform.dubbo.apache.org/desired-sha256"
)

type resourceID struct {
	API, Kind, Namespace, Name string
}

func identify(obj *unstructured.Unstructured) resourceID {
	return resourceID{obj.GetAPIVersion(), obj.GetKind(), obj.GetNamespace(), obj.GetName()}
}
func (r resourceID) String() string {
	return r.Kind + "/" + strings.TrimPrefix(r.Namespace+"/"+r.Name, "/")
}
func (r resourceID) object() *unstructured.Unstructured {
	u := new(unstructured.Unstructured)
	u.SetAPIVersion(r.API)
	u.SetKind(r.Kind)
	u.SetName(r.Name)
	if r.Namespace != "" {
		u.SetNamespace(r.Namespace)
	}
	return u
}
func (r resourceID) resource() schema.GroupVersionResource {
	gvr, _ := meta.UnsafeGuessKindToResource(schema.FromAPIVersionAndKind(r.API, r.Kind))
	if r.Kind == "Gateway" {
		gvr.Resource = "gateways"
	}
	return gvr
}

type installation struct {
	MeshRoot   string `json:"meshRoot,omitempty"`
	MeshIssuer string `json:"meshIssuer,omitempty"`
	Version    string
	Istio      string
	Phase      string
	Current    Options
	Previous   *Options
	Resources  []resourceID
}

type manager struct {
	client dynamic.Interface
	out    io.Writer
	system string
}

func (m manager) api(r resourceID) dynamic.ResourceInterface {
	resource := m.client.Resource(r.resource())
	if r.Namespace == "" {
		return resource
	}
	return resource.Namespace(r.Namespace)
}
func (m manager) get(ctx context.Context, r resourceID) (*unstructured.Unstructured, error) {
	obj, err := m.api(r).Get(ctx, r.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", r, err)
	}
	return obj, nil
}
func (m manager) owned(ctx context.Context, r resourceID) (*unstructured.Unstructured, error) {
	current, err := m.get(ctx, r)
	if err != nil {
		return nil, err
	}
	if current != nil && (current.GetLabels()[Owner] != m.system || current.GetDeletionTimestamp() != nil) {
		return nil, fmt.Errorf("%s is not owned by this installation or is terminating", r)
	}
	return current, nil
}
func (m manager) apply(ctx context.Context, obj *unstructured.Unstructured) error {
	r := identify(obj)
	live, err := m.owned(ctx, r)
	if err != nil {
		return err
	}
	desired := obj.DeepCopy()
	data, err := desired.MarshalJSON()
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if upToDate(live, desired, digest) {
		return nil
	}
	annotations := desired.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[digestKey] = digest
	desired.SetAnnotations(annotations)
	if live == nil {
		_, err = m.api(r).Create(ctx, desired, metav1.CreateOptions{FieldManager: ManagedBy})
	} else if r.Kind == "Namespace" {
		// Updates retain every unrelated label and namespace finalizer. The first
		// enrollment switches both selectors atomically after the webhook is ready.
		labs := live.GetLabels()
		if r.Name != m.system && desired.GetLabels()["dubbo.apache.org/enroll"] != "" {
			delete(labs, "istio-injection")
			delete(labs, "istio.io/rev")
		}
		for k, v := range desired.GetLabels() {
			labs[k] = v
		}
		live.SetLabels(labs)
		ann := live.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[digestKey] = digest
		live.SetAnnotations(ann)
		_, err = m.api(r).Update(ctx, live, metav1.UpdateOptions{FieldManager: ManagedBy})
	} else {
		// Create records an Update manager. SSA treats Apply as a different
		// owner even with the same name. Migrate only our own fields, with
		// the resourceVersion precondition, before the first changed apply.
		migration, migrationErr := csaupgrade.UpgradeManagedFieldsPatch(live, sets.New(ManagedBy), ManagedBy)
		if migrationErr != nil {
			return fmt.Errorf("prepare field migration for %s: %w", r, migrationErr)
		}
		if migration != nil {
			updated, err := m.api(r).Patch(ctx, r.Name, types.JSONPatchType, migration, metav1.PatchOptions{})
			if err != nil {
				return fmt.Errorf("migrate field ownership for %s: %w", r, err)
			}
			if updated.GetUID() != live.GetUID() || updated.GetDeletionTimestamp() != nil {
				return fmt.Errorf("resource changed during field migration for %s", r)
			}
			live = updated
		}
		desired.SetResourceVersion(live.GetResourceVersion())
		desired.SetUID(live.GetUID())
		data, err = desired.MarshalJSON()
		if err != nil {
			return err
		}
		_, err = m.api(r).Patch(ctx, r.Name, types.ApplyPatchType, data, metav1.PatchOptions{FieldManager: ManagedBy})
	}
	if err != nil {
		if r.Kind == "Secret" {
			return fmt.Errorf("write %s: %s", r, apierrors.ReasonForError(err))
		}
		return fmt.Errorf("write %s: %w", r, err)
	}
	fmt.Fprintf(m.out, "Applied %s\n", r)
	return nil
}

func (m manager) read(ctx context.Context) (*installation, error) {
	obj, err := m.owned(ctx, resourceID{"v1", "ConfigMap", m.system, stateName})
	if err != nil || obj == nil {
		return nil, err
	}
	raw, ok, _ := unstructured.NestedString(obj.Object, "data", "installation.json")
	var state installation
	if !ok || json.Unmarshal([]byte(raw), &state) != nil || state.Current.Namespace != m.system {
		return nil, fmt.Errorf("invalid installation state in %s/%s", m.system, stateName)
	}
	// Uninstall persists the memory default when updating a pre-store record.
	// Keep both cleanup phases readable across retries. Render still requires
	// shared storage for every multi-replica deployment, including rollback.
	allowMultiReplicaMemory := state.Current.Store.Type == "" || state.Phase == "Uninstalling" || state.Phase == "Uninstalled"
	state.Current.upgradeStoredDefaults()
	if state.Previous != nil {
		state.Previous.upgradeStoredDefaults()
	}
	if state.Current.validate(allowMultiReplicaMemory) != nil {
		return nil, fmt.Errorf("invalid installation state in %s/%s", m.system, stateName)
	}
	return &state, nil
}
func (m manager) save(ctx context.Context, state installation) error {
	obj := resourceID{"v1", "ConfigMap", m.system, stateName}.object()
	mark(obj, state.Current, "installer")
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	obj.Object["data"] = map[string]any{"installation.json": string(raw)}
	live, err := m.owned(ctx, identify(obj))
	if err != nil {
		return err
	}
	if live != nil {
		obj.SetResourceVersion(live.GetResourceVersion())
		_, err = m.api(identify(obj)).Update(ctx, obj, metav1.UpdateOptions{})
		return err
	}
	return m.apply(ctx, obj)
}

func (m manager) credentials(ctx context.Context, o Options) (Secrets, error) {
	s, err := m.controllerCredentials(ctx, o, time.Now())
	if err != nil {
		return s, err
	}
	keys := map[string]map[string]*string{
		"dubbo-admin-config": {"password": &s.Password, "session": &s.Session},
	}
	if o.Nacos.Mode == "managed" {
		keys["dubbo-nacos-identity"] = map[string]*string{"NACOS_AUTH_TOKEN": &s.NacosToken, "NACOS_AUTH_IDENTITY_VALUE": &s.NacosIdentity}
	}
	if o.Grafana.Mode == "managed" {
		keys["dubbo-grafana-auth"] = map[string]*string{"password": &s.GrafanaPassword}
	}
	for name, values := range keys {
		obj, err := m.owned(ctx, resourceID{"v1", "Secret", m.system, name})
		if err != nil {
			return s, err
		}
		if obj == nil {
			continue
		}
		for key, ptr := range values {
			value, ok, _ := unstructured.NestedString(obj.Object, "data", key)
			if !ok || value == "" {
				return s, fmt.Errorf("missing field %s in existing %s", key, name)
			}
			raw, err := base64.StdEncoding.DecodeString(value)
			if err != nil {
				return s, fmt.Errorf("invalid credential in %s", name)
			}
			*ptr = string(raw)
		}
	}
	if err := m.readAccess(ctx, o, &s); err != nil {
		return Secrets{}, err
	}
	return s, nil
}
func (m manager) preflight(ctx context.Context, next installation, objects []*unstructured.Unstructured) error {
	o := next.Current
	for _, id := range next.obsoleteResources() {
		if _, err := m.owned(ctx, id); err != nil {
			return err
		}
	}
	if o.Console.Host != "" {
		if err := m.checkIngress(ctx, o); err != nil {
			return err
		}
	}
	if o.Istio.ExistingNamespace {
		ns, err := m.get(ctx, resourceID{"v1", "Namespace", "", o.Istio.Namespace})
		if err != nil {
			return err
		}
		if ns == nil || ns.GetDeletionTimestamp() != nil || ns.GetLabels()["istio-injection"] == "enabled" || ns.GetLabels()["istio.io/rev"] != "" {
			return fmt.Errorf("expected pre-created Istio namespace %s without injection", o.Istio.Namespace)
		}
	}
	if o.ExistingNamespaces {
		for _, name := range []string{o.Namespace, o.Apps} {
			ns, err := m.get(ctx, resourceID{"v1", "Namespace", "", name})
			if err != nil {
				return err
			}
			if ns == nil || ns.GetDeletionTimestamp() != nil {
				return fmt.Errorf("expected pre-created namespace %s", name)
			}
			labels := ns.GetLabels()
			if name == o.Namespace {
				if labels["istio-injection"] != "disabled" || labels["istio.io/rev"] != "" {
					return fmt.Errorf("disable Istio injection in %s", name)
				}
				continue
			}
			rightInjection := labels["istio-injection"] == "enabled" && labels["istio.io/rev"] == ""
			if o.Istio.Revision != "" {
				rightInjection = labels["istio.io/rev"] == o.Istio.Revision && labels["istio-injection"] == ""
			}
			if labels["dubbo.apache.org/enroll"] != o.Namespace || !rightInjection {
				return fmt.Errorf("namespace %s must explicitly opt into this installation and Istio revision", name)
			}
		}
	}
	if o.Istio.Mode == "existing" {
		name := "istiod"
		if o.Istio.Revision != "" {
			name += "-" + o.Istio.Revision
		}
		d, err := m.get(ctx, resourceID{"apps/v1", "Deployment", o.Istio.Namespace, name})
		if err != nil {
			return err
		}
		if d == nil || !ready(d) {
			return fmt.Errorf("existing Istiod %s/%s must be available", o.Istio.Namespace, name)
		}
		containers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "containers")
		found := false
		for _, c := range containers {
			image, _, _ := unstructured.NestedString(c.(map[string]any), "image")
			tag, _, _ := strings.Cut(image, "@")
			if c.(map[string]any)["name"] == "discovery" && strings.HasSuffix(tag, ":"+IstioVersion) {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("expected existing Istiod %s", IstioVersion)
		}
		if err := m.checkInjector(ctx, o, name); err != nil {
			return err
		}
		crds := []string{"serviceentries.networking.istio.io", "destinationrules.networking.istio.io", "virtualservices.networking.istio.io", "peerauthentications.security.istio.io"}
		if o.Federation != nil {
			crds = append(crds, "gateways.networking.istio.io")
		}
		for _, crd := range crds {
			obj, err := m.get(ctx, resourceID{"apiextensions.k8s.io/v1", "CustomResourceDefinition", "", crd})
			if err != nil {
				return err
			}
			if obj == nil || !ready(obj) {
				return fmt.Errorf("missing established Istio CRD %s", crd)
			}
		}
	}
	if secret := o.Store.Secret; secret != "" {
		obj, err := m.get(ctx, resourceID{"v1", "Secret", o.Namespace, secret})
		if err != nil {
			return err
		}
		var value string
		if obj != nil {
			value, _, _ = unstructured.NestedString(obj.Object, "data", "DUBBO_ADMIN_STORE_ADDRESS")
		}
		dsn, err := base64.StdEncoding.DecodeString(value)
		if err != nil || strings.TrimSpace(string(dsn)) == "" {
			return fmt.Errorf("missing DUBBO_ADMIN_STORE_ADDRESS in store Secret %s/%s", o.Namespace, secret)
		}
	}
	if secret := o.MetadataCenter.Secret; secret != "" {
		backend, err := o.reportBackend()
		if err != nil {
			return err
		}
		obj, err := m.get(ctx, resourceID{"v1", "Secret", o.Apps, secret})
		if err != nil {
			return err
		}
		if obj == nil {
			return fmt.Errorf("missing metadata Secret %s/%s", o.Apps, secret)
		}
		for _, suffix := range []string{"_USERNAME", "_PASSWORD"} {
			key := strings.ToUpper(backend) + suffix
			if value, _, _ := unstructured.NestedString(obj.Object, "data", key); value == "" {
				return fmt.Errorf("missing %s in metadata Secret %s/%s", key, o.Apps, secret)
			}
		}
	}
	zkCredentials := map[string]string{}
	for _, pair := range []struct{ namespace, secret string }{
		{o.Namespace, o.Zookeeper.Secret}, {o.Namespace, o.Zookeeper.XDSSecret}, {o.Apps, o.Zookeeper.XDSSecret},
	} {
		if pair.secret == "" {
			continue
		}
		obj, err := m.get(ctx, resourceID{"v1", "Secret", pair.namespace, pair.secret})
		if err != nil {
			return err
		}
		if obj == nil {
			return fmt.Errorf("missing ZooKeeper Secret %s/%s", pair.namespace, pair.secret)
		}
		for _, key := range []string{"ZOOKEEPER_USERNAME", "ZOOKEEPER_PASSWORD"} {
			value, _, _ := unstructured.NestedString(obj.Object, "data", key)
			if value == "" {
				return fmt.Errorf("missing %s in ZooKeeper Secret %s/%s", key, pair.namespace, pair.secret)
			}
			if pair.secret == o.Zookeeper.XDSSecret {
				if previous := zkCredentials[key]; previous != "" && previous != value {
					return fmt.Errorf("ZooKeeper xDS credentials differ between %s and %s", o.Namespace, o.Apps)
				}
				zkCredentials[key] = value
			}
		}
	}
	for _, name := range []string{o.Nacos.Secret, o.Images.PullSecret} {
		if name == "" {
			continue
		}
		namespaces := []string{o.Namespace, o.Apps}
		if name == o.Images.PullSecret && o.Istio.Mode == "managed" {
			namespaces = append(namespaces, o.Istio.Namespace)
		}
		for _, ns := range namespaces {
			obj, err := m.get(ctx, resourceID{"v1", "Secret", ns, name})
			if err != nil {
				return err
			}
			if obj == nil {
				return fmt.Errorf("missing referenced Secret %s/%s", ns, name)
			}
			if name == o.Images.PullSecret && obj.Object["type"] != "kubernetes.io/dockerconfigjson" && obj.Object["type"] != "kubernetes.io/dockercfg" {
				return fmt.Errorf("invalid image pull Secret %s/%s", ns, name)
			}
			if name == o.Nacos.Secret {
				for _, k := range []string{"NACOS_USERNAME", "NACOS_PASSWORD"} {
					v, _, _ := unstructured.NestedString(obj.Object, "data", k)
					if v == "" {
						return fmt.Errorf("missing %s in %s/%s", k, ns, name)
					}
				}
			}
		}
	}
	budget := requestBudget{}
	var create, update, reuse int
	for _, obj := range objects {
		r := identify(obj)
		live, err := m.owned(ctx, r)
		if err != nil {
			return err
		}
		if err = budget.add(obj, live); err != nil {
			return err
		}
		if live == nil {
			create++
		} else {
			data, err := obj.MarshalJSON()
			if err != nil {
				return err
			}
			if upToDate(live, obj, fmt.Sprintf("%x", sha256.Sum256(data))) {
				reuse++
			} else {
				update++
			}
		}
		if live != nil && r.Kind == "CustomResourceDefinition" {
			versions, _, _ := unstructured.NestedStringSlice(live.Object, "status", "storedVersions")
			next, _, _ := unstructured.NestedSlice(obj.Object, "spec", "versions")
			for _, v := range versions {
				if !slices.ContainsFunc(next, func(item any) bool { return item.(map[string]any)["name"] == v }) {
					return fmt.Errorf("%s requires storage migration from %s", r, v)
				}
			}
		}
	}
	fmt.Fprintf(m.out, "Plan for %s  create %d  update %d  unchanged %d  Istio %s (%s)  Profile %s (replicas %d)\n", o.Cluster, create, update, reuse, o.Istio.Mode, IstioVersion, o.Profile, o.Replicas)
	fmt.Fprintf(m.out, "Source %s  Nacos %s  ZooKeeper %s (xDS=%t traditional=%t)  Prometheus %s  Grafana %s  Jaeger %s\n", o.Source, o.Nacos.Mode, o.Zookeeper.Mode, o.Zookeeper.XDS, o.Zookeeper.Traditional, o.Prometheus.Mode, o.Grafana.Mode, o.Jaeger.Mode)
	if err := m.permissions(ctx, next, objects); err != nil {
		return err
	}
	return m.checkQuotas(ctx, o, budget)
}

func ready(obj *unstructured.Unstructured) bool {
	if obj == nil {
		return false
	}
	switch obj.GetKind() {
	case "CustomResourceDefinition":
		conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
		for _, v := range conditions {
			c := v.(map[string]any)
			if c["type"] == "Established" && c["status"] == "True" {
				return true
			}
		}
		return false
	case "Deployment":
		desired, ok, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas")
		if !ok {
			desired = 1
		}
		observed, _, _ := unstructured.NestedInt64(obj.Object, "status", "observedGeneration")
		available, _, _ := unstructured.NestedInt64(obj.Object, "status", "availableReplicas")
		updated, _, _ := unstructured.NestedInt64(obj.Object, "status", "updatedReplicas")
		total, _, _ := unstructured.NestedInt64(obj.Object, "status", "replicas")
		return desired > 0 && observed >= obj.GetGeneration() && updated == desired && available == desired && total == desired
	}
	return true
}
func (m manager) await(ctx context.Context, r resourceID) error {
	err := wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		live, err := m.owned(ctx, r)
		return ready(live), err
	})
	if err != nil {
		return fmt.Errorf("waiting for %s: %w", r, err)
	}
	return nil
}

func stored(o Options) Options { o.Istio.Archive = ""; return o }
func plan(action string, o Options, prior *installation) (installation, error) {
	next := installation{Current: stored(o), Version: Release, Istio: IstioVersion, Phase: "Installing"}
	if prior == nil {
		if action != "install" {
			return next, fmt.Errorf("no installation in %s", o.Namespace)
		}
		return next, nil
	}
	old := prior.Current
	if (old.Federation == nil) != (o.Federation == nil) || old.ExistingNamespaces != o.ExistingNamespaces || old.Namespace != o.Namespace || old.Apps != o.Apps || old.Cluster != o.Cluster || old.Network != o.Network || old.Istio.Mode != o.Istio.Mode ||
		old.Istio.ExistingCACerts != o.Istio.ExistingCACerts || old.Istio.ExistingNamespace != o.Istio.ExistingNamespace || old.Istio.Namespace != o.Istio.Namespace || old.Istio.Revision != o.Istio.Revision || old.Nacos.Mode != o.Nacos.Mode || (old.Zookeeper.Mode == "managed") != (o.Zookeeper.Mode == "managed") {
		return next, fmt.Errorf("change of topology or dependency ownership requires explicit migration")
	}
	if prior.Version != Release {
		return next, fmt.Errorf("no supported Dubbo migration from %s to %s", prior.Version, Release)
	}
	if prior.Istio != IstioVersion {
		return next, fmt.Errorf("Istio version transition from %s not supported", prior.Istio)
	}
	same := reflect.DeepEqual(stored(o), old)
	if !same && action == "install" {
		return next, fmt.Errorf("configuration changed, use upgrade")
	}
	if same {
		next.Previous = prior.Previous
	} else {
		next.Previous = &old
	}
	return next, nil
}
func (m manager) install(ctx context.Context, action string, o Options, prior *installation) error {
	next, err := plan(action, o, prior)
	if err != nil {
		return err
	}
	secrets, err := m.credentials(ctx, o)
	if err != nil {
		return err
	}
	if err = m.useExternalCA(ctx, &next, prior, &secrets); err != nil {
		return err
	}
	objects, err := Render(ctx, o, secrets)
	if err != nil {
		return err
	}
	if err = m.preflight(ctx, next, objects); err != nil {
		return err
	}
	return m.deploy(ctx, next, objects)
}
func (m manager) deploy(ctx context.Context, next installation, objects []*unstructured.Unstructured) error {
	var err error
	for _, obj := range objects {
		next.Resources = append(next.Resources, identify(obj))
	}
	for _, obj := range objects {
		if obj.GetKind() == "Namespace" {
			if obj.GetName() == next.Current.Apps {
				live, err := m.owned(ctx, identify(obj))
				if err != nil {
					return err
				}
				if live != nil {
					continue
				}
				obj = obj.DeepCopy()
				lab := obj.GetLabels()
				delete(lab, "dubbo.apache.org/enroll")
				delete(lab, "istio.io/rev")
				lab["istio-injection"] = "disabled"
				obj.SetLabels(lab)
			}
			if err = m.apply(ctx, obj); err != nil {
				return err
			}
		}
	}
	if err = m.save(ctx, next); err != nil {
		return err
	}
	for step := 1; step <= 8; step++ {
		if step == 8 && !next.Current.ExistingNamespaces {
			for _, obj := range objects {
				if obj.GetKind() == "Namespace" && obj.GetName() == next.Current.Apps {
					if err = m.apply(ctx, obj); err != nil {
						return err
					}
				}
			}
		}
		for _, obj := range objects {
			if priority(obj) != step {
				continue
			}
			if err = m.apply(ctx, obj); err != nil {
				return err
			}
		}
		for _, obj := range objects {
			if priority(obj) == step && (obj.GetKind() == "CustomResourceDefinition" || obj.GetKind() == "Deployment") {
				if err = m.await(ctx, identify(obj)); err != nil {
					return err
				}
			}
		}
	}
	if err = m.removeObsoleteResources(ctx, next); err != nil {
		return err
	}
	next.Phase = "Ready"
	return m.save(ctx, next)
}

func (m manager) status(ctx context.Context, state *installation, diagnose bool) error {
	fmt.Fprintf(m.out, "%s  %s  Dubbo %s  Istio %s  %s\n", state.Current.Cluster, state.Current.Profile, state.Version, state.Istio, state.Phase)
	failed := 0
	if state.Current.Istio.ExistingCACerts {
		next := *state
		if err := m.useExternalCA(ctx, &next, state, &Secrets{}); err != nil {
			failed++
			fmt.Fprintf(m.out, "External Istio CA unavailable  %v\n", err)
		} else if next.MeshIssuer != state.MeshIssuer {
			failed++
			fmt.Fprintln(m.out, "External Istio CA changed. Reapply the installation to roll Istiod.")
		} else {
			fmt.Fprintln(m.out, "External Istio CA  Ready")
		}
	}
	for _, r := range state.Resources {
		obj, err := m.owned(ctx, r)
		if err != nil {
			return err
		}
		result := "Ready"
		if obj == nil {
			result = "Missing"
		} else if !ready(obj) {
			result = "Pending"
		}
		if obj != nil && r.Kind == "Secret" {
			result = certificateStatus(obj, time.Now())
		}
		if result != "Ready" {
			failed++
		}
		if result != "Ready" || r.Kind == "Deployment" || diagnose {
			fmt.Fprintf(m.out, "%s  %s\n", r, result)
		}
	}
	if failed != 0 || state.Phase != "Ready" {
		return fmt.Errorf("%d resources unavailable, phase %s", failed, state.Phase)
	}
	return nil
}

func (m manager) checkRemoval(ctx context.Context, state *installation) error {
	deployments := resourceID{"apps/v1", "Deployment", state.Current.Apps, ""}
	apps, err := m.api(deployments).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, d := range apps.Items {
		labels, _, _ := unstructured.NestedStringMap(d.Object, "spec", "template", "metadata", "labels")
		if labels["dubbo.apache.org/managed"] == "true" {
			return fmt.Errorf("unenroll managed deployment %s before uninstalling", d.GetName())
		}
	}
	pods, err := m.api(resourceID{"v1", "Pod", state.Current.Apps, ""}).List(ctx, metav1.ListOptions{LabelSelector: "dubbo.apache.org/managed=true", Limit: 1})
	if err != nil {
		return err
	}
	if len(pods.Items) != 0 {
		return fmt.Errorf("wait for managed Pods to exit before uninstalling")
	}
	for _, r := range state.Resources {
		if _, err := m.owned(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
func (m manager) uninstall(ctx context.Context, state *installation) error {
	err := m.checkRemoval(ctx, state)
	if err != nil {
		return err
	}
	state.Phase = "Uninstalling"
	if err = m.save(ctx, *state); err != nil {
		return err
	}
	if err = m.stopController(ctx, *state); err != nil {
		return err
	}
	if err = m.removeGenerated(ctx, state.Current); err != nil {
		return err
	}
	for i := len(state.Resources) - 1; i >= 0; i-- {
		r := state.Resources[i]
		switch r.Kind {
		case "Namespace":
			if r.Name == state.Current.Apps {
				obj, err := m.owned(ctx, r)
				if err != nil {
					return err
				}
				if obj != nil {
					labels := obj.GetLabels()
					delete(labels, "dubbo.apache.org/enroll")
					if state.Current.Istio.Revision != "" {
						delete(labels, "istio.io/rev")
					} else {
						delete(labels, "istio-injection")
					}
					obj.SetLabels(labels)
					annotations := obj.GetAnnotations()
					delete(annotations, digestKey)
					obj.SetAnnotations(annotations)
					if _, err = m.api(r).Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
						return err
					}
				}
			}
			continue
		case "CustomResourceDefinition", "Secret", "PersistentVolumeClaim":
			continue
		}
		obj, err := m.owned(ctx, r)
		if err != nil {
			return err
		}
		if obj == nil {
			continue
		}
		err = m.api(r).Delete(ctx, r.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr.To(obj.GetUID()), ResourceVersion: ptr.To(obj.GetResourceVersion())}})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete %s: %w", r, err)
		}
		fmt.Fprintf(m.out, "Removed %s\n", r)
	}
	state.Phase = "Uninstalled"
	return m.save(ctx, *state)
}

func upToDate(live, obj *unstructured.Unstructured, digest string) bool {
	return live != nil && live.GetAnnotations()[digestKey] == digest && containsDesired(live.Object, obj.Object)
}

func (m manager) removeObsoleteResources(ctx context.Context, next installation) error {
	for _, r := range next.obsoleteResources() {
		obj, err := m.owned(ctx, r)
		if err != nil {
			return err
		}
		if obj != nil {
			if err = m.deleteObject(ctx, r, obj); err != nil {
				return err
			}
		}
	}
	return nil
}

func (next installation) obsoleteResources() []resourceID {
	if next.Previous == nil {
		return nil
	}
	o := next.Current
	var ids []resourceID
	if next.Previous.Console.Host != "" && o.Console.Host == "" {
		ids = append(ids, resourceID{"networking.k8s.io/v1", "Ingress", o.Namespace, "dubbo-admin"})
	}
	// Mirror the separately owned resources of disabled demo components.
	// Credentials are preserved just as they are on uninstall.
	for _, component := range []struct {
		name          string
		before, after backend
	}{
		{"dubbo-prometheus", next.Previous.Prometheus, o.Prometheus},
		{"dubbo-grafana", next.Previous.Grafana, o.Grafana},
		{"dubbo-jaeger", next.Previous.Jaeger, o.Jaeger},
	} {
		if component.before.Mode != "managed" || component.after.Mode == "managed" {
			continue
		}
		name := component.name
		ids = append(ids, resourceID{"apps/v1", "Deployment", o.Namespace, name}, resourceID{"v1", "Service", o.Namespace, name})
		if name != "dubbo-jaeger" {
			ids = append(ids, resourceID{"v1", "ConfigMap", o.Namespace, name})
		}
		if name == "dubbo-grafana" {
			ids = append(ids, resourceID{"v1", "ConfigMap", o.Namespace, "dubbo-dashboards"})
		}
		if name == "dubbo-prometheus" {
			for _, ns := range []string{o.Apps, o.Namespace} {
				for _, k := range []string{"RoleBinding", "Role"} {
					ids = append(ids, resourceID{"rbac.authorization.k8s.io/v1", k, ns, "dubbo-monitor"})
				}
			}
		}
	}
	if next.Previous.Replicas < 2 || o.Replicas >= 2 {
		return ids
	}
	ids = append(ids, resourceID{"policy/v1", "PodDisruptionBudget", o.Namespace, "dubbo-controller"})
	if o.Federation == nil || o.Federation.Link.Console {
		ids = append(ids, resourceID{"policy/v1", "PodDisruptionBudget", o.Namespace, "dubbo-admin"})
	}
	if o.Federation != nil {
		ids = append(ids, resourceID{"policy/v1", "PodDisruptionBudget", o.Apps, "dubbo-eastwest"})
	}
	if o.Istio.Mode == "managed" {
		name := "istiod"
		if o.Istio.Revision != "" {
			name += "-" + o.Istio.Revision
		}
		ids = append(ids, resourceID{"policy/v1", "PodDisruptionBudget", o.Istio.Namespace, name})
	}
	return ids
}
