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
	"io/fs"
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

// catalog is the in-memory view of every source of skills.
type catalog struct {
	mu      sync.RWMutex
	sources []Source
	entries map[string]catalogEntry
	names   []string
	index   *index
}

// catalogEntry keeps the reading coordinates of a skill next to it.
type catalogEntry struct {
	skill Skill
	fsys  fs.FS
	dir   string
}

// NewCatalog returns a catalog over the given sources. The sources are scanned
// in priority order: the first source that offers a skill name wins.
func NewCatalog(sources ...Source) Catalog {
	sorted := make([]Source, len(sources))
	copy(sorted, sources)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Priority() < sorted[j].Priority() })
	c := &catalog{sources: sorted, entries: map[string]catalogEntry{}}
	_ = c.rebuild()
	return c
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
			if _, exists := entries[skill.Name]; exists {
				// The earlier source has the higher priority. The overridden
				// asset is recorded in the catalog log rather than blocking
				// the startup: a deployment that shadows a built-in skill is
				// a supported configuration, not an error.
				continue
			}
			entries[skill.Name] = catalogEntry{skill: skill, fsys: sourceFS(source), dir: sourceDir(source, skill)}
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
// relative to the skill directory and may not leave it.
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
	full := path.Join(entry.dir, clean)
	data, err := fs.ReadFile(entry.fsys, full)
	if err != nil {
		return nil, fmt.Errorf("read %s of skill %q: %w", relPath, name, err)
	}
	if len(data) > maxReferenceFileSize {
		return nil, fmt.Errorf("reference file %s of skill %q is larger than %d bytes", relPath, name, maxReferenceFileSize)
	}
	return data, nil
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

// sourceFS returns the file system the source reads from.
func sourceFS(source Source) fs.FS {
	switch s := source.(type) {
	case *EmbeddedSource:
		return s.fsys
	case *DirSource:
		return os.DirFS(s.root)
	default:
		return nil
	}
}

// sourceDir returns the directory of the skill inside the source file system.
func sourceDir(source Source, skill Skill) string {
	switch s := source.(type) {
	case *EmbeddedSource:
		return path.Join(s.root, skill.Name)
	case *DirSource:
		return skill.Name
	default:
		return skill.Dir
	}
}
