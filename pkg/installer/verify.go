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
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/utils/ptr"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

const probeKey = "platform.dubbo.apache.org/probe"

func probeDeployment(o Options, group, role, source string) *unstructured.Unstructured {
	return scenarioDeployment(o, group, role, source, "consumer-first")
}
func scenarioDeployment(o Options, group, role, source, mode string) *unstructured.Unstructured {
	name := role + "-" + group
	r := resourceID{"apps/v1", "Deployment", o.Apps, name}
	obj := r.object()
	mark(obj, o, "probe")
	labels := obj.GetLabels()
	labels[probeKey] = group
	obj.SetLabels(labels)
	container := map[string]any{
		"name": role, "image": o.Images.Probe, "args": []any{role, name, group},
		"resources": map[string]any{"requests": map[string]any{"cpu": "100m", "memory": "256Mi"}},
	}
	if mode == "mutual" {
		// Readiness must describe local serving state without waiting on
		// another Pod. The verifier checks both directions via Admin.
		container["args"] = []any{"mutual-" + role, name, group}
		labels[probeKey+"-mutual"] = "true"
		obj.SetLabels(labels)
	} else if role == "order" {
		container["readinessProbe"] = map[string]any{"exec": map[string]any{"command": []any{"test", "-s", "/tmp/reservation"}}, "periodSeconds": int64(2)}
	}
	spec := map[string]any{"containers": []any{container}}
	if o.Images.PullSecret != "" {
		spec["imagePullSecrets"] = []any{map[string]any{"name": o.Images.PullSecret}}
	}
	obj.Object["spec"] = map[string]any{
		"replicas": int64(1),
		"selector": map[string]any{"matchLabels": map[string]any{"app": name}},
		"template": map[string]any{
			"metadata": map[string]any{"labels": map[string]any{"app": name, "version": "v1", "dubbo.apache.org/source": source, probeKey: group}},
			"spec":     spec,
		},
	}
	return obj
}

func (m manager) adminReplica(ctx context.Context, pod, deployment *unstructured.Unstructured) (bool, error) {
	ref := metav1.GetControllerOf(pod)
	if ref == nil || ref.APIVersion != "apps/v1" || ref.Kind != "ReplicaSet" || ref.UID == "" || ref.Name == "" {
		return false, nil
	}
	rs, err := m.get(ctx, resourceID{"apps/v1", "ReplicaSet", m.system, ref.Name})
	if err != nil || rs == nil || rs.GetDeletionTimestamp() != nil || rs.GetUID() != ref.UID {
		return false, err
	}
	parent := metav1.GetControllerOf(rs)
	return parent != nil && parent.Kind == "Deployment" && parent.APIVersion == "apps/v1" &&
		parent.Name == deployment.GetName() && parent.UID != "" && parent.UID == deployment.GetUID(), nil
}

// Open a loopback-only tunnel so the admin credential and its session never
// travel to an external URL or through a proxy selected by the environment.
func (m manager) console(ctx context.Context, cfg *rest.Config) (string, func(), error) {
	deployment, err := m.owned(ctx, resourceID{"apps/v1", "Deployment", m.system, "dubbo-admin"})
	if err != nil {
		return "", nil, err
	}
	if deployment == nil {
		return "", nil, fmt.Errorf("Admin Deployment is missing")
	}
	pods, err := m.api(resourceID{"v1", "Pod", m.system, ""}).List(ctx, metav1.ListOptions{LabelSelector: "app=dubbo-admin"})
	if err != nil {
		return "", nil, err
	}
	var name string
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.GetDeletionTimestamp() != nil {
			continue
		}
		conditions, _, _ := unstructured.NestedSlice(p.Object, "status", "conditions")
		for _, condition := range conditions {
			c := condition.(map[string]any)
			if c["type"] == "Ready" && c["status"] == "True" {
				owned, err := m.adminReplica(ctx, p, deployment)
				if err != nil {
					return "", nil, err
				}
				if owned {
					name = p.GetName()
				}
				break
			}
		}
		if name != "" {
			break
		}
	}
	if name == "" {
		return "", nil, fmt.Errorf("no ready Admin Pod")
	}
	transport, upgrade, err := spdy.RoundTripperFor(cfg)
	if err != nil {
		return "", nil, err
	}
	host, err := url.Parse(cfg.Host)
	if err != nil {
		return "", nil, err
	}
	endpoint := host.JoinPath("api/v1/namespaces", m.system, "pods", name, "portforward")
	dialer := spdy.NewDialer(upgrade, &http.Client{Transport: transport}, http.MethodPost, endpoint)
	stop, started := make(chan struct{}), make(chan struct{})
	forward, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, []string{"0:8888"}, stop, started, io.Discard, io.Discard)
	if err != nil {
		return "", nil, err
	}
	done := make(chan error, 1)
	go func() { done <- forward.ForwardPorts() }()
	closeTunnel := func() { close(stop) }
	select {
	case <-ctx.Done():
		closeTunnel()
		return "", nil, ctx.Err()
	case err := <-done:
		closeTunnel()
		return "", nil, fmt.Errorf("Admin port forward stopped: %v", err)
	case <-started:
	}
	ports, err := forward.GetPorts()
	if err != nil || len(ports) != 1 {
		closeTunnel()
		return "", nil, fmt.Errorf("Admin port forward unavailable")
	}
	return fmt.Sprintf("http://127.0.0.1:%d", ports[0].Local), closeTunnel, nil
}

