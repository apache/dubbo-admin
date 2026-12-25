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
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// maxReferenceFileSize caps the size of a file that may be attached to a
// skill. A reference file is read into the model context, so an unbounded file
// would cost a tool round without adding anything.
const maxReferenceFileSize = 256 * 1024

// allowedReferenceExtensions lists the file types a skill may attach. The set
// is deliberately narrow: a skill carries instructions, not data or binaries.
var allowedReferenceExtensions = map[string]bool{
	".md":  true,
	".txt": true,
}

// CatalogOptions configures the checks the catalog applies after discovery.
type CatalogOptions struct {
	// Policy is the sensitive-content policy applied when a reference file is
	// read. The zero value is the strict policy.
	Policy ContentPolicy
	// ValidationAllowlist names the skills whose sensitive-content findings
	// are tolerated. Their findings are still logged, both at startup and when
	// a reference file is read.
	ValidationAllowlist []string
}

// catalog is the in-memory view of every source of skills.
type catalog struct {
	mu        sync.RWMutex
	sources   []Source
	entries   map[string]catalogEntry
	names     []string
	index     *index
	policy    ContentPolicy
	allowlist validationAllowlist
}

// catalogEntry keeps the reading coordinates of a skill next to it. The
// source is kept instead of an fs.FS because a directory source must open a
// root confined to the skill directory for every read; os.DirFS would follow
// a symlink out of it.
type catalogEntry struct {
	skill  Skill
	source Source
}

// NewCatalog returns an empty catalog over the given sources. Call Refresh to
// scan the sources; a catalog that has not been refreshed lists no skills. The
// sources are scanned in priority order: the first source that offers a skill
// name wins.
func NewCatalog(sources ...Source) Catalog {
	return NewCatalogWithOptions(CatalogOptions{}, sources...)
}

// NewCatalogWithOptions returns an empty catalog over the given sources with
// the given runtime options. Call Refresh to scan the sources.
func NewCatalogWithOptions(options CatalogOptions, sources ...Source) Catalog {
	sorted := make([]Source, len(sources))
	copy(sorted, sources)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Priority() < sorted[j].Priority() })
	return &catalog{
		sources:   sorted,
		entries:   map[string]catalogEntry{},
		policy:    options.Policy,
		allowlist: newValidationAllowlist(options.ValidationAllowlist),
	}
}

// Refresh rescans the sources and rebuilds the index.
func (c *catalog) Refresh() error { return c.rebuild() }

// List returns every active skill.
func (c *catalog) List() []SkillDesc { return c.listActive() }

// Get returns the full skill with the given name.
func (c *catalog) Get(name string) (Skill, bool) { return c.getSkill(name) }

// Search returns the skills that match the query.
func (c *catalog) Search(query string, topK int) []SkillDesc { return c.searchIndex(query, topK) }

// ReadFile returns the content of a file attached to a skill.
func (c *catalog) ReadFile(name, relPath string) ([]byte, error) {
	return c.readSkillFile(name, relPath)
}

// rebuild rescans every source and rebuilds the catalog and its index.
func (c *catalog) rebuild() error {
	entries := map[string]catalogEntry{}
	var names []string
	var skills []Skill
	for _, source := range c.sources {
		found, err := source.Discover()
		if err != nil {
			return fmt.Errorf("discover skills from %s: %w", source.Name(), err)
		}
		for _, skill := range found {
			if kept, exists := entries[skill.Name]; exists {
				// The earlier source has the higher priority. A deployment
				// that shadows a built-in skill is a supported configuration,
				// not an error, but the operator can see which asset lost.
				slog.Default().Info("Skill asset overridden by a higher-priority source",
					"skill", skill.Name,
					"overridden_source", skill.Source,
					"kept_source", kept.skill.Source)
				continue
			}
			entries[skill.Name] = catalogEntry{skill: skill, source: source}
			names = append(names, skill.Name)
			skills = append(skills, skill)
		}
	}
	sort.Strings(names)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = entries
	c.names = names
	c.index = newIndex(skills)
	return nil
}

