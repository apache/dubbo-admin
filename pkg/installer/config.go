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

// Package installer assembles the stock Istio charts and the Dubbo platform.
// Rendering and installation consume the same ordered resource plan.
package installer

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/strvals"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"
)

const (
	IstioVersion = "1.31.1"
	Release      = "0.8.0"
	ManagedBy    = "dubbo-admin-installer"
	Owner        = "platform.dubbo.apache.org/installation"
	Component    = "platform.dubbo.apache.org/component"
	VersionLabel = "platform.dubbo.apache.org/version"
)

// Set by the distribution builder for private and offline installations.
var imagePrefix = "apache"

type Options struct {
	Console struct {
		Host         string `json:"host"`
		TLSSecret    string `json:"tlsSecret"`
		IngressClass string `json:"ingressClass"`
	} `json:"console"`
	AccessSecret       string       `json:"accessSecret,omitempty"`
	Federation         *SiteOptions `json:"federation,omitempty"`
	ExistingNamespaces bool         `json:"existingNamespaces"`
	Profile            string       `json:"profile"`
	Namespace          string       `json:"namespace"`
	Apps               string       `json:"apps"`
	Cluster            string       `json:"cluster"`
	Network            string       `json:"network"`
	Source             string       `json:"source"`
	Store              struct {
		Type   string `json:"type"`
		Secret string `json:"secret"`
	} `json:"store"`
	MetadataCenter struct {
		Mode   string `json:"mode"`
		Secret string `json:"secret,omitempty"`
	} `json:"metadataCenter"`
	Istio struct {
		ExistingNamespace bool   `json:"existingNamespace"`
		ExistingCACerts   bool   `json:"existingCACerts,omitempty"`
		Mode              string `json:"mode"`
		Namespace         string `json:"namespace"`
		Archive           string `json:"archive"`
		Hub               string `json:"hub"`
		Revision          string `json:"revision"`
	} `json:"istio"`
	Nacos struct {
		Traditional      bool   `json:"traditional"`
		TraditionalGroup string `json:"traditionalGroup"`
		Mode             string `json:"mode"`
		Address          string `json:"address"`
		Group            string `json:"group"`
		Namespace        string `json:"namespace"`
		Secret           string `json:"secret"`
	} `json:"nacos"`
	Zookeeper  registry `json:"zookeeper"`
	Prometheus backend  `json:"prometheus"`
	Grafana    backend  `json:"grafana"`
	Jaeger     backend  `json:"jaeger"`
	Requests   struct {
		CPU    string `json:"cpu"`
		Memory string `json:"memory"`
	} `json:"requests"`
	Images struct {
		Zookeeper  string `json:"zookeeper"`
		Prometheus string `json:"prometheus"`
		Grafana    string `json:"grafana"`
		Jaeger     string `json:"jaeger"`
		Admin      string `json:"admin"`
		Controller string `json:"controller"`
		Agent      string `json:"agent"`
		Nacos      string `json:"nacos"`
		Probe      string `json:"probe"`
		PullSecret string `json:"pullSecret"`
	} `json:"images"`
	Replicas int `json:"replicas"`
}

func LoadOptions(profile, file string, sets []string) (Options, error) {
	return loadValues(profile, []string{file}, sets, true)
}

func loadValues(profile string, files, sets []string, validate bool) (Options, error) {
	o, err := readValues(profile, files, sets, validate)
	if err != nil || !validate {
		return o, err
	}
	return o, o.Validate()
}

func readValues(profile string, files, sets []string, resolve bool) (Options, error) {
	var o Options
	base := map[string]any{}
	for _, file := range files {
		if file == "" {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return o, err
		}
		var overlay map[string]any
		if err := yaml.UnmarshalStrict(data, &overlay); err != nil {
			return o, fmt.Errorf("%s: %w", file, err)
		}
		base = chartutil.MergeTables(overlay, base)
	}
	for _, setting := range sets {
		if err := strvals.ParseInto(setting, base); err != nil {
			return o, err
		}
	}
	if _, found := base["federation"]; found {
		return o, fmt.Errorf("use the multicluster profile for federation")
	}
	return decodeOptions(profile, base, resolve)
}

