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

package skill

import (
	"bytes"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// writeReference creates one reference file inside a skill directory.
func writeReference(t *testing.T, skillDir, relPath, content string) {
	t.Helper()
	full := filepath.Join(skillDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatalf("create the reference directory: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write the reference file: %v", err)
	}
}

func TestCatalogAcceptsAValidReference(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "with-reference", "Use when the reference matters.", "Read `references/detail.md` before acting.")
	writeReference(t, dir, "references/detail.md", "# Detail\n")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error: %v", err)
	}
	if _, ok := catalog.Get("with-reference"); !ok {
		t.Fatalf("the valid skill is missing from the catalog: %+v", catalog.List())
	}
}

func TestCatalogRefreshRejectsAMissingReference(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "broken-reference", "Use when the reference is missing.", "Read `references/absent.md` before acting.")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "broken-reference") ||
		!strings.Contains(err.Error(), "absent.md") || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("Refresh() error = %v, want the missing reference named", err)
	}
}

func TestCatalogRefreshRejectsAnEscapingReference(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "escaping-reference", "Use when the reference escapes.", "Read `references/../../outside.md` before acting.")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "must stay inside") {
		t.Fatalf("Refresh() error = %v, want a path escape rejection", err)
	}
}

func TestCatalogRefreshRejectsAnUnexpectedReferenceType(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "script-reference", "Use when the reference has the wrong type.", "Run `references/payload.sh`.")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("Refresh() error = %v, want a disallowed extension", err)
	}
}

func TestCatalogRefreshRejectsASensitiveDescription(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "leaky-description")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: leaky-description\ndescription: \"Set password: hunter2 before retrying.\"\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "description carries sensitive content") ||
		!strings.Contains(err.Error(), "credential assignment") {
		t.Fatalf("Refresh() error = %v, want the description rejection", err)
	}
}

func TestCatalogRefreshRejectsASensitiveReferencedFile(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "leaky-reference", "Use when a reference leaks.", "Read `references/detail.md` before acting.")
	writeReference(t, dir, "references/detail.md", "Set password: hunter2 before retrying.")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "references/detail.md") ||
		!strings.Contains(err.Error(), "sensitive content") || !strings.Contains(err.Error(), "credential assignment") {
		t.Fatalf("Refresh() error = %v, want the reference rejection", err)
	}
}

func TestCatalogRefreshRejectsASensitiveUnreferencedFile(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "leaky-extra", "Use when an unreferenced file leaks.", "body without references")
	writeReference(t, dir, "notes/extra.txt", "api_key: hunter2")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "notes/extra.txt") ||
		!strings.Contains(err.Error(), "credential assignment") {
		t.Fatalf("Refresh() error = %v, want the unreferenced file rejection", err)
	}
}

func TestCatalogSkipsAnInvalidUserSkill(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "leaky-user", "Use when the user skill leaks.", "Set password: hunter2 before retrying.")
	writeSkillDir(t, root, "clean-user", "Use when the user skill is clean.", "body")

	var logs bytes.Buffer
	source := NewDirSource(root, SourceUser, 0)
	source.logger = slog.New(slog.NewTextHandler(&logs, nil))
	catalog := NewCatalog(source)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error = %v, want the user skill skipped", err)
	}
	if _, ok := catalog.Get("leaky-user"); ok {
		t.Fatal("the invalid user-level skill entered the catalog")
	}
	if _, ok := catalog.Get("clean-user"); !ok {
		t.Fatal("the clean user-level skill is missing from the catalog")
	}
	if got := logs.String(); !strings.Contains(got, "Skipping a user-level skill") || !strings.Contains(got, "leaky-user") {
		t.Fatalf("the skip was not logged at ERROR with the skill name: %q", got)
	}
}

func TestCatalogFailsOnAnInvalidCuratedSkill(t *testing.T) {
	for _, source := range []string{SourceEnterprise, SourceCustomer} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			writeSkillDir(t, root, "leaky", "Use when the curated skill leaks.", "Set password: hunter2 before retrying.")

			catalog := NewCatalog(NewDirSource(root, source, 0))
			err := catalog.Refresh()
			if err == nil || !strings.Contains(err.Error(), "sensitive content") {
				t.Fatalf("Refresh() error = %v, want the invalid curated skill to fail the scan", err)
			}
		})
	}
}

func TestCatalogRefreshRejectsSensitiveContent(t *testing.T) {
	tests := []struct {
		name string
		body string
		kind string
	}{
		{
			name: "credential assignment",
			body: "Set password: hunter2 before retrying.",
			kind: "credential assignment",
		},
		{
			name: "private key",
			body: "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----",
			kind: "private key",
		},
		{
			name: "url credential",
			body: "Open https://admin:hunter2@example.com/api and retry.",
			kind: "url credential",
		},
		{
			name: "private address",
			body: "Connect to 10.1.2.3 and retry.",
			kind: "private address",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeSkillDir(t, root, "leaky", "Use when the body leaks.", tt.body)

			catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
			err := catalog.Refresh()
			if err == nil || !strings.Contains(err.Error(), "sensitive content") || !strings.Contains(err.Error(), tt.kind) {
				t.Fatalf("Refresh() error = %v, want %q", err, tt.kind)
			}
		})
	}
}

