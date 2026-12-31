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
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"
)

type flags struct {
	profile, file, kubeconfig, kubecontext, snapshot, startup string
	files, sets                                               []string
	timeout                                                   time.Duration
	dryRun, yes                                               bool
}

func Commands() []*cobra.Command {
	commands := []*cobra.Command{profileCommand()}
	for _, entry := range [][2]string{
		{"install", "Install Dubbo and its selected dependencies"},
		{"manifest", "Render the installation plan with credentials removed"},
		{"status", "Check installation and rollout progress"},
		{"verify", "Test a managed Triple RPC and verify the Admin catalog"},
		{"diagnose", "Print a redacted resource inventory and availability report"},
		{"backup", "Save policy and binding histories without credentials or runtime state"},
		{"restore", "Recreate missing histories in the original installation"},
		{"upgrade", "Apply new settings and retain the previous configuration"},
		{"rollback", "Restore the previous compatible settings"},
		{"uninstall", "Remove managed components and retain data, namespaces, Secrets and CRDs"},
	} {
		f := new(flags)
		cmd := &cobra.Command{Use: entry[0], Short: entry[1], Args: cobra.NoArgs, SilenceUsage: true, RunE: func(cmd *cobra.Command, _ []string) error {
			return f.execute(cmd.Context(), cmd.Name(), cmd.OutOrStdout())
		}}
		opts := cmd.Flags()
		opts.StringArrayVarP(&f.files, "filename", "f", nil, "values YAML, repeated files merge in order")
		opts.StringVar(&f.profile, "profile", "", "minimal, dev, demo, default, kubernetes, production or multicluster")
		opts.StringArrayVar(&f.sets, "set", nil, "override a value (may repeat)")
		opts.DurationVar(&f.timeout, "timeout", 10*time.Minute, "overall deadline")
		if entry[0] != "manifest" {
			opts.StringVar(&f.kubeconfig, "kubeconfig", "", "path to kubeconfig")
			opts.StringVar(&f.kubecontext, "context", "", "kubeconfig context")
		}
		if entry[0] == "backup" || entry[0] == "restore" || entry[0] == "upgrade" || entry[0] == "rollback" {
			opts.StringVar(&f.snapshot, "snapshot", "", "governance backup path (required for restore)")
		}
		switch entry[0] {
		case "install", "upgrade":
			opts.BoolVar(&f.dryRun, "dry-run", false, "render without contacting Kubernetes")
		case "verify":
			opts.StringVar(&f.startup, "startup", "consumer-first", "consumer-first, provider-first, mutual or all")
		case "restore":
			opts.BoolVar(&f.yes, "yes", false, "confirm creation of missing governance records")
		case "uninstall":
			opts.BoolVar(&f.yes, "yes", false, "confirm removal of managed components")
		}
		commands = append(commands, cmd)
	}
	return commands
}

func renderRedacted(w io.Writer, objects []*unstructured.Unstructured) error {
	if _, err := fmt.Fprintln(w, "# Preview only. Secret values and CA bundles are redacted."); err != nil {
		return err
	}
	for _, obj := range objects {
		item := obj.DeepCopy()
		if item.GetKind() == "Secret" {
			for _, field := range []string{"data", "stringData"} {
				m, ok, err := unstructured.NestedStringMap(item.Object, field)
				if err != nil {
					return err
				}
				if ok {
					for k := range m {
						m[k] = "<redacted>"
					}
					if err = unstructured.SetNestedStringMap(item.Object, m, field); err != nil {
						return err
					}
				}
			}
		}
		if item.GetKind() == "ConfigMap" && item.GetName() == "dubbo-workload-ca" {
			delete(item.Object, "binaryData")
		}
		hooks, _, _ := unstructured.NestedSlice(item.Object, "webhooks")
		if len(hooks) > 0 {
			for _, hook := range hooks {
				unstructured.RemoveNestedField(hook.(map[string]any), "clientConfig", "caBundle")
			}
			item.Object["webhooks"] = hooks
		}
		y, err := yaml.Marshal(item.Object)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(w, "---\n%s", y); err != nil {
			return err
		}
	}
	return nil
}

// These commands use the saved installation, so an old values file can
// identify the target even if its replicas would now require a shared store.
func usesStoredOptions(action string) bool {
	switch action {
	case "backup", "restore", "verify", "status", "diagnose", "uninstall":
		return true
	}
	return false
}