func decodeOptions(profile string, base map[string]any, resolve bool) (Options, error) {
	var o Options
	if profile == "" {
		profile = "default"
		if v, ok := base["profile"].(string); ok {
			profile = v
		}
	}
	base["profile"] = profile
	o.Namespace = "dubbo-system"
	o.Apps = "dubbo-apps"
	o.Cluster = "local"
	o.Network = "local"
	o.Source = "kubernetes"
	o.MetadataCenter.Mode = "auto"
	o.Store.Type = "memory"
	if err := o.applyProfile(profile); err != nil {
		return o, err
	}
	o.Istio.Mode = "managed"
	o.Istio.Namespace = "istio-system"
	o.Istio.Hub = "docker.io/istio"

	o.Nacos.Group = "DUBBO_XDS"
	o.Nacos.TraditionalGroup = "DEFAULT_GROUP"

	if cfg, ok := base["nacos"].(map[string]any); ok && cfg["mode"] != nil {
		o.Nacos.Traditional = cfg["mode"] == "managed"
	}
	// Keep existing traditional-only connections scoped to Admin. A managed
	// installation enables both uses, each independently overridable.
	zk, _ := base["zookeeper"].(map[string]any)
	mode := o.Zookeeper.Mode
	if v, ok := zk["mode"].(string); ok {
		mode = v
	}
	xdsSecret, _ := zk["xdsSecret"].(string)
	o.Zookeeper.Traditional = mode != "disabled"
	o.Zookeeper.XDS = mode == "managed" || base["source"] == "zookeeper" || xdsSecret != ""
	o.Images.Admin = imagePrefix + "/dubbo-admin:" + Release
	o.Images.Controller = imagePrefix + "/dubbo-control-plane:" + Release
	o.Images.Agent = imagePrefix + "/dubbo-agent:" + Release
	o.Images.Probe = imagePrefix + "/dubbo-demo:xds-probe-" + Release
	o.Images.Nacos = "nacos/nacos-server:v2.5.2"
	o.defaultAddonImages()
	raw, err := json.Marshal(base)
	if err != nil {
		return o, err
	}
	if err := yaml.UnmarshalStrict(raw, &o); err != nil {
		return o, err
	}
	if !resolve {
		return o, nil
	}
	if o.Nacos.Mode == "managed" {
		if o.Nacos.Address != "" || o.Nacos.Secret != "" {
			return o, fmt.Errorf("use nacos.mode=existing for external Nacos settings")
		}
		o.Nacos.Address = "dubbo-nacos." + o.Namespace + ".svc:8848"
	}
	return o, nil
}

func (o Options) Validate() error {
	return o.validate(false)
}

