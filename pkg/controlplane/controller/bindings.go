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
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

var Bindings = schema.GroupVersionResource{Group: Group, Version: Version, Resource: "dubbobindings"}

// A mapping is scoped to the authenticated consumer workload and exact Dubbo
// contract. Resolving the same interface in another group never reuses a pin.
type Consumer struct {
	Service     string            `json:"service"`
	Application string            `json:"application"`
	Account     string            `json:"account"`
	Contract    workload.Contract `json:"contract"`
}
type Choice struct {
	ID          string `json:"id"`
	Target      string `json:"target"`
	Application string `json:"application"`
	Account     string `json:"account"`
}
type Assignment struct {
	Number  int64     `json:"number"`
	Mode    string    `json:"mode"`
	Choice  *Choice   `json:"choice,omitempty"`
	Reason  string    `json:"reason"`
	Actor   string    `json:"actor"`
	Created time.Time `json:"created"`
}
type Mapping struct {
	Consumer Consumer     `json:"consumer"`
	Current  Assignment   `json:"current"`
	History  []Assignment `json:"history"`
}
type MappingView struct {
	Mapping
	Resolved *Choice  `json:"resolved,omitempty"`
	Options  []Choice `json:"options"`
	State    string   `json:"state"`
	Digest   string   `json:"digest"`
}
type MappingChange struct {
	Consumer Consumer `json:"consumer"`
	Mode     string   `json:"mode"`
	Choice   string   `json:"choice,omitempty"`
	Digest   string   `json:"digest"`
	Reason   string   `json:"reason"`
}

