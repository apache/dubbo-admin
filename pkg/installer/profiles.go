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
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/charts"
)

var (
	cpuRequest    = regexp.MustCompile("^[1-9][0-9]*m$")
	memoryRequest = regexp.MustCompile("^[1-9][0-9]*(Mi|Gi)$")
)

type profileDefaults struct {
	Replicas                                                   int
	CPU, Memory, Nacos, Zookeeper, Prometheus, Grafana, Jaeger string
}

type registry struct {
	XDS         bool   `json:"xds"`
	Traditional bool   `json:"traditional"`
	XDSSecret   string `json:"xdsSecret"`
	Mode        string `json:"mode"`
	Address     string `json:"address"`
	Secret      string `json:"secret"`
}

type backend struct {
	Mode string `json:"mode"`
	URL  string `json:"url"`
}

func profiles() (map[string]profileDefaults, error) {
	var defaults map[string]profileDefaults
	err := yaml.UnmarshalStrict([]byte(charts.Profiles), &defaults)
	return defaults, err
}

func (o *Options) applyProfile(name string) error {
	defaults, err := profiles()
	if err != nil {
		return err
	}
	p, ok := defaults[name]
	if !ok {
		return fmt.Errorf("unsupported profile %q, run dubbo-admin profile list", name)
	}
	o.Profile = name
	o.Replicas = p.Replicas
	o.Requests.CPU = p.CPU
	o.Requests.Memory = p.Memory
	o.Nacos.Mode = p.Nacos
	o.Nacos.Traditional = p.Nacos == "managed"
	o.Zookeeper.Mode = p.Zookeeper
	o.Prometheus.Mode = p.Prometheus
	o.Grafana.Mode = p.Grafana
	o.Jaeger.Mode = p.Jaeger
	for _, mode := range []*string{&o.Zookeeper.Mode, &o.Prometheus.Mode, &o.Grafana.Mode, &o.Jaeger.Mode} {
		if *mode == "" {
			*mode = "disabled"
		}
	}
	return nil
}

func (o Options) validateComponents() error {
	if !cpuRequest.MatchString(o.Requests.CPU) || !memoryRequest.MatchString(o.Requests.Memory) {
		return fmt.Errorf("requests.cpu and requests.memory require positive millicores and Mi or Gi, for example 100m and 128Mi")
	}
	for name, mode := range map[string]string{"zookeeper": o.Zookeeper.Mode, "prometheus": o.Prometheus.Mode, "grafana": o.Grafana.Mode, "jaeger": o.Jaeger.Mode} {
		switch mode {
		case "managed":
			if o.Profile == "production" {
				return fmt.Errorf("production requires existing or disabled %s, bundled storage is ephemeral", name)
			}
		case "existing", "disabled":
		default:
			return fmt.Errorf("%s.mode must be managed, existing or disabled", name)
		}
		if name != "zookeeper" && o.Federation != nil && !o.Federation.Link.Console && mode != "disabled" {
			return fmt.Errorf("%s belongs on the console site", name)
		}
	}
	z := o.Zookeeper
	if (z.Mode != "disabled") != (z.XDS || z.Traditional) || z.Traditional && o.Federation != nil && !o.Federation.Link.Console {
		return fmt.Errorf("enable ZooKeeper for xDS or traditional discovery on the console site")
	}
	if z.Secret != "" && !z.Traditional || z.XDSSecret != "" && !z.XDS {
		return fmt.Errorf("ZooKeeper credentials require their corresponding catalog")
	}
	if z.Mode == "existing" {
		host, port, err := net.SplitHostPort(z.Address)
		n, e := strconv.Atoi(port)
		if err != nil || e != nil || n < 1 || n > 65535 || len(validation.IsDNS1123Subdomain(host)) != 0 {
			return fmt.Errorf("zookeeper.address requires a single DNS host or IPv4 address and port")
		}
		if o.Profile == "production" && z.Traditional && z.Secret == "" {
			return fmt.Errorf("production requires zookeeper.secret for digest authentication")
		}
		if z.XDS && (o.Profile == "production" || z.Secret != "") && z.XDSSecret == "" {
			return fmt.Errorf("set zookeeper.xdsSecret in both namespaces for managed registration")
		}
		if z.XDSSecret != "" && (len(validation.IsDNS1123Subdomain(z.XDSSecret)) != 0 || z.XDSSecret == z.Secret) {
			return fmt.Errorf("use a separate valid zookeeper.xdsSecret")
		}
		if z.Secret != "" && len(validation.IsDNS1123Subdomain(z.Secret)) != 0 {
			return fmt.Errorf("invalid zookeeper.secret")
		}
	} else if z.Address != "" || z.Secret != "" || z.XDSSecret != "" {
		return fmt.Errorf("external ZooKeeper addresses and credentials require existing mode")
	}
	for name, b := range map[string]backend{"grafana": o.Grafana, "prometheus": o.Prometheus, "jaeger": o.Jaeger} {
		if b.URL == "" && b.Mode != "existing" {
			continue
		}
		parsed, err := url.Parse(b.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" || parsed.ForceQuery || strings.ContainsAny(b.URL, "?#") {
			return fmt.Errorf("%s.url must be an HTTP(S) origin without credentials, path or query", name)
		}
		if b.Mode != "existing" && !(name == "grafana" && b.Mode == "managed") {
			return fmt.Errorf("unexpected %s.url for %s", name, b.Mode)
		}
	}
	if o.Grafana.Mode == "managed" && o.Prometheus.Mode == "disabled" && o.Jaeger.Mode == "disabled" {
		return fmt.Errorf("managed Grafana requires Prometheus or Jaeger")
	}
	return nil
}

