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
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// mustCatalog builds a catalog over the sources and scans them once. A scan
// failure is fatal for the test.
func mustCatalog(t *testing.T, sources ...Source) Catalog {
	t.Helper()
	catalog := NewCatalog(sources...)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error: %v", err)
	}
	return catalog
}

// writeSkillDir creates a skill directory with the given name, description
// and body, and returns the directory.
func writeSkillDir(t *testing.T, root, name, description, body string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
	return dir
}

func TestCatalogMergesSourcesByPriority(t *testing.T) {
	enterprise := t.TempDir()
	customer := t.TempDir()
	writeSkillDir(t, enterprise, "shared-name", "Use when the enterprise manual applies.", "enterprise body")
	writeSkillDir(t, customer, "shared-name", "Use when the customer environment applies.", "customer body")
	writeSkillDir(t, customer, "customer-only", "Use when only the customer has this.", "customer only body")

	catalog := mustCatalog(t,
		NewDirSource(enterprise, SourceEnterprise, 0),
		NewDirSource(customer, SourceCustomer, 1),
	)

	skills := catalog.List()
	if len(skills) != 2 {
		t.Fatalf("List() returned %d skills, want 2: %+v", len(skills), skills)
	}
	shared, ok := catalog.Get("shared-name")
	if !ok {
		t.Fatal("the shared skill is missing")
	}
	if shared.Source != SourceEnterprise {
		t.Errorf("the shared skill came from %q, want %q", shared.Source, SourceEnterprise)
	}
	if !strings.Contains(shared.Body, "enterprise body") {
		t.Errorf("the enterprise body did not win: %q", shared.Body)
	}
}

func TestCatalogLogsAnOverriddenSkill(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	enterprise := t.TempDir()
	customer := t.TempDir()
	writeSkillDir(t, enterprise, "shared-name", "Use when the enterprise manual applies.", "enterprise body")
	writeSkillDir(t, customer, "shared-name", "Use when the customer environment applies.", "customer body")

	mustCatalog(t,
		NewDirSource(enterprise, SourceEnterprise, 0),
		NewDirSource(customer, SourceCustomer, 1),
	)
	if got := logs.String(); !strings.Contains(got, "overridden") || !strings.Contains(got, "shared-name") ||
		!strings.Contains(got, SourceCustomer) || !strings.Contains(got, SourceEnterprise) {
		t.Fatalf("the override was not logged with both sources: %q", got)
	}
}

func TestCatalogKeepsBuiltInSkillsAsTheLowestPriority(t *testing.T) {
	customer := t.TempDir()
	writeSkillDir(t, customer, "dubbo-cluster-bootstrap", "Use when the deployment overrides a built-in skill.", "customer body")

	catalog := mustCatalog(t,
		NewDirSource(customer, SourceCustomer, 0),
		NewEmbeddedSource(),
	)

	skill, ok := catalog.Get("dubbo-cluster-bootstrap")
	if !ok {
		t.Fatal("the built-in skill is missing")
	}
	if skill.Source != SourceCustomer {
		t.Errorf("the built-in skill came from %q, want the customer override", skill.Source)
	}
	if !strings.Contains(skill.Body, "customer body") {
		t.Errorf("the customer body did not win: %q", skill.Body)
	}
}

func TestCatalogServesTheBuiltInSkills(t *testing.T) {
	catalog := mustCatalog(t, NewEmbeddedSource())
	skills := catalog.List()
	if len(skills) == 0 {
		t.Fatal("the built-in skills are missing")
	}
	found := false
	for _, s := range skills {
		if s.Name == "dubbo-cluster-bootstrap" {
			found = true
			if s.Source != SourceBuiltin {
				t.Errorf("the built-in skill came from %q", s.Source)
			}
		}
	}
	if !found {
		t.Fatalf("the cluster bootstrap skill is missing: %+v", skills)
	}
}

func TestEmbeddedSourceValidatesTheSkillName(t *testing.T) {
	source := &EmbeddedSource{
		fsys: fstest.MapFS{
			"builtin/wrong-dir/SKILL.md": &fstest.MapFile{
				Data: []byte("---\nname: other-name\ndescription: Use when the name does not match.\n---\n\nbody\n"),
			},
		},
		root:     "builtin",
		priority: 100,
	}
	_, err := source.Discover()
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("Discover() error = %v, want a name mismatch", err)
	}
}