func (o Options) validate(allowMultiReplicaMemory bool) error {
	console := o.Federation == nil || o.Federation.Link.Console
	switch o.Store.Type {
	case "memory":
		if o.Store.Secret != "" {
			return fmt.Errorf("store.secret requires store.type=mysql or postgres")
		}
		if console && o.Replicas > 1 && !allowMultiReplicaMemory {
			return fmt.Errorf("multiple Admin replicas require store.type=mysql or postgres and store.secret")
		}
	case "mysql", "postgres":
		if !console || len(validation.IsDNS1123Subdomain(o.Store.Secret)) != 0 {
			return fmt.Errorf("store.secret must name an existing Secret at the console site")
		}
	default:
		return fmt.Errorf("store.type must be memory, mysql or postgres")
	}
	if err := o.validateComponents(); err != nil {
		return err
	}
	if o.Console.Host != "" || o.Console.IngressClass != "" || o.Console.TLSSecret != "" {
		if len(validation.IsDNS1123Subdomain(o.Console.Host)) != 0 || net.ParseIP(o.Console.Host) != nil ||
			len(validation.IsDNS1123Subdomain(o.Console.IngressClass)) != 0 || len(validation.IsDNS1123Subdomain(o.Console.TLSSecret)) != 0 ||
			(o.Federation != nil && !o.Federation.Link.Console) {
			return fmt.Errorf("console exposure needs a DNS host, ingressClass and tlsSecret on the console site")
		}
	}
	if o.AccessSecret != "" && (len(validation.IsDNS1123Subdomain(o.AccessSecret)) != 0 || o.Federation != nil && !o.Federation.Link.Console) {
		return fmt.Errorf("accessSecret must name an existing Secret at the console site")
	}
	if o.Federation != nil {
		if err := o.Federation.Link.Validate(); err != nil {
			return err
		}
		site := o.Federation.Link.Local
		if site.Cluster != o.Cluster || site.Network != o.Network || site.Namespace != o.Apps {
			return fmt.Errorf("federation site does not match workload scope")
		}
	}
	for _, s := range []string{o.Namespace, o.Apps, o.Istio.Namespace, o.Cluster, o.Network} {
		if len(validation.IsDNS1123Label(s)) != 0 {
			return fmt.Errorf("invalid namespace, cluster or network %q", s)
		}
	}
	if o.Namespace == o.Apps || o.Namespace == o.Istio.Namespace || o.Apps == o.Istio.Namespace {
		return fmt.Errorf("distinct installation, application and Istio namespaces required")
	}
	if o.Istio.ExistingCACerts && (o.Istio.Mode != "managed" || !o.Istio.ExistingNamespace) {
		return fmt.Errorf("istio.existingCACerts requires a managed Istiod in a pre-created Istio namespace")
	}
	if o.Istio.Mode == "existing" && o.Istio.ExistingNamespace {
		return fmt.Errorf("istio.existingNamespace applies only to managed installations")
	}
	if o.Istio.Mode != "managed" && o.Istio.Mode != "existing" {
		return fmt.Errorf("istio.mode must be managed or existing")
	}
	if o.Istio.Revision != "" && len(validation.IsDNS1123Label(o.Istio.Revision)) != 0 {
		return fmt.Errorf("invalid Istio revision")
	}
	if o.Replicas < 1 || o.Replicas > 20 || (o.Profile == "production" && o.Replicas < 2) {
		return fmt.Errorf("invalid replica count")
	}
	if o.Nacos.Traditional && (o.Nacos.Mode == "disabled" || strings.TrimSpace(o.Nacos.TraditionalGroup) == "" || o.Nacos.TraditionalGroup == o.Nacos.Group || o.Federation != nil && !o.Federation.Link.Console) {
		return fmt.Errorf("traditional Nacos requires a separate naming group at the console site")
	}
	if o.Profile == "kubernetes" && o.Nacos.Mode != "disabled" {
		return fmt.Errorf("Kubernetes profile does not install or connect to Nacos")
	}
	if o.Profile == "production" && o.Nacos.Mode != "disabled" && (o.Nacos.Mode != "existing" || o.Nacos.Secret == "") {
		return fmt.Errorf("production requires an authenticated external Nacos or nacos.mode=disabled")
	}
	switch o.Nacos.Mode {
	case "existing", "managed":
		host, port, err := net.SplitHostPort(o.Nacos.Address)
		n, parse := strconv.Atoi(port)
		if err != nil || host == "" || parse != nil || n < 1 || n > 64535 || o.Nacos.Group == "" {
			return fmt.Errorf("Nacos host:port and group required")
		}
		if len(validation.IsDNS1123Subdomain(host)) != 0 {
			return fmt.Errorf("invalid Nacos host")
		}
	case "disabled":
		if o.Nacos.Address != "" || o.Nacos.Secret != "" {
			return fmt.Errorf("cannot specify a disabled Nacos source")
		}
	default:
		return fmt.Errorf("nacos.mode must be managed, existing or disabled")
	}
	if o.Source != "kubernetes" && !(o.Source == "nacos" && o.Nacos.Mode != "disabled") && !(o.Source == "zookeeper" && o.Zookeeper.XDS) {
		return fmt.Errorf("unavailable default discovery source")
	}
	if _, err := o.reportBackend(); err != nil {
		return err
	}
	for _, key := range []string{o.Images.PullSecret, o.Nacos.Secret, o.MetadataCenter.Secret} {
		if key != "" && len(validation.IsDNS1123Subdomain(key)) != 0 {
			return fmt.Errorf("invalid Secret name")
		}
	}
	for _, image := range []string{o.Images.Admin, o.Images.Controller, o.Images.Agent, o.Images.Probe, o.Images.Nacos, o.Images.Zookeeper, o.Images.Prometheus, o.Images.Grafana, o.Images.Jaeger, o.Istio.Hub} {
		if image == "" || strings.ContainsAny(image, " \n\r\t") || strings.HasSuffix(image, ":latest") {
			return fmt.Errorf("provide versioned images and a valid Istio hub")
		}
	}
	return nil
}

