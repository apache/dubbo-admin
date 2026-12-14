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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

// A revision is immutable. Rollback appends a new revision instead of editing audit history.
type Revision struct {
	ApprovedBy string       `json:"approvedBy,omitempty"`
	InputHash  string       `json:"inputHash,omitempty"`
	Authority  string       `json:"authority,omitempty"`
	Number     int64        `json:"number"`
	Policy     istio.Policy `json:"policy"`
	Actor      string       `json:"actor"`
	Reason     string       `json:"reason"`
	Created    time.Time    `json:"created"`
	RequestID  string       `json:"requestId"`
	Digest     string       `json:"digest"`
}

type PolicyState struct {
	Reviews         []Review    `json:"reviews,omitempty"`
	ServiceUID      string      `json:"serviceUid"`
	Current         Revision    `json:"current"`
	History         []Revision  `json:"history"`
	Status          Publication `json:"status"`
	ResourceVersion string      `json:"-"`
}

type ResourceReceipt struct {
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	Digest          string `json:"digest"`
}

type Publication struct {
	Resources []ResourceReceipt `json:"resources,omitempty"`
	Observed  int64             `json:"observed"`
	State     string            `json:"state"`
	Digest    string            `json:"digest"`
	Detail    string            `json:"detail,omitempty"`
}

type ChangeRequest struct {
	Authority string        `json:"authority,omitempty"`
	Expected  int64         `json:"expected"`
	Policy    *istio.Policy `json:"policy,omitempty"`
	Rollback  *int64        `json:"rollback,omitempty"`
	Reason    string        `json:"reason"`
	Digest    string        `json:"digest,omitempty"`
	RequestID string        `json:"requestId,omitempty"`
}

type Proposal struct {
	Gateway    *Projection    `json:"gateway,omitempty"`
	Authority  string         `json:"authority,omitempty"`
	ServiceUID string         `json:"serviceUid"`
	Current    Revision       `json:"current"`
	Policy     istio.Policy   `json:"policy"`
	Preview    *istio.Preview `json:"preview"`
	Digest     string         `json:"digest"`
}

