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
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/strvals"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
)

type SiteOptions struct {
	Link controller.Link `json:"link"`
}
type topology struct {
	Profile string `json:"profile"`
	Sites   []struct {
		Context    string             `json:"context"`
		Gateway    string             `json:"gateway"`
		Management string             `json:"management"`
		Exports    []controller.Grant `json:"exports"`
		Values     map[string]any     `json:"values"`
	} `json:"sites"`
}
type sitePlan struct {
	context string
	options Options
	cfg     *rest.Config
	manager manager
	prior   *installation
	next    installation
	objects []*unstructured.Unstructured
}

func (f *flags) topology() ([]sitePlan, error) {
	if f.file == "" || f.kubecontext != "" {
		return nil, fmt.Errorf("provide -f topology.yaml with two explicit contexts")
	}
	data, err := os.ReadFile(f.file)
	if err != nil {
		return nil, err
	}
	var t topology
	if err = yaml.UnmarshalStrict(data, &t); err != nil {
		return nil, err
	}
	if t.Profile != "" && t.Profile != "multicluster" || len(t.Sites) != 2 || t.Sites[0].Context == t.Sites[1].Context {
		return nil, fmt.Errorf("two distinct sites required")
	}
	var sites [2]controller.Site
	result := make([]sitePlan, 2)
	for i, site := range t.Sites {
		if strings.TrimSpace(site.Context) == "" || site.Values == nil || site.Values["federation"] != nil {
			return nil, fmt.Errorf("invalid site context or values")
		}
		for _, set := range f.sets {
			if err = strvals.ParseInto(set, site.Values); err != nil {
				return nil, err
			}
		}
		// Validate after assigning the console site below.
		o, err := decodeOptions("", site.Values, true)
		if err != nil {
			return nil, fmt.Errorf("context %s: %w", site.Context, err)
		}
		if i != 0 {
			zk, _ := site.Values["zookeeper"].(map[string]any)
			if _, explicit := zk["traditional"]; !explicit {
				o.Zookeeper.Traditional = false
			}
			cfg, _ := site.Values["nacos"].(map[string]any)
			if _, explicit := cfg["traditional"]; !explicit {
				o.Nacos.Traditional = false
			}
		}
		if o.Istio.Mode != "managed" {
			return nil, fmt.Errorf("multicluster installation requires managed Istiod and a common trust root")
		}
		sites[i] = controller.Site{Cluster: o.Cluster, Network: o.Network, Namespace: o.Apps, Gateway: site.Gateway, Management: site.Management, Exports: site.Exports}
		result[i] = sitePlan{context: site.Context, options: o}
	}
	if result[0].options.Istio.ExistingCACerts != result[1].options.Istio.ExistingCACerts {
		return nil, fmt.Errorf("both sites must agree on mesh trust ownership")
	}
	if sites[0].Namespace == sites[1].Namespace {
		return nil, fmt.Errorf("use distinct application namespaces for distinct workload identities")
	}
	for i := range result {
		result[i].options.Federation = &SiteOptions{Link: controller.Link{Local: sites[i], Remote: sites[1-i], Console: i == 0}}
		if err = result[i].options.Validate(); err != nil {
			return nil, err
		}
		addr, _ := netip.ParseAddrPort(sites[i].Gateway)
		if addr.Port() < 1024 {
			return nil, fmt.Errorf("gateway requires an unprivileged TCP port")
		}
	}
	return result, nil
}

