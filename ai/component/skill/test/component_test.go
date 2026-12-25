/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/runtime"
)

// writeSkill creates a skill directory with the given name and description.
func writeSkill(t *testing.T, root, name, description string) {
	t.Helper()
	writeSkillWithBody(t, root, name, description, "body")
}

// writeSkillWithBody creates a skill directory with the given body.
func writeSkillWithBody(t *testing.T, root, name, description, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, compSkill.SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
}

func TestSkillComponentValidate(t *testing.T) {
	tests := []struct {
		name    string
		spec    compSkill.Spec
		errLike string
	}{
		{
			name: "valid",
			spec: compSkill.Spec{
				CatalogMode:   compSkill.CatalogModeAuto,
				CustomerPaths: []string{"/etc/dubbo-admin/ai/skills"},
			},
		},
		{
			name: "unknown catalog mode",
			spec: compSkill.Spec{
				CatalogMode: "sometimes",
			},
			errLike: "catalog_mode must be one of",
		},
		{
			name: "relative path",
			spec: compSkill.Spec{
				CustomerPaths: []string{"relative/path"},
			},
			errLike: "must be absolute",
		},
		{
			name: "relative user path",
			spec: compSkill.Spec{
				UserPaths: []string{"relative/path"},
			},
			errLike: "must be absolute",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := tt.spec
			spec.ApplyDefaults()
			err := spec.Validate()
			if tt.errLike == "" {
				if err != nil {
					t.Fatalf("Validate() error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.errLike) {
				t.Fatalf("Validate() error = %v, want %q", err, tt.errLike)
			}
		})
	}
}

func TestSkillComponentInitBuildsTheCatalog(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")

	spec := compSkill.Spec{CustomerPaths: []string{root}}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	if err := component.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	rt := runtime.NewRuntime()
	if err := component.Init(rt); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	catalog := component.GetCatalog()
	if catalog == nil {
		t.Fatal("GetCatalog() returned nil")
	}
	if _, ok := catalog.Get("dns-failure"); !ok {
		t.Fatalf("the catalog does not hold the skill: %+v", catalog.List())
	}
}

func TestSkillComponentInitRejectsAnInvalidSkill(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "broken-reference")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: broken-reference\ndescription: Use when the reference is missing.\n---\n\nRead `references/absent.md`.\n"
	if err := os.WriteFile(filepath.Join(dir, compSkill.SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}

	spec := compSkill.Spec{CustomerPaths: []string{root}}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	err := component.Init(runtime.NewRuntime())
	if err == nil || !strings.Contains(err.Error(), "broken-reference") || !strings.Contains(err.Error(), "absent.md") {
		t.Fatalf("Init() error = %v, want the skill and the reference file named", err)
	}
}

func TestSkillComponentDiscoversTheEnvironmentSkillsDirectory(t *testing.T) {
	// Keep the real home directory out of the test: the environment variable
	// must win over both user_paths and the default.
	t.Setenv("HOME", t.TempDir())
	environmentRoot := t.TempDir()
	writeSkill(t, environmentRoot, "env-skill", "Use when the environment directory applies.")
	configuredRoot := t.TempDir()
	writeSkill(t, configuredRoot, "configured-skill", "Use when the configured directory applies.")
	t.Setenv(compSkill.SkillsDirsEnv, environmentRoot)

	spec := compSkill.Spec{UserPaths: []string{configuredRoot}}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	rt := runtime.NewRuntime()
	if err := component.Init(rt); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	catalog := component.GetCatalog()
	if _, ok := catalog.Get("env-skill"); !ok {
		t.Fatalf("the environment skill is missing from the catalog: %+v", catalog.List())
	}
	if _, ok := catalog.Get("configured-skill"); ok {
		t.Fatalf("the configured user path was scanned although the environment variable was set: %+v", catalog.List())
	}
}

func TestSkillComponentInitSkipsAnInvalidUserSkill(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	root := t.TempDir()
	writeSkill(t, root, "clean-user", "Use when the user skill is clean.")
	writeSkillWithBody(t, root, "leaky-user", "Use when the user skill leaks.", "Set password: hunter2 before retrying.")

	spec := compSkill.Spec{UserPaths: []string{root}}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("Init() error = %v, want the invalid user skill skipped", err)
	}
	catalog := component.GetCatalog()
	if catalog == nil {
		t.Fatal("GetCatalog() returned nil")
	}
	if _, ok := catalog.Get("leaky-user"); ok {
		t.Fatalf("the invalid user-level skill entered the catalog: %+v", catalog.List())
	}
	if _, ok := catalog.Get("clean-user"); !ok {
		t.Fatalf("the clean user-level skill is missing: %+v", catalog.List())
	}
}