func (p *Platform) ReadPolicy(ctx context.Context, name, uid string) (PolicyState, error) {
	state := PolicyState{ServiceUID: uid, History: []Revision{}}
	obj, err := p.Dynamic.Resource(Policies).Namespace(p.Namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	return p.decodePolicy(obj, uid)
}

func (p *Platform) decodePolicy(obj *unstructured.Unstructured, uid string) (PolicyState, error) {
	state := PolicyState{ServiceUID: uid, History: []Revision{}}
	if obj == nil {
		return state, nil
	}
	if obj.GetLabels()[manager] != controllerName || obj.GetLabels()[InstallationLabel] != p.Installation || obj.GetDeletionTimestamp() != nil {
		return state, fmt.Errorf("policy has a different owner")
	}
	raw, err := json.Marshal(obj.Object["spec"])
	if err != nil {
		return state, err
	}
	var stored PolicyState
	if err := workload.Decode(bytes.NewReader(raw), &stored); err != nil {
		return state, err
	}
	if stored.ServiceUID != uid || uid == "" || !stored.HasIntent() {
		return state, fmt.Errorf("policy owner does not match live Service UID")
	}
	for i := range stored.Reviews {
		if r := &stored.Reviews[i]; r.State == "Pending" && !r.pending(p.now()) {
			r.State = "Expired"
		}
	}
	stored.ResourceVersion = obj.GetResourceVersion()
	if status := obj.Object["status"]; status != nil {
		data, err := json.Marshal(status)
		if err != nil {
			return state, err
		}
		if err := json.Unmarshal(data, &stored.Status); err != nil {
			return state, err
		}
	}
	return stored, nil
}

func (p *Platform) View(ctx context.Context, name string) (ServiceView, error) {
	d, err := p.directory(ctx)
	if err != nil {
		return ServiceView{}, err
	}
	svc := d.services[name]
	if svc == nil {
		svc = d.services["inbound-"+name]
	}
	if svc == nil || svc.Labels[manager] != controllerName || svc.Labels[workload.Service] != name {
		return ServiceView{}, fmt.Errorf("managed service %s not found", name)
	}
	return p.describe(ctx, d, svc)
}

// The route name survives a standard RDS round trip when the control
// plane preserves HTTP route names. Do not infer receipt from an unrelated ACK.
func routeName(uid string, number int64, policy istio.Policy) string {
	if number == 0 {
		return ""
	}
	return fmt.Sprintf("dubbo-%d-%s", number, fingerprint([]any{uid, number, policy})[:20])
}

func proposal(view ServiceView, req ChangeRequest) (Proposal, error) {
	var out Proposal
	if view.RegistryUnavailable() && !istio.IsDual(view.Binding.Source.Type) {
		return out, fmt.Errorf("%s snapshot unavailable", istio.RegistryFor(view.Binding.Source.Type))
	}
	if req.Expected != view.Policy.Current.Number {
		return out, fmt.Errorf("stale policy revision, reload the service")
	}
	if (req.Policy == nil) == (req.Rollback == nil) {
		return out, fmt.Errorf("specify either policy or rollback")
	}
	authority := req.Authority
	var policy istio.Policy
	if req.Policy != nil {
		policy = *req.Policy
	} else {
		if authority != "" {
			return out, fmt.Errorf("cannot override rollback authority")
		}
		found := false
		for _, r := range view.Policy.History {
			if r.Number == *req.Rollback {
				policy = r.Policy
				authority = r.Authority
				found = true
				break
			}
		}
		if !found {
			return out, fmt.Errorf("unknown rollback revision")
		}
	}
	if err := view.selectAuthority(authority, true); err != nil {
		return out, err
	}
	binding := view.Binding
	if binding.Source.Dual != nil {
		authority = binding.Source.Dual.Authority
	}
	binding.Policy = policy
	versions := map[string]bool{}
	for _, s := range binding.Policy.Subsets {
		if versions[s.Labels["version"]] {
			return out, fmt.Errorf("duplicate version subset")
		}
		versions[s.Labels["version"]] = true
		if len(s.Labels) != 1 || s.Labels["version"] == "" {
			return out, fmt.Errorf("managed subsets require a version label")
		}
		if s.Weight == 0 {
			continue
		}
		matched := false
		for _, instance := range view.Instances {
			if instance.Available && instance.Version == s.Labels["version"] {
				matched = true
				break
			}
		}
		if !matched {
			return out, fmt.Errorf("subset %s has no available provider", s.Name)
		}
	}
	binding.RouteName = routeName(view.UID, req.Expected+1, binding.Policy)
	preview, err := istio.Compile(binding)
	if err != nil {
		return out, err
	}
	// A changed SDK or a newly bound consumer invalidates an earlier preview.
	// Counters, ACK timestamps and transient connection state must not.
	var audience [][3]string
	for _, c := range view.Coverage.Clients {
		if req.Rollback == nil && !supportsManagedPolicy(c.SDKVersion, c.Capabilities) {
			return out, fmt.Errorf("cannot confirm Triple governance support on consumer %s", c.Application)
		}
		audience = append(audience, [3]string{c.UID, c.SDKVersion, c.Capabilities})
	}
	inputs := slices.Clone(view.Instances)
	for i := range inputs {
		inputs[i].Served = nil
	}
	sum, err := json.Marshal([]any{view.UID, req.Expected, req.Rollback, authority, preview, inputs, view.Consumers, audience})
	if err != nil {
		return out, err
	}
	return Proposal{Authority: authority, ServiceUID: view.UID, Current: view.Policy.Current, Policy: binding.Policy, Preview: preview, Digest: fmt.Sprintf("%x", sha256.Sum256(sum))}, nil
}

func (p *Platform) Preview(ctx context.Context, name string, req ChangeRequest) (Proposal, error) {
	view, err := p.View(ctx, name)
	if err != nil {
		return Proposal{}, err
	}
	return p.checkedProposal(ctx, view, req)
}

func (p *Platform) checkedProposal(ctx context.Context, view ServiceView, req ChangeRequest) (Proposal, error) {
	out, err := proposal(view, req)
	if err != nil {
		return Proposal{}, err
	}
	if p.Federation != nil {
		for _, grant := range p.Federation.Local.Exports {
			if grant.Service != view.Binding.Name {
				continue
			}
			if err := view.selectAuthority(out.Authority, true); err != nil {
				return Proposal{}, err
			}
			view.Binding.Policy = out.Policy
			view.Binding.RouteName = routeName(view.UID, req.Expected+1, out.Policy)
			view.Policy.Current.Number = req.Expected + 1
			planned, _, err := p.Federation.publish(p.now(), []ServiceView{view})
			if err != nil {
				return Proposal{}, err
			}
			if len(planned.Offers) != 1 {
				return Proposal{}, fmt.Errorf("unavailable export or provider identity mismatch")
			}
			offer := planned.Offers[0]
			out.Gateway = &Projection{Cluster: p.Federation.Remote.Cluster, Gateway: planned.Gateway, Service: offer.Service, Revision: offer.Revision, RouteName: offer.RouteName, Routes: len(offer.Routes)}
			out.Digest = fingerprint([]any{out.Digest, p.Federation.Link, offer})
		}
	}
	if _, _, err := p.serviceTarget(view, out.Preview).diff(ctx); err != nil {
		return Proposal{}, err
	}
	return out, nil
}

func (p *Platform) Publish(ctx context.Context, name, actor string, req ChangeRequest) (Revision, error) {
	return p.publish(ctx, name, actor, req, nil)
}

func (req ChangeRequest) validate(actor string) error {
	if strings.TrimSpace(actor) == "" || strings.TrimSpace(req.Reason) == "" || strings.TrimSpace(req.RequestID) == "" ||
		len(req.Reason) > 500 || len(req.RequestID) > 128 || len(req.Digest) != 64 {
		return fmt.Errorf("actor, reason, requestId and preview digest required")
	}
	return nil
}

func (p *Platform) publish(ctx context.Context, name, actor string, req ChangeRequest, approval *Decision) (Revision, error) {
	if err := req.validate(actor); err != nil {
		return Revision{}, err
	}
	view, err := p.View(ctx, name)
	if err != nil {
		return Revision{}, err
	}
	state := view.Policy
	approvedBy := ""
	if approval != nil {
		approvedBy = approval.Reviewer
	}
	for _, prior := range append(slices.Clone(state.History), state.Current) {
		if prior.RequestID == req.RequestID {
			if prior.Actor != actor || prior.Digest != req.Digest || prior.Reason != req.Reason || prior.ApprovedBy != approvedBy || prior.InputHash != "" && prior.InputHash != fingerprint(req) {
				return Revision{}, fmt.Errorf("requestId conflict")
			}
			return prior, nil
		}
	}
	if approval != nil {
		if _, err := state.decide(*approval, p.now()); err != nil {
			return Revision{}, err
		}
	} else {
		for _, r := range state.Reviews {
			if r.Request.RequestID == req.RequestID || r.pending(p.now()) {
				return Revision{}, fmt.Errorf("a review exists for this request or service")
			}
		}
	}
	out, err := p.checkedProposal(ctx, view, req)
	if err != nil {
		return Revision{}, err
	}
	if req.Digest != out.Digest {
		return Revision{}, fmt.Errorf("preview has changed, refresh before publishing")
	}
	state.History = append(state.History, state.Current)
	state.Current = Revision{ApprovedBy: approvedBy, InputHash: fingerprint(req), Authority: out.Authority, Number: req.Expected + 1, Policy: out.Policy, Actor: actor, Reason: req.Reason, Created: p.now(), RequestID: req.RequestID, Digest: out.Digest}
	if err := p.savePolicy(ctx, name, state); err != nil {
		return Revision{}, err
	}
	return state.Current, nil
}

func (p *Platform) savePolicy(ctx context.Context, name string, state PolicyState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > workload.MaxBytes {
		return fmt.Errorf("policy audit object requires archival")
	}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": Group + "/" + Version, "kind": "DubboPolicy",
		"metadata": map[string]any{"name": name, "namespace": p.Namespace}}}
	obj.SetLabels(map[string]string{manager: controllerName, InstallationLabel: p.Installation, workload.Service: name})
	spec := map[string]any{}
	if err := json.Unmarshal(data, &spec); err != nil {
		return err
	}
	delete(spec, "status")
	obj.Object["spec"] = spec
	client := p.Dynamic.Resource(Policies).Namespace(p.Namespace)
	if state.ResourceVersion == "" {
		_, err = client.Create(ctx, obj, metav1.CreateOptions{})
	} else {
		live, readErr := client.Get(ctx, name, metav1.GetOptions{})
		if readErr != nil {
			return readErr
		}
		if live.GetResourceVersion() != state.ResourceVersion {
			return fmt.Errorf("concurrent policy update")
		}
		live.Object["spec"] = spec
		_, err = client.Update(ctx, live, metav1.UpdateOptions{})
	}
	return err
}