// writeMetadataSkill creates a skill with optional frontmatter metadata fields.
func writeMetadataSkill(t *testing.T, root, name, description, appliesTo, origin, body string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n"
	if appliesTo != "" {
		content += "applies_to: " + appliesTo + "\n"
	}
	if origin != "" {
		content += "origin: " + origin + "\n"
	}
	content += "---\n\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
	return dir
}

func TestCatalogRefreshRejectsSensitiveAppliesToAcrossCuratedSources(t *testing.T) {
	for _, source := range []string{SourceEnterprise, SourceCustomer} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			writeMetadataSkill(t, root, "leaky-applies", "Use when the skill applies.", "10.1.2.3", "", "body")

			catalog := NewCatalog(NewDirSource(root, source, 0))
			err := catalog.Refresh()
			if err == nil || !strings.Contains(err.Error(), "applies_to carries sensitive content") ||
				!strings.Contains(err.Error(), "private address") {
				t.Fatalf("Refresh() error = %v, want the applies_to rejection", err)
			}
		})
	}
}

func TestCatalogSkipsUserSkillWithSensitiveAppliesTo(t *testing.T) {
	root := t.TempDir()
	writeMetadataSkill(t, root, "leaky-applies", "Use when the user skill leaks.", "10.1.2.3", "", "body")
	writeMetadataSkill(t, root, "clean-user", "Use when the user skill is clean.", "dubbo 3.3", "", "body")

	var logs bytes.Buffer
	source := NewDirSource(root, SourceUser, 0)
	source.logger = slog.New(slog.NewTextHandler(&logs, nil))
	catalog := NewCatalog(source)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error = %v, want the invalid user skill skipped", err)
	}
	if _, ok := catalog.Get("leaky-applies"); ok {
		t.Fatal("the user skill with sensitive applies_to entered the catalog")
	}
	if _, ok := catalog.Get("clean-user"); !ok {
		t.Fatal("the clean user skill is missing from the catalog")
	}
	if got := logs.String(); !strings.Contains(got, "Skipping a user-level skill") ||
		!strings.Contains(got, "leaky-applies") || !strings.Contains(got, "applies_to carries sensitive content") {
		t.Fatalf("the skip did not report the metadata finding: %q", got)
	}
}

func TestEmbeddedSourceRejectsSensitiveMetadata(t *testing.T) {
	source := &EmbeddedSource{
		fsys: fstest.MapFS{
			"builtin/leaky/SKILL.md": &fstest.MapFile{
				Data: []byte("---\nname: leaky\ndescription: Use when the embedded skill leaks.\napplies_to: 10.1.2.3\n---\n\nbody\n"),
			},
		},
		root:     "builtin",
		priority: 100,
	}
	_, err := source.Discover()
	if err == nil || !strings.Contains(err.Error(), "applies_to carries sensitive content") ||
		!strings.Contains(err.Error(), "private address") {
		t.Fatalf("Discover() error = %v, want the metadata rejection", err)
	}
}

func TestCatalogRefreshRejectsSensitiveName(t *testing.T) {
	root := t.TempDir()
	writeMetadataSkill(t, root, "10.1.2.3", "Use when the name leaks.", "", "", "body")

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "name carries sensitive content") ||
		!strings.Contains(err.Error(), "private address") {
		t.Fatalf("Refresh() error = %v, want the name rejection", err)
	}
}

func TestCatalogValidationAllowlistToleratesSensitiveMetadata(t *testing.T) {
	root := t.TempDir()
	writeMetadataSkill(t, root, "leaky-meta", "Use when the curated skill applies.", "10.1.2.3", "", "body")

	var logs bytes.Buffer
	source := NewDirSource(root, SourceCustomer, 0)
	source.logger = slog.New(slog.NewTextHandler(&logs, nil))
	source.SetValidationAllowlist([]string{"leaky-meta"})

	catalog := NewCatalog(source)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error = %v, want the allowlisted metadata tolerated", err)
	}
	if _, ok := catalog.Get("leaky-meta"); !ok {
		t.Fatalf("the allowlisted skill is missing: %+v", catalog.List())
	}
	got := logs.String()
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, "applies_to carries sensitive content") {
		t.Fatalf("the tolerated metadata finding was not logged as a warning: %q", got)
	}
}

func TestCatalogRefreshAllowsConfiguredPrivateMetadata(t *testing.T) {
	root := t.TempDir()
	writeMetadataSkill(t, root, "kube-dns", "Use when CoreDNS resolution fails.", "10.96.0.10", "", "body")
	_, network, err := net.ParseCIDR("10.96.0.0/12")
	if err != nil {
		t.Fatalf("parse the test CIDR: %v", err)
	}

	policy := ContentPolicy{AllowedPrivateCIDRs: []*net.IPNet{network}}
	source := NewDirSource(root, SourceCustomer, 0)
	source.policy = policy
	catalog := NewCatalogWithOptions(CatalogOptions{Policy: policy}, source)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error = %v, want the allowlisted metadata address accepted", err)
	}
	if _, ok := catalog.Get("kube-dns"); !ok {
		t.Fatalf("the skill with an allowlisted metadata address is missing: %+v", catalog.List())
	}
}