func (f *flags) multi(ctx context.Context, action string, w io.Writer) error {
	sites, err := f.topology()
	if err != nil {
		return err
	}
	if action == "manifest" || f.dryRun {
		for _, s := range sites {
			fmt.Fprintf(w, "# Context %s, network %s\n", s.context, s.options.Network)
			resources, err := Render(ctx, s.options, Secrets{})
			if err != nil {
				return err
			}
			if err = renderRedacted(w, resources); err != nil {
				return err
			}
		}
		return nil
	}
	if action == "uninstall" && !f.yes {
		return fmt.Errorf("review both contexts before uninstalling with --yes")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = f.kubeconfig
	ids := map[string]bool{}
	for i := range sites {
		s := &sites[i]
		cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: s.context})
		s.cfg, err = cc.ClientConfig()
		if err != nil {
			return err
		}
		client, err := dynamic.NewForConfig(s.cfg)
		if err != nil {
			return err
		}
		s.manager = manager{client: client, system: s.options.Namespace, out: w}
		sys, err := s.manager.get(ctx, resourceID{"v1", "Namespace", "", "kube-system"})
		if err != nil {
			return err
		}
		if sys == nil || sys.GetUID() == "" || ids[string(sys.GetUID())] {
			return fmt.Errorf("contexts must identify two distinct clusters")
		}
		ids[string(sys.GetUID())] = true
		s.prior, err = s.manager.read(ctx)
		if err != nil {
			return err
		}
		if s.prior == nil && action != "install" {
			return fmt.Errorf("no installation on %s", s.context)
		}
		if s.prior != nil {
			local := s.prior.Current
			if local.Federation == nil || local.Cluster != s.options.Cluster || local.Federation.Link.Console != (i == 0) || local.Federation.Link.Remote.Cluster != sites[1-i].options.Cluster {
				return fmt.Errorf("cluster identity or console role changed on %s", s.context)
			}
			if action == "rollback" {
				if s.prior.Previous == nil {
					return fmt.Errorf("no previous settings on %s", s.context)
				}
				archive := s.options.Istio.Archive
				s.options = *s.prior.Previous
				s.options.Istio.Archive = archive
			}
			if action == "backup" || action == "restore" || action == "verify" || action == "status" || action == "diagnose" || action == "uninstall" {
				s.options = local
			}
		}
		fmt.Fprintf(w, "Context %s  cluster %s  network %s\n", s.context, s.options.Cluster, s.options.Network)
	}
	for i, s := range sites {
		if !reflect.DeepEqual(s.options.Federation.Link.Remote, sites[1-i].options.Federation.Link.Local) {
			return fmt.Errorf("inconsistent topology, finish the pending upgrade on both sides")
		}
	}
	switch action {
	case "backup", "restore":
		return f.histories(ctx, action, sites)
	case "uninstall":
		for _, s := range sites {
			if err = s.manager.checkRemoval(ctx, s.prior); err != nil {
				return err
			}
		}
		for i := len(sites) - 1; i >= 0; i-- {
			s := sites[i]
			if err = s.manager.uninstall(ctx, s.prior); err != nil {
				return err
			}
		}
		return nil
	case "diagnose":
		return sites[0].manager.diagnoseSites(ctx, sites[0].cfg, sites)
	case "status", "verify":
		for _, s := range sites {
			if err = s.manager.status(ctx, s.prior, false); err != nil {
				return err
			}
		}
		if action != "verify" {
			return nil
		}
	default:
		roots, issuer, err := sites[0].manager.roots(ctx, sites[0].options)
		if err != nil {
			return err
		}
		var firstIssuer string
		for i := range sites {
			s := &sites[i]
			if err = checkServer(ctx, s.cfg, w, s.options); err != nil {
				return fmt.Errorf("check %s: %w", s.context, err)
			}
			s.next, err = plan(action, s.options, s.prior)
			if err != nil {
				return err
			}
			secrets, err := s.manager.siteCredentials(ctx, s.options, roots)
			if err != nil {
				return err
			}
			if err = s.manager.useExternalCA(ctx, &s.next, s.prior, &secrets); err != nil {
				return err
			}
			if s.options.Istio.ExistingCACerts {
				if i == 0 {
					firstIssuer = secrets.Intermediate
				} else if err = checkSiteTrust(sites[0].next, s.next, firstIssuer, secrets.Intermediate); err != nil {
					return err
				}
			}
			s.objects, err = Render(ctx, s.options, secrets)
			if err != nil {
				return err
			}
			if i == 0 {
				clean := identify(issuer).object()
				mark(clean, s.options, "installer")
				clean.Object["data"] = issuer.Object["data"]
				clean.Object["type"] = "Opaque"
				s.objects = append([]*unstructured.Unstructured{clean}, s.objects...)
			}
			if err = s.manager.preflight(ctx, s.next, s.objects); err != nil {
				return fmt.Errorf("preflight %s: %w", s.context, err)
			}
		}
		if action == "upgrade" || action == "rollback" {
			if err = f.histories(ctx, action, sites); err != nil {
				return err
			}
		}
		for _, s := range sites {
			fmt.Fprintf(w, "Deploying %s\n", s.context)
			if err = s.manager.deploy(ctx, s.next, s.objects); err != nil {
				return fmt.Errorf("deployment on %s interrupted: %w", s.context, err)
			}
		}
	}
	for _, s := range sites {
		if err = s.gatewayReady(ctx); err != nil {
			return err
		}
	}
	first := sites[0]
	if err = first.manager.verifySites(ctx, first.cfg, first.options, sites, f.startup); err != nil {
		return err
	}
	f.access(w, first.context, first.options)
	return nil
}

func (s sitePlan) gatewayReady(ctx context.Context) error {
	local := s.options.Federation.Link.Local
	for _, pair := range []struct{ name, ns, addr string }{{"dubbo-eastwest", s.options.Apps, local.Gateway}, {"dubbo-federation", s.options.Namespace, local.Management}} {
		addr, _ := netip.ParseAddrPort(pair.addr)
		err := wait.PollUntilContextCancel(ctx, 3*time.Second, true, func(ctx context.Context) (bool, error) {
			svc, err := s.manager.owned(ctx, resourceID{"v1", "Service", pair.ns, pair.name})
			if err != nil || svc == nil {
				return false, err
			}
			ingress, _, _ := unstructured.NestedSlice(svc.Object, "status", "loadBalancer", "ingress")
			for _, v := range ingress {
				if v.(map[string]any)["ip"] == addr.Addr().String() {
					return true, nil
				}
			}
			if len(ingress) > 0 {
				return false, fmt.Errorf("assigned address differs from topology")
			}
			return false, nil
		})
		if err != nil {
			return fmt.Errorf("%s/%s load balancer: %w", s.context, pair.name, err)
		}
	}
	return nil
}

func profileFromFile(file string) string {
	if file == "" {
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	var summary struct {
		Profile string `json:"profile"`
	}
	if json.Unmarshal(data, &summary) != nil {
		_ = yaml.Unmarshal(data, &summary)
	}
	return summary.Profile
}