func (p *Platform) ReconcileService(ctx context.Context, view ServiceView) error {
	state, err := readInventory(ctx, p.Dynamic, p.Namespace)
	if err != nil {
		return err
	}
	return p.reconcileService(ctx, view, state)
}

func (p *Platform) reconcileService(ctx context.Context, view ServiceView, state *inventorySnapshot) error {
	compiled, err := istio.Compile(view.Binding)
	if err != nil {
		return err
	}
	if view.Error != "" || view.UID == "" || view.Binding.Namespace != p.Namespace || view.Binding.Source.ClusterID != p.Cluster {
		return fmt.Errorf("incomplete service or wrong scope")
	}
	t := p.serviceTarget(view, compiled)
	if view.RegistryUnavailable() && view.Policy.Current.Authority != istio.SourceKubernetes {
		return errors.Join(fmt.Errorf("%s snapshot unavailable, retaining only live members of the previous snapshot", istio.RegistryFor(view.Binding.Source.Type)), t.pruneUnavailable(ctx, view, state))
	}
	writes, removes, err := t.changes(state)
	if err == nil {
		for _, op := range append(writes, removes...) {
			if err = op.commit(ctx); err != nil {
				break
			}
		}
	}
	if view.Policy.Current.Number == 0 {
		return err
	}
	publication := Publication{State: "Written", Observed: view.Policy.Current.Number, Digest: view.Policy.Current.Digest}
	if err == nil {
		// A LIST is a live read. Only modified resources need another
		// round trip after the write to obtain their new API identities.
		if len(writes) > 0 || len(removes) > 0 {
			state = nil
		}
		publication.Resources, err = t.receipts(ctx, state)
	}
	if err != nil {
		publication.State = "Failed"
		publication.Detail = err.Error()
	}
	if reflect.DeepEqual(publication, view.Policy.Status) {
		return err
	}
	client := p.Dynamic.Resource(Policies).Namespace(p.Namespace)
	obj, getErr := client.Get(ctx, view.Binding.Name, metav1.GetOptions{})
	if getErr != nil {
		return getErr
	}
	if obj.GetResourceVersion() != view.Policy.ResourceVersion {
		return fmt.Errorf("policy changed while applying")
	}
	data, _ := json.Marshal(publication)
	status := map[string]any{}
	if decodeErr := json.Unmarshal(data, &status); decodeErr != nil {
		return decodeErr
	}
	obj.Object["status"] = status
	if _, updateErr := client.UpdateStatus(ctx, obj, metav1.UpdateOptions{}); updateErr != nil {
		return updateErr
	}
	return err
}

func (p *Platform) ownedServiceTarget(view ServiceView) target {
	owner := map[string]string{manager: controllerName, workload.Service: view.Binding.Name, "dubbo.apache.org/service-uid": view.UID}
	if p.Installation != "" {
		owner[InstallationLabel] = p.Installation
	}
	return target{client: p.Dynamic, namespace: p.Namespace, owner: owner}
}

func (p *Platform) serviceTarget(view ServiceView, compiled *istio.Preview) target {
	t := p.ownedServiceTarget(view)
	for _, plan := range compiled.Plans {
		resource := plan.Resource.DeepCopy()
		resource.SetLabels(t.owner)
		serviceName := view.Binding.Name
		if istio.RegistryFor(view.Binding.Source.Type) != "" {
			serviceName = "inbound-" + serviceName
		}
		resource.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "Service", Name: serviceName, UID: types.UID(view.UID)}})
		t.desired = append(t.desired, resource.Object)
	}
	return t
}