func login(ctx context.Context, origin, password string) (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &http.Client{Jar: jar, Transport: &http.Transport{}, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := url.Values{"user": {"admin"}, "password": {password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v1/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Admin login unavailable")
	}
	defer resp.Body.Close()
	var result struct {
		Code string
		Data bool
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result) != nil || result.Code != "Success" || !result.Data || len(jar.Cookies(req.URL)) == 0 {
		return nil, fmt.Errorf("Admin login failed")
	}
	return c, nil
}

func catalogReady(ctx context.Context, c *http.Client, origin, cluster, group, source, backend string) (bool, error) {
	return directionReady(ctx, c, origin, cluster, source, "inventory-"+group, "order-"+group, backend)
}
func directionReady(ctx context.Context, c *http.Client, origin, cluster, source, provider, consumer, backend string) (bool, error) {
	services, err := readConsole[[]controller.ServiceView](ctx, c, origin, cluster, "services")
	if err != nil {
		return false, err
	}
	for _, svc := range services {
		if svc.Application != provider || svc.Error != "" || svc.Binding.Name != svc.Application || svc.Binding.Source.Type != source || svc.Binding.Source.ClusterID != cluster || !slices.Contains(svc.Consumers, consumer) {
			continue
		}
		for _, client := range svc.Coverage.Clients {
			if client.Application != consumer || client.State != "Ready" {
				continue
			}
			if client.Report == nil || client.Report.MetadataReads == nil {
				continue
			}
			reads := client.Report.MetadataReads
			if reads.Confirmed == 0 || (backend == "disabled" && reads.Direct == 0) || (backend != "disabled" && reads.Center == 0) {
				continue
			}
			for _, hit := range client.Hits {
				if hit.State != "Confirmed" {
					continue
				}
				for _, instance := range svc.Instances {
					if len(instance.MetadataRevision) == 32 && instance.Available && (source != "zookeeper" || instance.ZooKeeper) && instance.Pod == hit.Pod && hit.Pod != "" && instance.Served != nil && instance.Served.Successful > 0 {
						return true, nil
					}
				}
			}
		}
	}
	return false, nil
}

func (m manager) verify(ctx context.Context, cfg *rest.Config, o Options) error {
	return m.verifySites(ctx, cfg, o, []sitePlan{{manager: m, options: o}}, "consumer-first")
}
func startupModes(mode string) ([]string, error) {
	switch mode {
	case "", "consumer-first":
		return []string{"consumer-first"}, nil
	case "provider-first", "mutual":
		return []string{mode}, nil
	case "all":
		return []string{"consumer-first", "provider-first", "mutual"}, nil
	default:
		return nil, fmt.Errorf("invalid startup scenario %q", mode)
	}
}

func (m manager) verifySites(ctx context.Context, cfg *rest.Config, o Options, sites []sitePlan, startup string) error {
	modes, err := startupModes(startup)
	if err != nil {
		return err
	}
	return m.withConsole(ctx, cfg, func(client *http.Client, origin string) error {
		return m.runProbes(ctx, sites, modes, client, origin)
	})
}

func (m manager) withConsole(ctx context.Context, cfg *rest.Config, run func(*http.Client, string) error) error {
	origin, stop, err := m.console(ctx, cfg)
	if err != nil {
		return err
	}
	defer stop()
	secret, err := m.owned(ctx, resourceID{"v1", "Secret", m.system, "dubbo-admin-config"})
	if err != nil || secret == nil {
		return fmt.Errorf("Admin credentials unavailable")
	}
	raw, _, _ := unstructured.NestedString(secret.Object, "data", "password")
	password, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(password) == 0 {
		return fmt.Errorf("Admin credentials invalid")
	}
	client, err := login(ctx, origin, string(password))
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	fmt.Fprintln(m.out, "Admin login verified")
	return run(client, origin)
}
func (m manager) runProbes(ctx context.Context, sites []sitePlan, modes []string, client *http.Client, origin string) error {
	var err error
	for _, site := range sites {
		o := site.options
		sources := []string{"kubernetes"}
		if o.Nacos.Mode != "disabled" {
			sources = append(sources, "nacos")
		}
		if o.Zookeeper.XDS {
			sources = append(sources, "zookeeper")
		}
		for _, source := range sources {
			for _, mode := range modes {
				if err = site.manager.probe(ctx, o, source, client, origin, mode); err != nil {
					return fmt.Errorf("verify %s %s: %w", source, mode, err)
				}
			}
		}
	}
	if len(sites) == 2 {
		for i, provider := range sites {
			if err := crossProbe(ctx, provider, sites[1-i], client, origin); err != nil {
				return err
			}
		}
	}
	return nil
}

// Creating two Deployments in order does not guarantee their JVMs start in
// that order. Wait for the consumer's actual subscription, not Pod readiness
// (the latter deliberately depends on a successful RPC).
func (m manager) awaitSubscription(ctx context.Context, o Options, group string) error {
	name := "order-" + group
	api := m.api(resourceID{"platform.dubbo.apache.org/v1alpha1", "DubboWorkload", o.Apps, ""})
	err := wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		items, err := api.List(ctx, metav1.ListOptions{LabelSelector: "dubbo.apache.org/service=" + name + ",app.kubernetes.io/managed-by=dubbo-controller"})
		if err != nil {
			return false, err
		}
		for i := range items.Items {
			obj := &items.Items[i]
			data, err := json.Marshal(obj.Object["spec"])
			if err != nil {
				return false, err
			}
			var rec controller.Record
			if err = json.Unmarshal(data, &rec); err != nil {
				return false, err
			}
			d := rec.Declaration
			if obj.GetDeletionTimestamp() != nil || rec.UID != obj.GetName() || rec.Service != name ||
				!rec.Expires.After(time.Now()) || d.Application != name || !d.Started || d.Stopping {
				continue
			}
			for _, ref := range d.References {
				if ref.Group == group && ref.Protocol == "tri" {
					return true, nil
				}
			}
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for consumer subscription before starting inventory: %w", err)
	}
	return nil
}

func (m manager) probe(ctx context.Context, o Options, source string, client *http.Client, origin, mode string) (result error) {
	var nonce [6]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	group := fmt.Sprintf("verify-%x", nonce)
	var created []*unstructured.Unstructured
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()
		result = errors.Join(result, m.cleanup(cleanup, o, created, group, source))
	}()
	roles := []string{"order", "inventory"}
	if mode == "provider-first" {
		slices.Reverse(roles)
	}
	for _, role := range roles {
		dep := scenarioDeployment(o, group, role, source, mode)
		r := identify(dep)
		obj, err := m.api(r).Create(ctx, dep, metav1.CreateOptions{FieldManager: ManagedBy})
		if err != nil {
			return err
		}
		created = append(created, obj)
		if !injected(obj) {
			return fmt.Errorf("missing workload injection on %s", r)
		}
		if role == "order" && mode == "consumer-first" {
			if err = m.awaitSubscription(ctx, o, group); err != nil {
				return err
			}
		}
		if role == "inventory" && mode == "provider-first" {
			if err = m.await(ctx, r); err != nil {
				return err
			}
		}
	}
	for i := len(created) - 1; i >= 0; i-- {
		if err := m.await(ctx, identify(created[i])); err != nil {
			return err
		}
	}
	backend, err := o.reportBackend()
	if err != nil {
		return err
	}
	err = wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		ready, err := catalogReady(ctx, client, origin, o.Cluster, group, source, backend)
		if err != nil || !ready || mode != "mutual" {
			return ready, err
		}
		return directionReady(ctx, client, origin, o.Cluster, source, "order-"+group, "inventory-"+group, backend)
	})
	if err != nil {
		return fmt.Errorf("waiting for RPC receipts and revision reads in Admin (metadataCenter=%s): %w", backend, err)
	}
	fmt.Fprintf(m.out, "Verified %s %s RPCs and Admin evidence (%s, metadataCenter=%s)\n", source, mode, group, backend)
	return nil
}
func injected(dep *unstructured.Unstructured) bool {
	v, _, _ := unstructured.NestedString(dep.Object, "spec", "template", "metadata", "annotations", "inject.istio.io/templates")
	return v == "grpc-agent"
}
func (m manager) cleanup(ctx context.Context, o Options, created []*unstructured.Unstructured, group, source string) error {
	var failed []error
	for _, d := range created {
		r := identify(d)
		if d.GetUID() == "" || d.GetLabels()[probeKey] != group {
			return fmt.Errorf("unknown probe identity")
		}
		err := m.api(r).Delete(ctx, r.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr.To(d.GetUID())}, PropagationPolicy: ptr.To(metav1.DeletePropagationForeground)})
		if err != nil && !apierrors.IsNotFound(err) {
			failed = append(failed, err)
		}
	}
	if err := errors.Join(failed...); err != nil {
		return err
	}
	if len(created) == 0 {
		return nil
	}
	err := wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		for _, d := range created {
			live, err := m.get(ctx, identify(d))
			if err != nil {
				return false, err
			}
			if live != nil {
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for probe cleanup %s: %w", group, err)
	}
	for _, obj := range created {
		if obj.GetName() == "inventory-"+group || obj.GetName() == "order-"+group && obj.GetLabels()[probeKey+"-mutual"] == "true" {
			if err := m.cleanupProbeService(ctx, o, obj.GetName(), source); err != nil {
				failed = append(failed, err)
			}
		}
	}
	return errors.Join(failed...)
}
func (m manager) cleanupProbeService(ctx context.Context, o Options, application, source string) error {
	name := application
	if source == "nacos" || source == "zookeeper" {
		name = "inbound-" + name
	}
	r := resourceID{"v1", "Service", o.Apps, name}
	svc, err := m.get(ctx, r)
	if err != nil || svc == nil {
		return err
	}
	if svc.GetLabels()["app.kubernetes.io/managed-by"] != "dubbo-controller" || svc.GetAnnotations()["dubbo.apache.org/application"] != application || svc.GetLabels()["dubbo.apache.org/installation"] != o.Namespace || svc.GetUID() == "" {
		return fmt.Errorf("unknown probe Service owner")
	}
	err = m.api(r).Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr.To(svc.GetUID()), ResourceVersion: ptr.To(svc.GetResourceVersion())}, PropagationPolicy: ptr.To(metav1.DeletePropagationForeground)})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		live, err := m.get(ctx, r)
		return live == nil, err
	})
}