func (o Options) endpoint() string { return "https://dubbo-controller." + o.Namespace + ".svc:443" }

func (o *Options) defaultAddonImages() {
	o.Images.Zookeeper = "zookeeper:3.9.5"
	o.Images.Prometheus = "prom/prometheus:v3.10.0"
	o.Images.Grafana = "grafana/grafana:12.0.1"
	o.Images.Jaeger = "jaegertracing/jaeger:2.17.0"
}

// States written before profiles existed never included any optional component.
func (o *Options) upgradeStoredDefaults() {
	if o.Store.Type == "" {
		o.Store.Type = "memory"
	}
	// Older releases ran the agent from the controller image. Preserve that
	// exact reference for status and rollback, including private registries.
	if o.Images.Agent == "" {
		o.Images.Agent = o.Images.Controller
	}
	if (o.Zookeeper.Mode == "existing" || o.Zookeeper.Mode == "managed") && !o.Zookeeper.Traditional && !o.Zookeeper.XDS {
		o.Zookeeper.Traditional = true
	}
	if o.Zookeeper.Mode == "" && o.Grafana.Mode == "" && o.Prometheus.Mode == "" && o.Jaeger.Mode == "" && o.Requests.CPU == "" && o.Requests.Memory == "" {
		o.Zookeeper.Mode = "disabled"
		o.Prometheus.Mode = "disabled"
		o.Grafana.Mode = "disabled"
		o.Jaeger.Mode = "disabled"
		o.Requests.CPU = "100m"
		o.Requests.Memory = "128Mi"
		o.defaultAddonImages()
	}
}

// Use one metadata namespace even when consumers and providers have different discovery sources.
// An external registry's credentials are never implicitly delegated to application containers.
func (o Options) reportBackend() (string, error) {
	mode, secret := o.MetadataCenter.Mode, o.MetadataCenter.Secret
	auto := mode == "" || mode == "auto"
	if auto {
		switch {
		case o.Source == "zookeeper":
			mode = "zookeeper"
		case o.Nacos.Mode != "disabled":
			mode = "nacos"
		case o.Zookeeper.XDS:
			mode = "zookeeper"
		default:
			mode = "disabled"
		}
	}
	var auth bool
	switch {
	case mode == "disabled" && secret == "":
		return mode, nil
	case mode == "nacos" && o.Nacos.Mode != "disabled":
		auth = o.Nacos.Secret != ""
	case mode == "zookeeper" && o.Zookeeper.XDS:
		auth = o.Zookeeper.XDSSecret != ""
	default:
		return "", fmt.Errorf("metadataCenter requires an enabled xDS backend or disabled without a secret")
	}
	if auth && secret == "" {
		if auto {
			return "disabled", nil
		}
		return "", fmt.Errorf("metadataCenter.secret required for authenticated %s", mode)
	}
	if secret != "" && (secret == o.Nacos.Secret || secret == o.Zookeeper.XDSSecret || secret == o.Zookeeper.Secret || secret == o.Images.PullSecret) {
		return "", fmt.Errorf("use a dedicated application metadataCenter.secret")
	}
	return mode, nil
}