// Derive service addresses only at render time. Keep user intent reusable in values files.
func (o Options) resolved() Options {
	if o.Zookeeper.Mode == "managed" {
		o.Zookeeper.Address = "dubbo-zookeeper." + o.Namespace + ".svc:2181"
	}
	if o.Prometheus.Mode == "managed" {
		o.Prometheus.URL = "http://dubbo-prometheus." + o.Namespace + ".svc:9090"
	}
	if o.Jaeger.Mode == "managed" {
		o.Jaeger.URL = "http://dubbo-jaeger." + o.Namespace + ".svc:16686"
	}
	if o.Grafana.Mode == "managed" && o.Grafana.URL == "" {
		o.Grafana.URL = "http://127.0.0.1:3000"
	}
	return o
}

func profileCommand() *cobra.Command {
	root := &cobra.Command{Use: "profile", Short: "Inspect installation defaults without contacting a cluster"}
	list := &cobra.Command{Use: "list", Short: "List single-cluster profiles", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		all, err := profiles()
		if err != nil {
			return err
		}
		names := make([]string, 0, len(all))
		for name := range all {
			names = append(names, name)
		}
		sort.Strings(names)
		w := cmd.OutOrStdout()
		fmt.Fprintln(w, "PROFILE      REPLICAS  CPU    MEMORY   NACOS     ZOOKEEPER PROMETHEUS GRAFANA   JAEGER")
		for _, name := range names {
			var o Options
			if err = o.applyProfile(name); err != nil {
				return err
			}
			fmt.Fprintf(w, "%-12s %-9d %-6s %-8s %-9s %-9s %-10s %-9s %s\n", name, o.Replicas, o.Requests.CPU, o.Requests.Memory, o.Nacos.Mode, o.Zookeeper.Mode, o.Prometheus.Mode, o.Grafana.Mode, o.Jaeger.Mode)
		}
		return nil
	}}
	var files []string
	var sets []string
	dump := &cobra.Command{Use: "dump [profile]", Short: "Print editable CLI settings, including file and flag overrides", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		name := ""
		if len(args) > 0 {
			name = args[0]
		}
		o, err := loadValues(name, files, sets, false)
		if err != nil {
			return err
		}
		data, err := yaml.Marshal(o)
		if err != nil {
			return err
		}
		_, err = cmd.OutOrStdout().Write(data)
		return err
	}}
	dump.Flags().StringArrayVarP(&files, "filename", "f", nil, "values YAML, repeated files merge in order")
	dump.Flags().StringArrayVar(&sets, "set", nil, "override a value (may repeat)")
	diff := &cobra.Command{Use: "diff PROFILE OTHER", Short: "Compare two profile defaults", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		values := make([]map[string]any, 2)
		for i, name := range args {
			o, err := loadValues(name, nil, nil, false)
			if err != nil {
				return err
			}
			data, err := yaml.Marshal(o)
			if err != nil {
				return err
			}
			if err = yaml.Unmarshal(data, &values[i]); err != nil {
				return err
			}
		}
		compareValues(cmd.OutOrStdout(), "", values[0], values[1])
		return nil
	}}
	root.AddCommand(list, dump, diff)
	return root
}

func compareValues(w io.Writer, prefix string, left, right map[string]any) {
	keys := make([]string, 0, len(left))
	for key := range left {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if nested, ok := left[key].(map[string]any); ok {
			other, _ := right[key].(map[string]any)
			compareValues(w, prefix+key+".", nested, other)
		} else if left[key] != right[key] {
			fmt.Fprintf(w, "%s%s: %v -> %v\n", prefix, key, left[key], right[key])
		}
	}
}