func TestCatalogRefreshRejectsABrokenSkill(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "good", "Use when the skill is valid.", "body")
	broken := filepath.Join(root, "broken")
	if err := os.MkdirAll(broken, 0o750); err != nil {
		t.Fatalf("create broken directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(broken, SkillFileName), []byte("no frontmatter here"), 0o600); err != nil {
		t.Fatalf("write broken skill: %v", err)
	}

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "frontmatter") {
		t.Fatalf("Refresh() error = %v, want the broken skill named", err)
	}
}

func TestCatalogRefreshRejectsANameMismatch(t *testing.T) {
	root := t.TempDir()
	mismatched := filepath.Join(root, "mismatched")
	if err := os.MkdirAll(mismatched, 0o750); err != nil {
		t.Fatalf("create mismatched directory: %v", err)
	}
	content := "---\nname: something-else\ndescription: Use when the name does not match.\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(mismatched, SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write mismatched skill: %v", err)
	}

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	if err := catalog.Refresh(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("Refresh() error = %v, want a name mismatch", err)
	}
}

func TestCatalogIgnoresHiddenDirectories(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "active", "Use when the skill is active.", "body")
	hidden := filepath.Join(root, ".hidden")
	if err := os.MkdirAll(hidden, 0o750); err != nil {
		t.Fatalf("create hidden directory: %v", err)
	}
	content := "---\nname: hidden\ndescription: Use when the skill is hidden.\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(hidden, SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write hidden skill: %v", err)
	}

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	skills := catalog.List()
	if len(skills) != 1 || skills[0].Name != "active" {
		t.Fatalf("List() = %+v, want only the active skill", skills)
	}
}

func TestCatalogRefreshPicksUpNewSkills(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "first", "Use when only the first skill exists.", "body")

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	if len(catalog.List()) != 1 {
		t.Fatalf("List() = %+v, want one skill", catalog.List())
	}
	writeSkillDir(t, root, "second", "Use when the second skill appears.", "body")
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error: %v", err)
	}
	if len(catalog.List()) != 2 {
		t.Fatalf("List() = %+v, want two skills after the refresh", catalog.List())
	}
}

func TestCatalogListIsSorted(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "zebra", "Use when the name sorts last.", "body")
	writeSkillDir(t, root, "alpha", "Use when the name sorts first.", "body")

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	skills := catalog.List()
	if len(skills) != 2 || skills[0].Name != "alpha" || skills[1].Name != "zebra" {
		t.Fatalf("List() = %+v, want the skills sorted by name", skills)
	}
}

func TestCatalogMissingDirectoryIsEmpty(t *testing.T) {
	catalog := mustCatalog(t, NewDirSource(filepath.Join(t.TempDir(), "absent"), SourceCustomer, 0))
	if len(catalog.List()) != 0 {
		t.Fatalf("List() = %+v, want no skills", catalog.List())
	}
}

func TestCatalogReadFile(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "with-reference", "Use when the reference matters.", "body")
	references := filepath.Join(dir, "references")
	if err := os.MkdirAll(references, 0o750); err != nil {
		t.Fatalf("create references directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(references, "detail.md"), []byte("the detail"), 0o600); err != nil {
		t.Fatalf("write reference: %v", err)
	}

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	content, err := catalog.ReadFile("with-reference", "references/detail.md")
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if string(content) != "the detail" {
		t.Errorf("ReadFile() = %q, want %q", content, "the detail")
	}
}

func TestCatalogReadsABuiltinReferenceFromTheSkillDirectory(t *testing.T) {
	catalog := mustCatalog(t, NewEmbeddedSource())
	content, err := catalog.ReadFile("dubbo-cluster-bootstrap", "references/logging.md")
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if len(content) == 0 {
		t.Fatal("ReadFile() returned no content for the built-in reference")
	}
}

func TestCatalogReadFileRejectsUnsafePaths(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "guarded", "Use when the path matters.", "body")
	if err := os.WriteFile(filepath.Join(dir, "payload.sh"), []byte("echo secret"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	tests := []struct {
		name    string
		path    string
		errLike string
	}{
		{name: "empty", path: "", errLike: "is required"},
		{name: "absolute", path: "/etc/passwd", errLike: "must be relative"},
		{name: "traversal", path: "../../etc/passwd", errLike: "must stay inside"},
		{name: "traversal in the middle", path: "references/../../../etc/passwd", errLike: "must stay inside"},
		{name: "disallowed extension", path: "payload.sh", errLike: "not allowed"},
		{name: "missing file", path: "references/absent.md", errLike: "read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := catalog.ReadFile("guarded", tt.path)
			if err == nil || !strings.Contains(err.Error(), tt.errLike) {
				t.Fatalf("ReadFile() error = %v, want %q", err, tt.errLike)
			}
		})
	}
}