func (f *flags) execute(parent context.Context, action string, w io.Writer) error {
	if _, err := startupModes(f.startup); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, f.timeout)
	defer cancel()
	if action == "restore" && (f.snapshot == "" || !f.yes) {
		return fmt.Errorf("restore requires --snapshot and --yes")
	}
	if len(f.files) > 0 {
		f.file = f.files[0]
	}
	if f.profile == "multicluster" || f.profile == "" && profileFromFile(f.file) == "multicluster" {
		if len(f.files) > 1 {
			return fmt.Errorf("multicluster uses one topology file")
		}
		return f.multi(ctx, action, w)
	}
	o, err := readValues(f.profile, f.files, f.sets, true)
	if err != nil {
		return err
	}
	if err := o.validate(usesStoredOptions(action)); err != nil {
		return err
	}
	if f.dryRun || action == "manifest" {
		resources, err := Render(ctx, o, Secrets{})
		if err != nil {
			return err
		}
		return renderRedacted(w, resources)
	}
	if action == "uninstall" && !f.yes {
		return fmt.Errorf("review status and pass --yes to uninstall")
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = f.kubeconfig
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: f.kubecontext})
	cfg, err := cc.ClientConfig()
	if err != nil {
		return err
	}
	raw, err := cc.RawConfig()
	if err != nil {
		return err
	}
	target := f.kubecontext
	if target == "" {
		target = raw.CurrentContext
	}
	if target == "" {
		return fmt.Errorf("an explicit Kubernetes context is required")
	}
	fmt.Fprintf(w, "Context %s  namespace %s\n", target, o.Namespace)
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	m := manager{client: client, system: o.Namespace, out: w}
	state, err := m.read(ctx)
	if err != nil {
		return err
	}
	if state != nil && state.Current.Federation != nil && action != "status" && action != "diagnose" {
		return fmt.Errorf("use the multicluster profile and deployment topology for this installation")
	}
	if state == nil && action != "install" {
		return fmt.Errorf("no installation found in %s", o.Namespace)
	}
	if state != nil && (action == "backup" || action == "restore" || action == "upgrade" || action == "rollback" && state.Previous != nil) {
		if action == "upgrade" {
			if _, err = plan(action, o, state); err != nil {
				return err
			}
		}
		err = f.histories(ctx, action, []sitePlan{{manager: m, prior: state}})
		if err != nil || action == "backup" || action == "restore" {
			return err
		}
	}
	switch action {
	case "verify":
		if err = m.status(ctx, state, false); err != nil {
			return err
		}
		return m.verifySites(ctx, cfg, state.Current, []sitePlan{{manager: m, options: state.Current}}, f.startup)
	case "diagnose":
		return m.diagnoseSites(ctx, cfg, []sitePlan{{options: state.Current, prior: state, manager: m}})
	case "status":
		return m.status(ctx, state, false)
	case "uninstall":
		return m.uninstall(ctx, state)
	case "rollback":
		if state.Previous == nil {
			return fmt.Errorf("no previous installation settings")
		}
		archive := o.Istio.Archive
		o = *state.Previous
		o.Istio.Archive = archive
	}
	if err = checkServer(ctx, cfg, w, o); err != nil {
		return err
	}
	if err = m.install(ctx, action, o, state); err != nil {
		return err
	}
	if err = m.verify(ctx, cfg, o); err != nil {
		return fmt.Errorf("components installed, verification incomplete (retry with verify): %w", err)
	}
	f.access(w, target, o)
	return nil
}

func shellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func (f *flags) access(w io.Writer, target string, o Options) {
	opts := ""
	if f.kubeconfig != "" {
		opts = fmt.Sprintf(" --kubeconfig %s", shellArg(f.kubeconfig))
	}
	fmt.Fprintf(w, "Dubbo %s ready. Deploy applications to %s (%s).\n", Release, o.Apps, o.Cluster)
	fmt.Fprintf(w, "kubectl%s --context %s -n %s port-forward svc/dubbo-admin 8888:8888\n", opts, shellArg(target), o.Namespace)
	fmt.Fprintln(w, "Open http://127.0.0.1:8888/admin/ as admin. The password is stored in Secret dubbo-admin-config, key password.")
	for _, addon := range []struct{ name, mode, port string }{
		{"grafana", o.Grafana.Mode, "3000"}, {"prometheus", o.Prometheus.Mode, "9090"}, {"jaeger", o.Jaeger.Mode, "16686"},
	} {
		if addon.mode == "managed" {
			fmt.Fprintf(w, "kubectl%s --context %s -n %s port-forward svc/dubbo-%s %s:%s\n", opts, shellArg(target), o.Namespace, addon.name, addon.port, addon.port)
		}
	}
	if o.Grafana.Mode == "managed" {
		fmt.Fprintln(w, "Grafana login: admin. Read the password key in Secret dubbo-grafana-auth.")
	}
	if o.Console.Host != "" {
		fmt.Fprintf(w, "Console Ingress configured for https://%s/admin/\n", o.Console.Host)
	}
	if o.Federation != nil {
		fmt.Fprintf(w, "dubbo-admin diagnose%s -f %s\n", opts, shellArg(f.file))
	} else {
		fmt.Fprintf(w, "dubbo-admin diagnose%s --context %s --set namespace=%s\n", opts, shellArg(target), o.Namespace)
	}
}
