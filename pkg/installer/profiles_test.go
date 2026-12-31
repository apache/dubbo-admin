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
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlatformImageNames(t *testing.T) {
	o, err := LoadOptions("default", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.Images.Controller != imagePrefix+"/dubbo-control-plane:"+Release || o.Images.Agent != imagePrefix+"/dubbo-agent:"+Release ||
		o.Images.Probe != imagePrefix+"/dubbo-demo:xds-probe-"+Release {
		t.Fatalf("unexpected images: %+v", o.Images)
	}
	o, err = LoadOptions("default", "", []string{"images.agent=registry.example/team/agent:1"})
	if err != nil || o.Images.Agent != "registry.example/team/agent:1" || o.Images.Controller != imagePrefix+"/dubbo-control-plane:"+Release {
		t.Fatal("agent override should be independent", err)
	}
	if _, err := LoadOptions("default", "", []string{"images.agent=registry.example/agent:latest"}); err == nil {
		t.Fatal("an unversioned agent should be rejected")
	}
}

func TestStoredAgentImage(t *testing.T) {
	o, err := LoadOptions("default", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	o.Images.Controller = "internal.example/team/controller:old"
	o.Images.Agent = ""
	o.upgradeStoredDefaults()
	if o.Images.Agent != o.Images.Controller || o.Validate() != nil {
		t.Fatal("lost the original sidecar image from a shared-image installation")
	}
	o.Images.Agent = "internal.example/team/agent:new"
	o.upgradeStoredDefaults()
	if o.Images.Agent != "internal.example/team/agent:new" {
		t.Fatal("standalone agent image overwritten")
	}
}

func TestProfileComposition(t *testing.T) {
	const dev = "../../docs/examples/platform-dev-zookeeper.yaml"
	const metrics = "../../docs/examples/platform-observability.yaml"
	overlays := []string{dev, metrics}
	o, err := loadValues("", overlays, []string{"requests.cpu=75m,jaeger.mode=disabled", "istio.mode=existing"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if o.Profile != "dev" || o.Requests.CPU != "75m" || o.Requests.Memory != "96Mi" || o.Nacos.Mode != "disabled" || o.Nacos.Traditional ||
		o.Source != "zookeeper" || !o.Zookeeper.XDS || !o.Zookeeper.Traditional || o.Zookeeper.Mode != "managed" || o.Prometheus.Mode != "managed" || o.Grafana.Mode != "managed" || o.Jaeger.Mode != "disabled" {
		t.Fatalf("incorrect precedence: %+v", o)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := profileCommand()
		var out bytes.Buffer
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if !strings.Contains(run("list"), "demo") || !strings.Contains(run("diff", "dev", "production"), "requests.cpu: 50m -> 250m") {
		t.Fatal("missing profile details")
	}
	dump := run("dump", "demo", "-f", dev, "--set", "requests.cpu=80m")
	path := filepath.Join(t.TempDir(), "custom.yaml")
	if err := os.WriteFile(path, []byte(dump), 0600); err != nil {
		t.Fatal(err)
	}
	o, err = LoadOptions("", path, nil)
	if err != nil || o.Profile != "demo" || o.Requests.CPU != "80m" || o.Grafana.Mode != "managed" || o.Nacos.Mode != "disabled" {
		t.Fatal("dump round trip", err)
	}
	prod := "../../docs/examples/platform-production.yaml"
	o, err = loadValues("", []string{prod}, []string{"zookeeper.mode=existing,zookeeper.address=zk.registry.svc:2181,zookeeper.secret=dubbo-zk"}, true)
	if err != nil || o.Replicas != 2 || o.Requests.CPU != "250m" || o.Zookeeper.Secret != "dubbo-zk" || o.Zookeeper.XDS || !o.Zookeeper.Traditional {
		t.Fatal("external ZK", err)
	}
	const zk = "source=zookeeper,zookeeper.mode=existing,zookeeper.address=zk.registry.svc:2181"
	o, err = loadValues("", []string{prod}, []string{zk + ",zookeeper.traditional=false,zookeeper.xdsSecret=zk-xds"}, true)
	if err != nil || !o.Zookeeper.XDS || o.Zookeeper.Traditional || o.Zookeeper.XDSSecret != "zk-xds" {
		t.Fatal("external ZooKeeper for xDS", err)
	}
	if _, err = loadValues("", []string{prod, metrics}, nil, true); err == nil {
		t.Fatal("ephemeral components in production")
	}
	for _, s := range []string{"replicas=1", "zookeeper.mode=managed", "zookeeper.mode=existing,zookeeper.address=registry:2181", "grafana.mode=invalid", "prometheus.mode=existing,prometheus.url=http://admin:pw@demo", "requests.cpu=0m", "source=zookeeper",
		zk + ",zookeeper.traditional=false", zk + ",zookeeper.secret=admin,zookeeper.xds=false",
		zk + ",zookeeper.secret=admin,zookeeper.xdsSecret=admin"} {
		if _, err = loadValues("", []string{prod}, []string{s}, true); err == nil {
			t.Error("accepted", s)
		}
	}
}

func TestDemoLifecycle(t *testing.T) {
	m, _, _ := newManager(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o, err := LoadOptions("demo", "", []string{"istio.mode=existing"})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.install(ctx, "install", o, nil); err != nil {
		t.Fatal(err)
	}
	state, err := m.read(ctx)
	if err != nil || state == nil || state.Phase != "Ready" {
		t.Fatal("state", err)
	}
	s, err := m.credentials(ctx, o)
	if err != nil || s.GrafanaPassword == "" {
		t.Fatal("grafana credentials", err)
	}
	if err = m.install(ctx, "install", o, state); err != nil {
		t.Fatal(err)
	}
	kept, err := m.credentials(ctx, o)
	if err != nil || kept.GrafanaPassword != s.GrafanaPassword {
		t.Fatal("rotated Grafana password", err)
	}
	changeRegistry := o
	changeRegistry.Zookeeper.Mode = "disabled"
	if _, err := plan("upgrade", changeRegistry, state); err == nil {
		t.Fatal("upgrade would discard managed ZooKeeper data")
	}
	updated := o
	updated.Grafana.Mode, updated.Jaeger.Mode, updated.Prometheus.Mode = "disabled", "disabled", "disabled"
	next := installation{Current: updated, Previous: &o}
	before, err := Render(ctx, o, s)
	if err != nil {
		t.Fatal(err)
	}
	after, err := Render(ctx, updated, s)
	if err != nil {
		t.Fatal(err)
	}
	removed := map[resourceID]bool{}
	for _, obj := range before {
		if obj.GetKind() != "Secret" {
			removed[identify(obj)] = true
		}
	}
	for _, obj := range after {
		delete(removed, identify(obj))
	}
	for _, id := range next.obsoleteResources() {
		if !removed[id] {
			t.Errorf("extra removal %v", id)
		}
		delete(removed, id)
	}
	if len(removed) > 0 {
		t.Errorf("orphaned resources %v", removed)
	}
}

func TestMetadataCenterOptions(t *testing.T) {
	for _, tt := range []struct{ profile, set, want string }{
		{"default", "", "nacos"}, {"demo", "", "nacos"}, {"minimal", "", "disabled"},
		{"dev", "metadataCenter.mode=disabled", "disabled"}, {"demo", "source=zookeeper", "zookeeper"},
		{"demo", "metadataCenter.mode=zookeeper", "zookeeper"},
		{"production", "nacos.address=nacos.example:8848,nacos.secret=registry", "disabled"},
		{"production", "nacos.address=nacos.example:8848,nacos.secret=registry,metadataCenter.secret=app-report", "nacos"},
		{"dev", "metadataCenter.mode=zookeeper", ""},
		{"dev", "metadataCenter.mode=disabled,metadataCenter.secret=unexpected", ""},
		{"production", "nacos.address=nacos.example:8848,nacos.secret=registry,metadataCenter.mode=nacos", ""},
		{"production", "nacos.address=nacos.example:8848,nacos.secret=registry,metadataCenter.secret=registry", ""},
	} {
		var opts []string
		if tt.set != "" {
			opts = []string{tt.set}
		}
		if tt.profile == "production" {
			opts = append(opts, "store.type=postgres,store.secret=admin-store")
		}
		o, err := LoadOptions(tt.profile, "", opts)
		if tt.want == "" {
			if err == nil {
				t.Errorf("invalid config accepted %s", tt.set)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %s: %v", tt.profile, tt.set, err)
			continue
		}
		if got, err := o.reportBackend(); err != nil || got != tt.want {
			t.Errorf("%s %s got %s: %v", tt.profile, tt.set, got, err)
		}
	}
}