func fingerprint(value any) string {
	data, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// MatchesName guards backup restoration against changing the consumer identity.
func (m Mapping) MatchesName(name string) bool { return m.Consumer.name() == name }

func (c Consumer) name() string { return "ref-" + fingerprint(c)[:48] }

func (r Record) consumer(ref workload.Contract) Consumer {
	return Consumer{Service: r.Service, Application: r.Declaration.Application, Account: r.Account, Contract: ref}
}

type mappingIndex struct {
	candidates map[Consumer][]string
	revisions  map[string]workload.RevisionSet
	options    map[workload.Contract][]Choice
	bindings   map[string]workload.Binding
	stored     map[Consumer]*unstructured.Unstructured
	mappings   map[Consumer]Mapping
}

func (m *mappingIndex) add(b workload.Binding, account, uid string) {
	// Gateway addresses may rotate. Authority is pinned by the imported logical
	// service and SPIFFE identity. Locally, a replacement Service requires a new pin.
	id := fingerprint([]string{b.Target, b.Application, account, uid})
	if _, ok := m.bindings[id]; !ok {
		m.bindings[id] = b
	}
	choice := Choice{ID: id, Target: b.Target, Application: b.Application, Account: account}
	if !slices.Contains(m.options[b.Contract], choice) {
		m.options[b.Contract] = append(m.options[b.Contract], choice)
	}
}

// Build one bounded hint per local Service. A rolling upgrade with old providers
// keeps the existing V1 lookup for the whole target. Membership changes invalidate
// consumers even if the set of revisions itself is unchanged (e.g. IP reuse).
func revisionSet(records []Record) (workload.RevisionSet, bool) {
	first := records[0]
	seen := map[string]bool{}
	members := make([]string, 0, len(records))
	var stamps map[string]string
	if len(records) <= 2048 {
		stamps = make(map[string]string, len(records))
	}
	for _, r := range records {
		d := r.Declaration
		if d.MetadataRevision == "" || d.Incarnation == "" || r.ServiceUID != first.ServiceUID ||
			r.Account != first.Account || d.Application != first.Declaration.Application || r.Source != first.Source {
			return workload.RevisionSet{}, false
		}
		seen[d.MetadataRevision] = true
		if len(seen) > 64 {
			return workload.RevisionSet{}, false
		}
		member := r.UID + "/" + d.Incarnation + "/" + d.MetadataRevision
		members = append(members, member+"/"+r.EndpointKey)
		if stamps != nil {
			if r.EndpointKey == "" || stamps[r.EndpointKey] != "" {
				// Pre-upgrade CRD or overlapping leases on a reused address.
				stamps = nil
			} else {
				stamps[r.EndpointKey] = fingerprint(member)[:32]
			}
		}
	}
	sort.Strings(members)
	hint := workload.RevisionSet{Application: first.Declaration.Application, Generation: fingerprint([]any{first.ServiceUID, first.Account, members})}
	if stamps != nil {
		hint.Members = stamps
		hint.Authority = fingerprint([]string{first.ServiceUID, first.Account, first.Source})
	}
	for rev := range seen {
		hint.Revisions = append(hint.Revisions, rev)
	}
	sort.Strings(hint.Revisions)
	return hint, true
}

func (p *Platform) mappingIndex(ctx context.Context, records []Record) (*mappingIndex, error) {
	m := &mappingIndex{
		options:    make(map[workload.Contract][]Choice),
		bindings:   make(map[string]workload.Binding),
		stored:     make(map[Consumer]*unstructured.Unstructured),
		mappings:   make(map[Consumer]Mapping),
		candidates: make(map[Consumer][]string),
		revisions:  make(map[string]workload.RevisionSet),
	}
	byTarget := make(map[string][]Record)
	for _, r := range records {
		// A conventional interface mapping is advisory. Replicas must agree
		// before it may disambiguate a managed contract for that caller.
		for _, ref := range r.Declaration.References {
			consumer := r.consumer(ref)
			apps := r.Declaration.MappingCandidates[ref.Interface]
			if previous, seen := m.candidates[consumer]; seen && !slices.Equal(previous, apps) {
				m.candidates[consumer] = nil
			} else {
				m.candidates[consumer] = apps
			}
		}
		if !r.Declaration.Ready || r.ServiceUID == "" || r.ServicePort == 0 {
			continue
		}
		target := fmt.Sprintf("tri://%s.%s.svc.cluster.local:%d", r.Service, p.Namespace, r.ServicePort)
		byTarget[target] = append(byTarget[target], r)
		for _, c := range r.Declaration.Providers {
			m.add(workload.Binding{Contract: c, Application: r.Declaration.Application, Target: target}, r.Account, r.ServiceUID)
		}
	}
	for target, records := range byTarget {
		if hint, ok := revisionSet(records); ok {
			m.revisions[target] = hint
		}
	}
	remote, err := p.imported(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range remote {
		m.add(b, b.GatewayIdentity, "")
	}
	for _, opts := range m.options {
		sort.Slice(opts, func(i, j int) bool { return opts[i].ID < opts[j].ID })
	}
	list, err := p.Dynamic.Resource(Bindings).Namespace(p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for i := range list.Items {
		obj := &list.Items[i]
		raw, err := json.Marshal(obj.Object["spec"])
		if err != nil {
			return nil, err
		}
		var entry Mapping
		if err = json.Unmarshal(raw, &entry); err != nil || obj.GetLabels()[manager] != controllerName || obj.GetLabels()[InstallationLabel] != p.Installation || entry.Consumer.name() != obj.GetName() || obj.GetDeletionTimestamp() != nil || entry.Current.Number < 1 {
			return nil, fmt.Errorf("invalid or unowned binding %s", obj.GetName())
		}
		m.mappings[entry.Consumer] = entry
		m.stored[entry.Consumer] = obj
	}
	return m, nil
}

func (m *mappingIndex) selectTarget(c Consumer) (*workload.Binding, string) {
	assignment := m.mappings[c].Current
	opts := m.options[c.Contract]
	var id string
	switch assignment.Mode {
	case "Auto", "":
		if len(opts) == 0 {
			return nil, "NoProvider"
		}
		if len(opts) == 1 {
			id = opts[0].ID
			break
		}
		// Never turn a registry application name into a host, select a
		// gateway, or override an operator's explicit Pin/Disabled choice.
		for _, opt := range opts {
			if m.bindings[opt.ID].GatewayIdentity != "" {
				return nil, "Ambiguous"
			}
			if slices.Contains(m.candidates[c], opt.Application) {
				if id != "" {
					return nil, "Ambiguous"
				}
				id = opt.ID
			}
		}
		if id == "" {
			return nil, "Ambiguous"
		}
	case "Pin":
		if assignment.Choice == nil || !slices.Contains(opts, *assignment.Choice) {
			return nil, "PinnedUnavailable"
		}
		id = assignment.Choice.ID
	default:
		return nil, "Disabled"
	}
	b := m.bindings[id]
	b.Contract = c.Contract
	return &b, "Resolved"
}

func (m *mappingIndex) resolve(r Record) workload.Snapshot {
	result := workload.Snapshot{Bindings: []workload.Binding{}, MetadataProtocol: workload.RevisionProtocol}
	for _, ref := range r.Declaration.References {
		b, state := m.selectTarget(r.consumer(ref))
		if b != nil {
			result.Bindings = append(result.Bindings, *b)
			if hint, ok := m.revisions[b.Target]; ok && b.GatewayIdentity == "" && hint.Application == b.Application {
				if result.MetadataRevisions == nil {
					result.MetadataRevisions = make(map[string]workload.RevisionSet)
				}
				result.MetadataRevisions[b.Target] = hint
			}
		} else {
			result.Unresolved = append(result.Unresolved, workload.Issue{Contract: ref, Reason: state})
		}
	}
	if len(result.MetadataRevisions) > 0 {
		// Leave room for the agent's capability acknowledgement. Shed per-member
		// hints first; oversized hints must never displace authoritative bindings.
		if raw, err := json.Marshal(result); err != nil || len(raw) >= workload.MaxBytes-128 {
			for key, hint := range result.MetadataRevisions {
				hint.Members = nil
				hint.Authority = ""
				result.MetadataRevisions[key] = hint
			}
			if raw, err = json.Marshal(result); err != nil || len(raw) >= workload.MaxBytes-128 {
				result.MetadataRevisions = nil
			}
		}
	}
	return result
}

func (p *Platform) mappings(ctx context.Context) ([]MappingView, *mappingIndex, error) {
	records, err := p.Records(ctx)
	if err != nil {
		return nil, nil, err
	}
	idx, err := p.mappingIndex(ctx, records)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range records {
		for _, ref := range r.Declaration.References {
			c := r.consumer(ref)
			if _, ok := idx.mappings[c]; !ok {
				idx.mappings[c] = Mapping{Consumer: c, Current: Assignment{Mode: "Auto"}, History: []Assignment{}}
			}
		}
	}
	views := []MappingView{}
	for c, entry := range idx.mappings {
		selected, state := idx.selectTarget(c)
		v := MappingView{Mapping: entry, Options: append([]Choice{}, idx.options[c.Contract]...), State: state}
		if selected != nil {
			for i, opt := range v.Options {
				if opt.Target == selected.Target && opt.Application == selected.Application {
					v.Resolved = &v.Options[i]
					break
				}
			}
		}
		v.Digest = fingerprint(v)
		views = append(views, v)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Consumer.name() < views[j].Consumer.name() })
	return views, idx, nil
}

func (p *Platform) Bind(ctx context.Context, actor string, change MappingChange) (Assignment, error) {
	var next Assignment
	if actor == "" || len(actor) > 256 || strings.TrimSpace(change.Reason) == "" || len(change.Reason) > 500 {
		return next, fmt.Errorf("binding requires actor and reason")
	}
	views, idx, err := p.mappings(ctx)
	if err != nil {
		return next, err
	}
	for _, v := range views {
		if v.Consumer != change.Consumer || v.Digest != change.Digest {
			continue
		}
		next = Assignment{Number: v.Current.Number + 1, Mode: change.Mode, Actor: actor, Reason: change.Reason, Created: p.now()}
		switch change.Mode {
		case "Auto", "Disabled":
			if change.Choice != "" {
				return Assignment{}, fmt.Errorf("unexpected target for binding mode")
			}
		case "Pin":
			for i := range v.Options {
				if v.Options[i].ID == change.Choice {
					next.Choice = &v.Options[i]
					break
				}
			}
			if next.Choice == nil {
				return Assignment{}, fmt.Errorf("target is not available for this contract")
			}
		default:
			return Assignment{}, fmt.Errorf("unknown binding mode")
		}
		entry := v.Mapping
		entry.History = append(entry.History, v.Current)
		entry.Current = next
		raw, err := json.Marshal(entry)
		if err != nil || len(raw) > workload.MaxBytes {
			return Assignment{}, fmt.Errorf("binding history requires archival")
		}
		spec := map[string]any{}
		if err = json.Unmarshal(raw, &spec); err != nil {
			return Assignment{}, err
		}
		client := p.Dynamic.Resource(Bindings).Namespace(p.Namespace)
		obj := idx.stored[v.Consumer]
		if obj == nil {
			obj = &unstructured.Unstructured{Object: map[string]any{"apiVersion": Group + "/" + Version, "kind": "DubboBinding", "spec": spec}}
			obj.SetNamespace(p.Namespace)
			obj.SetName(v.Consumer.name())
			obj.SetLabels(map[string]string{manager: controllerName, InstallationLabel: p.Installation})
			_, err = client.Create(ctx, obj, metav1.CreateOptions{})
		} else {
			obj.Object["spec"] = spec
			_, err = client.Update(ctx, obj, metav1.UpdateOptions{})
		}
		return next, err
	}
	return next, fmt.Errorf("binding or candidates changed, reload the catalog")
}
