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
	"strings"
	"testing"
)

func TestCatalogAllowlistServesAReferenceFileWithFindings(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "leaky-ref", "Use when the reference leaks.", "Read `references/detail.md` before acting.")
	writeReference(t, dir, "references/detail.md", "Set password: hunter2 before retrying.")

	source := NewDirSource(root, SourceCustomer, 0)
	source.SetValidationAllowlist([]string{"leaky-ref"})
	catalog := NewCatalogWithOptions(CatalogOptions{ValidationAllowlist: []string{"leaky-ref"}}, source)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error: %v", err)
	}
	content, err := catalog.ReadFile("leaky-ref", "references/detail.md")
	if err != nil {
		t.Fatalf("ReadFile() error = %v, want the allowlisted finding served", err)
	}
	if !strings.Contains(string(content), "hunter2") {
		t.Fatalf("ReadFile() = %q, want the reference content", content)
	}
}

func TestCatalogReadFileRejectsSensitiveContentChangedAfterStartup(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "changed", "Use when the reference changes.", "Read `references/detail.md` before acting.")
	writeReference(t, dir, "references/detail.md", "the detail")
	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))

	writeReference(t, dir, "references/detail.md", "Set password: hunter2 before retrying.")

	_, err := catalog.ReadFile("changed", "references/detail.md")
	if err == nil || !strings.Contains(err.Error(), "sensitive content") ||
		!strings.Contains(err.Error(), "credential assignment") || !strings.Contains(err.Error(), "changed after startup") {
		t.Fatalf("ReadFile() error = %v, want the changed reference rejected", err)
	}
}

func TestCatalogReadFileRejectsASensitiveFileAddedAfterStartup(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "grew", "Use when a file appears later.", "body without references")
	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))

	writeReference(t, dir, "references/new.md", "api_key: hunter2")

	_, err := catalog.ReadFile("grew", "references/new.md")
	if err == nil || !strings.Contains(err.Error(), "sensitive content") ||
		!strings.Contains(err.Error(), "credential assignment") {
		t.Fatalf("ReadFile() error = %v, want the added file rejected", err)
	}
}

func TestCatalogReadFileServesChangedCleanContent(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "clean-change", "Use when the reference changes to clean content.", "Read `references/detail.md` before acting.")
	writeReference(t, dir, "references/detail.md", "the detail")
	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))

	writeReference(t, dir, "references/detail.md", "the updated detail")

	content, err := catalog.ReadFile("clean-change", "references/detail.md")
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if string(content) != "the updated detail" {
		t.Fatalf("ReadFile() = %q, want the updated clean content", content)
	}
}