func TestSkillComponentSkippedInvalidUserSkillLetsBuiltinTakeOver(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	root := t.TempDir()
	writeSkillWithBody(t, root, "dubbo-cluster-bootstrap",
		"Use when the user skill is broken.", "Set password: hunter2 before retrying.")

	spec := compSkill.Spec{UserPaths: []string{root}}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("Init() error = %v, want the invalid user skill skipped", err)
	}
	got, ok := component.GetCatalog().Get("dubbo-cluster-bootstrap")
	if !ok {
		t.Fatal("the built-in skill is missing after the user skill was skipped")
	}
	if got.Source != compSkill.SourceBuiltin {
		t.Fatalf("the winning skill came from %q, want %q", got.Source, compSkill.SourceBuiltin)
	}
}

func TestSkillComponentAllowsConfiguredPrivateNetworks(t *testing.T) {
	root := t.TempDir()
	writeSkillWithBody(t, root, "kube-dns", "Use when CoreDNS resolution fails.", "kube-dns listens on 10.96.0.10.")

	spec := compSkill.Spec{
		CustomerPaths:       []string{root},
		AllowedPrivateCIDRs: []string{"10.96.0.0/12"},
	}
	spec.ApplyDefaults()
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	component := compSkill.NewComponent(spec)
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	catalog := component.GetCatalog()
	if _, ok := catalog.Get("kube-dns"); !ok {
		t.Fatalf("the skill with an allowlisted address is missing: %+v", catalog.List())
	}
}

func TestSkillComponentDisabledHasNoCatalog(t *testing.T) {
	disabled := false
	spec := compSkill.Spec{Enabled: &disabled}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	rt := runtime.NewRuntime()
	if err := component.Init(rt); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if component.GetCatalog() != nil {
		t.Fatal("a disabled component returned a catalog")
	}
	if rules := component.GetSkillRules(); rules != "" {
		t.Fatalf("a disabled component returned rules: %q", rules)
	}
}

func TestSkillComponentSkillRules(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")

	tests := []struct {
		name        string
		mode        string
		wantListing bool
	}{
		{name: "inline lists the catalog", mode: compSkill.CatalogModeInline, wantListing: true},
		{name: "search keeps the catalog out of the prompt", mode: compSkill.CatalogModeSearch, wantListing: false},
		{name: "auto inlines a small catalog", mode: compSkill.CatalogModeAuto, wantListing: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := compSkill.Spec{CustomerPaths: []string{root}, CatalogMode: tt.mode}
			spec.ApplyDefaults()
			component := compSkill.NewComponent(spec)
			rt := runtime.NewRuntime()
			if err := component.Init(rt); err != nil {
				t.Fatalf("Init() error: %v", err)
			}
			rules := component.GetSkillRules()
			if !strings.Contains(rules, "search_skills") {
				t.Fatalf("the rules do not mention the retrieval tool: %q", rules)
			}
			if !strings.Contains(rules, "never evidence about the system") {
				t.Fatalf("the rules do not state the trust boundary: %q", rules)
			}
			hasListing := strings.Contains(rules, "dns-failure")
			if hasListing != tt.wantListing {
				t.Fatalf("the catalog listing presence = %v, want %v: %q", hasListing, tt.wantListing, rules)
			}
		})
	}
}

func TestSkillComponentFactory(t *testing.T) {
	spec := compSkill.Spec{CustomerPaths: []string{"/etc/dubbo-admin/ai/skills"}}
	spec.ApplyDefaults()
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	component := compSkill.NewComponent(spec)
	if component.Name() != "skill" {
		t.Errorf("Name() = %q, want %q", component.Name(), "skill")
	}
}

func TestSkillComponentValidationAllowlistLoadsACuratedSkill(t *testing.T) {
	root := t.TempDir()
	writeSkillWithBody(t, root, "leaky", "Use when the curated skill leaks.", "Set password: hunter2 before retrying.")

	spec := compSkill.Spec{
		CustomerPaths:       []string{root},
		ValidationAllowlist: []string{"leaky"},
	}
	spec.ApplyDefaults()
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
	component := compSkill.NewComponent(spec)
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("Init() error = %v, want the allowlisted skill loaded", err)
	}
	if _, ok := component.GetCatalog().Get("leaky"); !ok {
		t.Fatalf("the allowlisted skill is missing: %+v", component.GetCatalog().List())
	}
}
