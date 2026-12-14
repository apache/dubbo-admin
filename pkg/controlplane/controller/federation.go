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
	"net"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const (
	bridgeLease  = 45 * time.Second
	gatewayLabel = "dubbo.apache.org/east-west"
	bridgeLabel  = "dubbo.apache.org/federation"
)

var Exchanges = schema.GroupVersionResource{Group: Group, Version: Version, Resource: "dubboexchanges"}

// A grant pins the serving account. A delete and recreate with another account
// cannot inherit the previous service's cross-network permissions.
type Grant struct {
	Service string `json:"service"`
	Account string `json:"account"`
}
type Site struct {
	Cluster    string  `json:"cluster"`
	Network    string  `json:"network"`
	Namespace  string  `json:"namespace"`
	Gateway    string  `json:"gateway"`
	Management string  `json:"management"`
	Exports    []Grant `json:"exports"`
}

func (s Site) validate() error {
	for _, part := range []string{s.Cluster, s.Network, s.Namespace} {
		if len(validation.IsDNS1123Label(part)) != 0 {
			return fmt.Errorf("invalid federation scope")
		}
	}
	for _, addr := range []string{s.Gateway, s.Management} {
		value, err := netip.ParseAddrPort(addr)
		if err != nil || !value.Addr().IsGlobalUnicast() || value.Addr().Is4In6() || value.Addr().Zone() != "" || value.Port() == 0 {
			return fmt.Errorf("expected a routable, literal federation address and port")
		}
	}
	seen := map[string]bool{}
	for _, grant := range s.Exports {
		if seen[grant.Service] || len(grant.Service) > 54 || len(validation.IsDNS1035Label(grant.Service)) != 0 || len(validation.IsDNS1123Label(grant.Account)) != 0 {
			return fmt.Errorf("invalid or duplicate export grant in %s", s.Cluster)
		}
		seen[grant.Service] = true
	}
	return nil
}

type Link struct {
	Local   Site `json:"local"`
	Remote  Site `json:"remote"`
	Console bool `json:"console"`
}

func (l Link) Validate() error {
	if err := l.Local.validate(); err != nil {
		return err
	}
	if err := l.Remote.validate(); err != nil {
		return err
	}
	if l.Local.Network == l.Remote.Network || l.Local.Cluster == l.Remote.Cluster || l.Local.Gateway == l.Remote.Gateway || l.Local.Management == l.Remote.Management {
		return fmt.Errorf("require independent clusters, networks, gateways and management endpoints")
	}
	return nil
}

type Federation struct {
	Link
	Pull    func(context.Context) (Exchange, error)
	Forward func(context.Context, string, Operation) (json.RawMessage, error)
}

// Offer has no Pod UID, Pod IP or user-supplied resource specification. The
// recipient compiles resources locally using its own pinned grants and address.
type Offer struct {
	RouteName     string               `json:"routeName,omitempty"`
	Account       string               `json:"account"`
	Service       string               `json:"service"`
	Application   string               `json:"application"`
	Port          uint32               `json:"port"`
	Contracts     []workload.Contract  `json:"contracts"`
	Routes        []istio.GatewayRoute `json:"routes"`
	TimeoutMillis int64                `json:"timeoutMillis,omitempty"`
	MaxRequests   int32                `json:"maxRequests,omitempty"`
	Revision      int64                `json:"revision"`
}
type Exchange struct {
	Sender    string    `json:"sender"`
	Recipient string    `json:"recipient"`
	Network   string    `json:"network"`
	Gateway   string    `json:"gateway"`
	Issued    time.Time `json:"issued"`
	Offers    []Offer   `json:"offers"`
	Digest    string    `json:"digest"`
}