func TestCatalogReadFileRejectsAnUnknownSkill(t *testing.T) {
	catalog := mustCatalog(t, NewEmbeddedSource())
	if _, err := catalog.ReadFile("no-such-skill", "references/detail.md"); err == nil {
		t.Fatal("ReadFile() accepted an unknown skill")
	}
}

func TestCatalogRefreshRejectsAnOversizedReference(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "huge", "Use when the file is too large.", "body")
	oversized := make([]byte, maxReferenceFileSize+1)
	if err := os.WriteFile(filepath.Join(dir, "large.md"), oversized, 0o600); err != nil {
		t.Fatalf("write oversized file: %v", err)
	}
	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	if err := catalog.Refresh(); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("Refresh() error = %v, want a size error", err)
	}
}

func TestCatalogReadFileRejectsAnOversizedFile(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "huge", "Use when the file grows after the scan.", "body")
	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error: %v", err)
	}
	// The file appears after the scan: read_skill_file must still cap it.
	oversized := make([]byte, maxReferenceFileSize+1)
	if err := os.WriteFile(filepath.Join(dir, "large.md"), oversized, 0o600); err != nil {
		t.Fatalf("write oversized file: %v", err)
	}
	if _, err := catalog.ReadFile("huge", "large.md"); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("ReadFile() error = %v, want a size error", err)
	}
}

func TestCatalogReadFileAcceptsTheSizeLimit(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "at-limit", "Use when the file is exactly at the limit.", "body")
	content := bytes.Repeat([]byte("a"), maxReferenceFileSize)
	if err := os.WriteFile(filepath.Join(dir, "limit.md"), content, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	catalog := mustCatalog(t, NewDirSource(root, SourceCustomer, 0))
	got, err := catalog.ReadFile("at-limit", "limit.md")
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if len(got) != maxReferenceFileSize {
		t.Fatalf("ReadFile() returned %d bytes, want %d", len(got), maxReferenceFileSize)
	}
}

// countingFile records how many bytes were consumed from its reader.
type countingFile struct {
	reader io.Reader
	read   int
}

func (f *countingFile) Read(p []byte) (int, error) {
	n, err := f.reader.Read(p)
	f.read += n
	return n, err
}

func (f *countingFile) Close() error { return nil }

func (f *countingFile) Stat() (fs.FileInfo, error) { return nil, nil }

type countingFS struct{ file *countingFile }

func (c *countingFS) Open(string) (fs.File, error) { return c.file, nil }

func TestReadLimitedFileStopsAtTheLimit(t *testing.T) {
	content := bytes.Repeat([]byte("a"), maxReferenceFileSize+4096)
	file := &countingFile{reader: bytes.NewReader(content)}
	_, err := readLimitedFile(&countingFS{file: file}, "large.md", maxReferenceFileSize)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("readLimitedFile() error = %v, want a size error", err)
	}
	if file.read > maxReferenceFileSize+1 {
		t.Fatalf("readLimitedFile() consumed %d bytes, want at most %d", file.read, maxReferenceFileSize+1)
	}
}

func TestCatalogRefreshRejectsAnEscapingSymlinkedReference(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "symlink-escape", "Use when the reference symlink escapes.", "Read `references/escape.md` before acting.")
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("# outside the skill directory\n"), 0o600); err != nil {
		t.Fatalf("write the outside file: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o750); err != nil {
		t.Fatalf("create references directory: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "references", "escape.md")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}

	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "symlink-escape") || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("Refresh() error = %v, want the escaping symlink rejected", err)
	}
}

func TestCatalogReadFileRejectsAnEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	dir := writeSkillDir(t, root, "swapped", "Use when the reference changes after the scan.", "Read `references/detail.md` before acting.")
	writeReference(t, dir, "references/detail.md", "the detail")
	catalog := NewCatalog(NewDirSource(root, SourceCustomer, 0))
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("the outside content"), 0o600); err != nil {
		t.Fatalf("write the outside file: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "references", "detail.md")); err != nil {
		t.Fatalf("remove the reference: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "references", "detail.md")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}

	if _, err := catalog.ReadFile("swapped", "references/detail.md"); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("ReadFile() error = %v, want the escaping symlink rejected", err)
	}
}