func crossProbe(ctx context.Context, provider, consumer sitePlan, client *http.Client, origin string) (result error) {
	var nonce [6]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	group := fmt.Sprintf("verify-%x", nonce)
	grant := controller.ProbeGrant{Provider: provider.options.Cluster, Consumer: consumer.options.Cluster, Service: "inventory-" + group, Expires: time.Now().UTC().Add(6 * time.Minute)}
	data, err := json.Marshal(grant)
	if err != nil {
		return err
	}
	verify, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	sites := []sitePlan{consumer, provider}
	var grants, apps []*unstructured.Unstructured
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer stop()
		for i, obj := range grants {
			r := identify(obj)
			err := sites[i].manager.api(r).Delete(cleanup, r.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: ptr.To(obj.GetUID())}})
			if err != nil && !apierrors.IsNotFound(err) {
				result = errors.Join(result, err)
			}
		}
		for i, app := range apps {
			site := sites[i]
			result = errors.Join(result, site.manager.cleanup(cleanup, site.options, []*unstructured.Unstructured{app}, group, site.options.Source))
		}
		if len(apps) == 2 {
			for _, site := range sites {
				side := "import"
				if site.options.Cluster == provider.options.Cluster {
					side = "export"
				}
				result = errors.Join(result, site.awaitWithdrawal(cleanup, side, grant.Service))
			}
		}
	}()
	for _, site := range sites {
		r := resourceID{"v1", "ConfigMap", site.options.Apps, controller.ProbeAccess}
		obj := r.object()
		obj.SetLabels(map[string]string{"app.kubernetes.io/managed-by": ManagedBy, probeKey: group})
		obj.Object["data"] = map[string]any{"grant.json": string(data)}
		created, err := site.manager.api(r).Create(verify, obj, metav1.CreateOptions{FieldManager: ManagedBy})
		if err != nil {
			return fmt.Errorf("create temporary probe grant on %s: %w", site.context, err)
		}
		grants = append(grants, created)
	}
	for i, role := range []string{"order", "inventory"} {
		site := sites[i]
		obj := probeDeployment(site.options, group, role, site.options.Source)
		if err = unstructured.SetNestedField(obj.Object, "dubbo-verify", "spec", "template", "spec", "serviceAccountName"); err != nil {
			return err
		}
		created, err := site.manager.api(identify(obj)).Create(verify, obj, metav1.CreateOptions{FieldManager: ManagedBy})
		if err != nil {
			return err
		}
		apps = append(apps, created)
		if !injected(created) {
			return fmt.Errorf("missing managed injection on %s", site.context)
		}
		if role == "order" {
			if err = site.manager.awaitSubscription(verify, site.options, group); err != nil {
				return err
			}
		}
	}
	for i := len(apps) - 1; i >= 0; i-- {
		if err = sites[i].manager.await(verify, identify(apps[i])); err != nil {
			return err
		}
	}
	snapshot, err := consumer.exchange(verify, "import")
	if err != nil {
		return err
	}
	if snapshot.Sender != grant.Provider || snapshot.Gateway != provider.options.Federation.Link.Local.Gateway ||
		!slices.ContainsFunc(snapshot.Offers, func(o controller.Offer) bool { return o.Service == grant.Service && len(o.Routes) == 1 }) {
		return fmt.Errorf("no matching import for cross-network RPC on %s", consumer.context)
	}
	err = wait.PollUntilContextCancel(verify, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		return gatewayReady(ctx, client, origin, grant, snapshot.Gateway)
	})
	if err != nil {
		return fmt.Errorf("waiting for gateway RPC evidence on %s: %w", consumer.context, err)
	}
	fmt.Fprintf(consumer.manager.out, "Verified %s → %s gateway RPC and consumer evidence (%s)\n", grant.Consumer, grant.Provider, group)
	return nil
}