func (e Exchange) digest() string {
	e.Digest = ""
	raw, _ := json.Marshal(e)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
func (g Grant) gateway(site Site, consumer string, offer Offer) istio.GatewayImport {
	ip, port, _ := net.SplitHostPort(site.Gateway)
	n, _ := strconv.ParseUint(port, 10, 16)
	hash := sha256.Sum256([]byte(site.Cluster))
	return istio.GatewayImport{Name: fmt.Sprintf("%s-%x", g.Service, hash[:4]), Provider: site.Namespace, Consumer: consumer,
		Account: g.Account, GatewayIP: ip, GatewayPort: uint32(n), GatewaySelector: map[string]string{gatewayLabel: "true"},
		RouteName: offer.RouteName, ServicePort: offer.Port, TimeoutMillis: offer.TimeoutMillis, MaxRequests: offer.MaxRequests}
}

// Allocate integer percentages within each selected version. Reject precision
// loss instead of silently cutting off endpoints or changing a canary's weight.
func allocate(available []Instance, policy istio.Policy, port uint32) ([]istio.GatewayProvider, error) {
	var providers []Instance
	for _, instance := range available {
		if instance.Available {
			providers = append(providers, instance)
		}
	}
	result := []istio.GatewayProvider{}
	if len(providers) == 0 {
		return result, nil
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].UID < providers[j].UID })
	assign := func(members []Instance, percent int) error {
		if percent == 0 {
			return nil
		}
		if len(members) == 0 || len(members) > percent {
			return fmt.Errorf("cannot represent %d%% on %d available instances", percent, len(members))
		}
		for i, m := range members {
			weight := percent / len(members)
			if i < percent%len(members) {
				weight++
			}
			backendPort := m.Port
			if backendPort == 0 {
				backendPort = port
			}
			result = append(result, istio.GatewayProvider{UID: m.UID, IP: m.IP, Port: backendPort, Weight: weight})
		}
		return nil
	}
	if len(policy.Subsets) == 0 {
		err := assign(providers, 100)
		return result, err
	}
	for _, subset := range policy.Subsets {
		members := []Instance{}
		version := subset.Labels["version"]
		if len(subset.Labels) != 1 || version == "" {
			return nil, fmt.Errorf("only version subsets can be exported")
		}
		for _, p := range providers {
			if p.Version == version {
				members = append(members, p)
			}
		}
		if err := assign(members, int(subset.Weight)); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (f *Federation) publish(now time.Time, views []ServiceView) (Exchange, []map[string]any, error) {
	e := Exchange{Sender: f.Local.Cluster, Recipient: f.Remote.Cluster, Network: f.Local.Network, Gateway: f.Local.Gateway, Issued: now, Offers: []Offer{}}
	var resources []map[string]any
	var rejected []error
	for _, g := range f.Local.Exports {
		for _, v := range views {
			if g.Service != v.Binding.Name {
				continue
			}
			if v.Error != "" {
				rejected = append(rejected, fmt.Errorf("export source %s unavailable", g.Service))
				continue
			}
			if v.Binding.Source.ClusterID != f.Local.Cluster || v.Binding.Namespace != f.Local.Namespace || v.Binding.Source.Network != f.Local.Network {
				rejected = append(rejected, fmt.Errorf("unexpected export source for %s", g.Service))
				continue
			}
			policy := v.Binding.Policy
			offer := Offer{RouteName: v.Binding.RouteName, Account: g.Account, Service: g.Service, Application: v.Application, Contracts: v.Contracts, Port: v.Binding.ServicePort, Revision: v.Policy.Current.Number,
				TimeoutMillis: policy.TimeoutMillis, MaxRequests: policy.MaxRequests}
			gateway := g.gateway(f.Local, f.Remote.Namespace, offer)
			if len(v.Binding.ServerIdentity) != 1 || v.Binding.ServerIdentity[0] != gateway.Identity() {
				continue
			}
			var err error
			gateway.Providers, err = allocate(v.Instances, policy, offer.Port)
			if err != nil {
				rejected = append(rejected, fmt.Errorf("export %s: %w", g.Service, err))
				continue
			}
			if len(gateway.Providers) == 0 || len(offer.Contracts) == 0 {
				continue
			}
			plan, err := istio.CompileGatewayPlan(gateway)
			if err != nil {
				rejected = append(rejected, fmt.Errorf("export %s: %w", g.Service, err))
				continue
			}
			offer.Routes = plan.Routes
			resources = append(resources, plan.Provider...)
			e.Offers = append(e.Offers, offer)
		}
	}
	e.Digest = e.digest()
	return e, resources, errors.Join(rejected...)
}

func (f *Federation) consume(now time.Time, e Exchange) ([]workload.Binding, []map[string]any, error) {
	if e.Sender != f.Remote.Cluster || e.Recipient != f.Local.Cluster || e.Network != f.Remote.Network || e.Gateway != f.Remote.Gateway ||
		e.Offers == nil || e.Digest != e.digest() || e.Issued.After(now.Add(5*time.Second)) || !now.Before(e.Issued.Add(bridgeLease)) {
		return nil, nil, fmt.Errorf("stale, invalid or unauthorized federation snapshot")
	}
	permitted := map[string]Grant{}
	for _, grant := range f.Remote.Exports {
		permitted[grant.Service] = grant
	}
	var bindings []workload.Binding
	var resources []map[string]any
	for _, offer := range e.Offers {
		grant, ok := permitted[offer.Service]
		if !ok || offer.Account != grant.Account || len(offer.Routes) == 0 || len(offer.Contracts) == 0 || offer.Revision < 0 {
			return nil, nil, fmt.Errorf("unknown or duplicate service export")
		}
		delete(permitted, offer.Service)
		d := workload.Declaration{Application: offer.Application, Port: int32(offer.Port), Providers: offer.Contracts}
		data, _ := json.Marshal(d)
		if _, err := workload.Parse(data); err != nil {
			return nil, nil, err
		}
		gateway := grant.gateway(f.Remote, f.Local.Namespace, offer)
		compiled, err := istio.CompileImport(gateway, offer.Routes)
		if err != nil {
			return nil, nil, err
		}
		resources = append(resources, compiled...)
		for _, contract := range offer.Contracts {
			bindings = append(bindings, workload.Binding{Contract: contract, Application: offer.Application,
				Target: fmt.Sprintf("tri://%s:%d", gateway.Host(), offer.Port), GatewayAddress: e.Gateway, GatewayIdentity: gateway.Identity()})
		}
	}
	return bindings, resources, nil
}

func (p *Platform) bridgeRecord(ctx context.Context, side string) (*unstructured.Unstructured, Exchange, error) {
	var e Exchange
	obj, err := p.Dynamic.Resource(Exchanges).Namespace(p.Namespace).Get(ctx, side, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, e, nil
	}
	if err != nil {
		return nil, e, err
	}
	if obj.GetLabels()[manager] != controllerName || obj.GetLabels()[InstallationLabel] != p.Installation || obj.GetDeletionTimestamp() != nil {
		return nil, e, fmt.Errorf("exchange object is not controlled")
	}
	data, err := json.Marshal(obj.Object["spec"])
	if err != nil {
		return nil, e, err
	}
	if err = workload.Decode(bytes.NewReader(data), &e); err != nil || e.Digest != e.digest() {
		return nil, e, fmt.Errorf("invalid stored exchange")
	}
	return obj, e, nil
}

func (p *Platform) storeBridge(ctx context.Context, side string, next Exchange) error {
	obj, prev, err := p.bridgeRecord(ctx, side)
	if err != nil {
		return err
	}
	if obj != nil {
		if prev.Digest == next.Digest {
			return nil
		}
		if !next.Issued.After(prev.Issued) {
			return fmt.Errorf("out-of-order exchange")
		}
	}
	client := p.Dynamic.Resource(Exchanges).Namespace(p.Namespace)
	create := obj == nil
	if create {
		obj = &unstructured.Unstructured{Object: map[string]any{"apiVersion": Group + "/" + Version, "kind": "DubboExchange"}}
		obj.SetName(side)
		obj.SetNamespace(p.Namespace)
		obj.SetLabels(map[string]string{manager: controllerName, InstallationLabel: p.Installation})
	}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > workload.MaxBytes {
		return fmt.Errorf("oversized exchange")
	}
	var spec map[string]any
	if err = json.Unmarshal(raw, &spec); err != nil {
		return err
	}
	obj.Object["spec"] = spec
	if create {
		_, err = client.Create(ctx, obj, metav1.CreateOptions{})
	} else {
		_, err = client.Update(ctx, obj, metav1.UpdateOptions{})
	}
	return err
}

func (p *Platform) bridgeDiff(ctx context.Context, side string, desired []map[string]any) ([]change, []change, error) {
	owner := map[string]string{manager: controllerName, bridgeLabel: side}
	if p.Installation != "" {
		owner[InstallationLabel] = p.Installation
	}
	for _, obj := range desired {
		obj["metadata"].(map[string]any)["labels"] = owner
	}
	t := target{client: p.Dynamic, namespace: p.Namespace, owner: owner, desired: desired}
	return t.diff(ctx)
}
func commitChanges(ctx context.Context, items []change) error {
	for _, op := range items {
		if err := op.commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (p *Platform) exportServices(ctx context.Context, views []ServiceView) error {
	link, err := p.effectiveLink(ctx)
	if err != nil {
		return err
	}
	// Invalid exports are excluded from the new snapshot and the gateway.
	// Commit the valid set before reporting them to the rate-limited queue.
	next, desired, rejected := link.publish(p.now(), views)
	// Renew a healthy, unchanged exchange every third of its lease.
	// Publishing each heartbeat would cause writes in both clusters.
	if obj, prev, readErr := p.bridgeRecord(ctx, "export"); readErr != nil {
		return readErr
	} else if obj != nil && prev.Issued.After(next.Issued.Add(-bridgeLease/3)) && !prev.Issued.After(next.Issued) {
		candidate := next
		candidate.Issued = prev.Issued
		if candidate.digest() == prev.Digest {
			next = prev
		}
	}
	writes, removes, err := p.bridgeDiff(ctx, "export", desired)
	if err != nil {
		return err
	}
	if err = commitChanges(ctx, writes); err != nil {
		return err
	}
	if err = p.storeBridge(ctx, "export", next); err != nil {
		return err
	}
	return errors.Join(rejected, commitChanges(ctx, removes))
}
func (p *Platform) importServices(ctx context.Context) error {
	f, err := p.effectiveLink(ctx)
	if err != nil {
		return err
	}
	now := p.now()
	live, old, err := p.bridgeRecord(ctx, "import")
	if err != nil {
		return err
	}
	next, fetchErr := f.Pull(ctx)
	_, desired, validationErr := f.consume(now, next)
	if fetchErr == nil {
		fetchErr = validationErr
	}
	if fetchErr == nil && live != nil && old.Digest != next.Digest && !next.Issued.After(old.Issued) {
		fetchErr = fmt.Errorf("out-of-order exchange")
	}
	if fetchErr != nil {
		if live != nil {
			if _, _, err := f.consume(now, old); err == nil {
				return fetchErr
			}
		}
		_, removes, diffErr := p.bridgeDiff(ctx, "import", nil)
		if diffErr != nil {
			return errors.Join(fetchErr, diffErr)
		}
		return errors.Join(fetchErr, commitChanges(ctx, removes))
	}
	writes, removes, err := p.bridgeDiff(ctx, "import", desired)
	if err != nil {
		return err
	}
	if err = commitChanges(ctx, writes); err != nil {
		return err
	}
	if err = p.storeBridge(ctx, "import", next); err != nil {
		return err
	}
	return commitChanges(ctx, removes)
}
func (p *Platform) imported(ctx context.Context) ([]workload.Binding, error) {
	if p.Federation == nil {
		return nil, nil
	}
	obj, e, err := p.bridgeRecord(ctx, "import")
	if err != nil || obj == nil {
		return nil, err
	}
	f, err := p.effectiveLink(ctx)
	if err != nil {
		return nil, err
	}
	bindings, _, err := f.consume(p.now(), e)
	if err != nil {
		return nil, nil
	}
	return bindings, nil
}

const ProbeAccess = "dubbo-verify-access"

var probeService = regexp.MustCompile(`^inventory-verify-[a-f0-9]{12}$`)

// ProbeGrant is installed in both clusters for one short-lived, random service.
// It never widens the exports for a user deployment or a different account.
type ProbeGrant struct {
	Provider string    `json:"provider"`
	Consumer string    `json:"consumer"`
	Service  string    `json:"service"`
	Expires  time.Time `json:"expires"`
}

func (p *Platform) effectiveLink(ctx context.Context) (*Federation, error) {
	f := p.Federation
	if f == nil {
		return nil, fmt.Errorf("no federation configured")
	}
	cm, err := p.Kube.CoreV1().ConfigMaps(p.Namespace).Get(ctx, ProbeAccess, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	var grant ProbeGrant
	if cm.DeletionTimestamp != nil || cm.Labels[manager] != "dubbo-admin-installer" ||
		json.Unmarshal([]byte(cm.Data["grant.json"]), &grant) != nil || !probeService.MatchString(grant.Service) ||
		cm.CreationTimestamp.IsZero() || grant.Expires.After(cm.CreationTimestamp.Add(10*time.Minute)) || !p.now().Before(grant.Expires) {
		return f, nil
	}
	result := *f
	allowed := Grant{Service: grant.Service, Account: "dubbo-verify"}
	if grant.Provider == f.Local.Cluster && grant.Consumer == f.Remote.Cluster {
		result.Local.Exports = append(append([]Grant{}, f.Local.Exports...), allowed)
	} else if grant.Provider == f.Remote.Cluster && grant.Consumer == f.Local.Cluster {
		result.Remote.Exports = append(append([]Grant{}, f.Remote.Exports...), allowed)
	}
	return &result, nil
}