// listActive returns the active skills.
func (c *catalog) listActive() []SkillDesc {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]SkillDesc, 0, len(c.names))
	for _, name := range c.names {
		result = append(result, SkillDesc{
			Name:        c.entries[name].skill.Name,
			Description: c.entries[name].skill.Description,
			Source:      c.entries[name].skill.Source,
		})
	}
	return result
}

// getSkill returns one skill.
func (c *catalog) getSkill(name string) (Skill, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry, ok := c.entries[name]
	if !ok {
		return Skill{}, false
	}
	return entry.skill, true
}

// searchIndex returns the skills that match the query.
func (c *catalog) searchIndex(query string, topK int) []SkillDesc {
	c.mu.RLock()
	index := c.index
	c.mu.RUnlock()
	return index.search(query, topK)
}

// readSkillFile returns the content of a file attached to a skill. The path is
// relative to the skill directory and may not leave it, neither through ".."
// components nor through a symbolic link.
func (c *catalog) readSkillFile(name, relPath string) ([]byte, error) {
	c.mu.RLock()
	entry, ok := c.entries[name]
	c.mu.RUnlock()
	if !ok {
		return nil, errNoSuchSkill(name)
	}
	clean, err := safeReferencePath(relPath)
	if err != nil {
		return nil, err
	}
	fsys, dir, closeFS, err := openSkillFS(entry.source, entry.skill)
	if err != nil {
		return nil, fmt.Errorf("open the directory of skill %q: %w", name, err)
	}
	defer func() { _ = closeFS() }()
	data, err := readLimitedFile(fsys, path.Join(dir, clean), maxReferenceFileSize)
	if err != nil {
		return nil, fmt.Errorf("read %s of skill %q: %w", relPath, name, err)
	}
	// The startup check cannot cover a reference file that was added or
	// modified after the scan. Re-check the bytes that are about to enter the
	// model context. A skill named in validation_allowlist is exempt, because
	// its findings are an explicit operator decision.
	if kinds := ValidateSkillContent(string(data), c.policy); len(kinds) > 0 {
		findings := strings.Join(kinds, ", ")
		if c.allowlist.contains(name) {
			slog.Default().Warn("Serving a reference file with sensitive-content findings because its skill is in validation_allowlist",
				"skill", name, "path", clean, "findings", findings)
		} else {
			return nil, fmt.Errorf("reference file %s of skill %q carries sensitive content (%s); it may have changed after startup", clean, name, findings)
		}
	}
	return data, nil
}

// readLimitedFile reads a file from fsys and rejects it when it holds more than
// max bytes. The read stops at max+1 bytes, so an oversized file is refused
// without being buffered in memory first.
func readLimitedFile(fsys fs.FS, name string, max int64) ([]byte, error) {
	file, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("file is larger than %d bytes", max)
	}
	return data, nil
}

// openSkillFS returns a file system and the directory of the skill inside it.
// The skill's own Dir is authoritative: a built-in skill may live in a
// directory whose name differs from its frontmatter name. A directory source
// is rooted at the skill directory itself, so a reference path cannot escape
// it with a symbolic link. The caller must call closeFS.
func openSkillFS(source Source, skill Skill) (fs.FS, string, func() error, error) {
	switch s := source.(type) {
	case *EmbeddedSource:
		return s.fsys, skill.Dir, func() error { return nil }, nil
	case *DirSource:
		root, err := os.OpenRoot(skill.Dir)
		if err != nil {
			return nil, "", nil, err
		}
		return root.FS(), ".", root.Close, nil
	default:
		return nil, "", nil, fmt.Errorf("unsupported skill source %q", source.Name())
	}
}

// safeReferencePath validates a reference path against the skill directory.
func safeReferencePath(relPath string) (string, error) {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" {
		return "", fmt.Errorf("reference path is required")
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("reference path %q must be relative to the skill directory", relPath)
	}
	if strings.Contains(trimmed, "\\") {
		return "", fmt.Errorf("reference path %q must use forward slashes", relPath)
	}
	clean := path.Clean(trimmed)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("reference path %q must stay inside the skill directory", relPath)
	}
	ext := strings.ToLower(path.Ext(clean))
	if !allowedReferenceExtensions[ext] {
		return "", fmt.Errorf("reference file extension %q is not allowed; use %s", ext, ".md or .txt")
	}
	return clean, nil
}