func (s sitePlan) exchange(ctx context.Context, side string) (controller.Exchange, error) {
	var snapshot controller.Exchange
	obj, err := s.manager.get(ctx, resourceID{"platform.dubbo.apache.org/v1alpha1", "DubboExchange", s.options.Apps, side})
	if err != nil || obj == nil {
		return snapshot, err
	}
	data, err := json.Marshal(obj.Object["spec"])
	if err != nil {
		return snapshot, err
	}
	err = json.Unmarshal(data, &snapshot)
	return snapshot, err
}
func (s sitePlan) awaitWithdrawal(ctx context.Context, side, service string) error {
	return wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		snapshot, err := s.exchange(ctx, side)
		return !slices.ContainsFunc(snapshot.Offers, func(o controller.Offer) bool { return o.Service == service }), err
	})
}

func gatewayReady(ctx context.Context, client *http.Client, origin string, grant controller.ProbeGrant, gateway string) (bool, error) {
	bridges, err := readConsole[controller.BridgeStatus](ctx, client, origin, grant.Consumer, "bridges")
	if err != nil || bridges.Peer != grant.Provider {
		return false, fmt.Errorf("Admin gateway status unavailable or unexpected peer")
	}
	for _, side := range bridges.Sides {
		if side.Direction != "import" || side.State != "Current" || side.Expires == nil || !time.Now().Before(*side.Expires) {
			continue
		}
		for _, item := range side.Items {
			if item.Service != grant.Service || item.Gateway != gateway || item.Routes != 1 || item.Clients == nil {
				continue
			}
			c := item.Clients
			if c.Expected == 1 && c.Matched == 1 && c.Rejected == 0 && c.WithSuccess == 1 {
				return true, nil
			}
		}
	}
	return false, nil
}
