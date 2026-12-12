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
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// builtinSkills carries the product's own skills in the binary. They have the
// lowest priority: a deployment that mounts its own skill with the same name
// overrides them.
//
//go:embed builtin
var builtinSkills embed.FS

// Source discovers the skills of one origin.
type Source interface {
	// Name is the source identifier, one of SourceBuiltin, SourceEnterprise,
	// SourceCustomer or SourceUser.
	Name() string
	// Priority orders the sources against each other. A lower value wins.
	Priority() int
	// Discover returns the skills this source holds.
	Discover() ([]Skill, error)
}

// validationAllowlist is the set of skill names whose sensitive-content
// findings are tolerated. A nil set tolerates nothing.
type validationAllowlist map[string]struct{}

// newValidationAllowlist trims the configured names and drops blank entries.
func newValidationAllowlist(names []string) validationAllowlist {
	if len(names) == 0 {
		return nil
	}
	set := make(validationAllowlist, len(names))
	for _, name := range names {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}

// contains reports whether name is allowlisted.
func (a validationAllowlist) contains(name string) bool {
	_, ok := a[name]
	return ok
}

// EmbeddedSource serves the skills carried by the binary.
type EmbeddedSource struct {
	fsys      fs.FS
	root      string
	priority  int
	logger    *slog.Logger
	policy    ContentPolicy
	allowlist validationAllowlist
}

// NewEmbeddedSource returns the source of the built-in skills.
func NewEmbeddedSource() *EmbeddedSource {
	return &EmbeddedSource{fsys: builtinSkills, root: "builtin", priority: 100}
}

// Name returns SourceBuiltin.
func (s *EmbeddedSource) Name() string { return SourceBuiltin }

// Priority returns the priority of the built-in skills, the lowest one.
func (s *EmbeddedSource) Priority() int { return s.priority }

// SetValidationAllowlist marks skill names whose sensitive-content findings are
// logged as warnings instead of failing discovery. Structural errors are never
// tolerated.
func (s *EmbeddedSource) SetValidationAllowlist(names []string) {
	s.allowlist = newValidationAllowlist(names)
}

// loggerOrDefault returns the logger of the source, or the process logger when
// the source was built without one.
func (s *EmbeddedSource) loggerOrDefault() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

// Discover walks the embedded tree and parses every SKILL.md it finds.
func (s *EmbeddedSource) Discover() ([]Skill, error) {
	var skills []Skill
	err := fs.WalkDir(s.fsys, s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != SkillFileName {
			return nil
		}
		data, readErr := fs.ReadFile(s.fsys, p)
		if readErr != nil {
			return readErr
		}
		parsed, parseErr := ParseSkillFile(data)
		if parseErr != nil {
			return fmt.Errorf("builtin skill %s: %w", path.Dir(p), parseErr)
		}
		parsed.Dir = path.Dir(p)
		parsed.Source = SourceBuiltin
		if nameErr := ValidateSkillName(parsed.Name, path.Base(parsed.Dir)); nameErr != nil {
			return fmt.Errorf("builtin skill %s: %w", parsed.Dir, nameErr)
		}
		warnings, validateErr := validateSkill(s.fsys, parsed.Dir, parsed, s.policy, s.allowlist.contains(parsed.Name))
		if validateErr != nil {
			return fmt.Errorf("builtin skill %s: %w", parsed.Dir, validateErr)
		}
		if len(warnings) > 0 {
			s.loggerOrDefault().Warn("Builtin skill has sensitive-content findings but is listed in validation_allowlist",
				"skill", parsed.Name, "findings", strings.Join(warnings, "; "))
		}
		skills = append(skills, parsed)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan builtin skills: %w", err)
	}
	return skills, nil
}

// DirSource serves the skills found in a directory of the deployment.
type DirSource struct {
	root      string
	source    string
	priority  int
	logger    *slog.Logger
	policy    ContentPolicy
	allowlist validationAllowlist
}

// NewDirSource returns a source that scans root. The source identifier is one
// of SourceEnterprise or SourceCustomer.
func NewDirSource(root, source string, priority int) *DirSource {
	return &DirSource{root: root, source: source, priority: priority}
}

// Name returns the source identifier.
func (s *DirSource) Name() string { return s.source }

// Priority returns the priority of the source.
func (s *DirSource) Priority() int { return s.priority }

// Root returns the directory the source scans.
func (s *DirSource) Root() string { return s.root }

// SetValidationAllowlist marks skill names whose sensitive-content findings are
// logged as warnings instead of failing discovery. Structural errors are never
// tolerated: an allowlisted skill must still parse, match its directory name and
// point only at existing reference files inside the directory.
func (s *DirSource) SetValidationAllowlist(names []string) {
	s.allowlist = newValidationAllowlist(names)
}

// Discover scans the root for skill directories. A directory without a
// SKILL.md is not a skill and is ignored.
//
// The enterprise, customer and built-in assets are curated knowledge shipped
// to every deployment, so a SKILL.md that cannot be read or parsed, or that
// fails the startup validation, fails the scan: a half-loaded catalog is
// harder to diagnose than a failed startup. The user-level directory is
// different: it belongs to whoever runs the process, and a false positive in
// its prose must not keep the whole AI component from starting. A user-level
// skill that fails validation is logged at ERROR and skipped.
//
// Setting validation_allowlist turns a sensitive-content finding into a
// warning for the named skill in every source. The operator is explicitly
// trusting that skill's prose; the structural checks still apply.
func (s *DirSource) Discover() ([]Skill, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read skills directory %s: %w", s.root, err)
	}
	var skills []Skill
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		name := entry.Name()
		if _, statErr := os.Stat(filepath.Join(s.root, name, SkillFileName)); statErr != nil {
			continue
		}
		parsed, warnings, err := s.discoverSkill(name)
		if err != nil {
			if s.source == SourceUser {
				s.loggerOrDefault().Error("Skipping a user-level skill that failed validation",
					"skill", name, "root", s.root, "error", err)
				continue
			}
			return nil, fmt.Errorf("skill %q in %s: %w", name, s.root, err)
		}
		if len(warnings) > 0 {
			s.loggerOrDefault().Warn("Skill has sensitive-content findings but is listed in validation_allowlist",
				"skill", name, "source", s.source, "findings", strings.Join(warnings, "; "))
		}
		skills = append(skills, parsed)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills, nil
}

// loggerOrDefault returns the logger of the source, or the process logger when
// the source was built without one.
func (s *DirSource) loggerOrDefault() *slog.Logger {
	if s.logger != nil {
		return s.logger
	}
	return slog.Default()
}

// discoverSkill reads and validates one skill. The files are read through an
// os.Root confined to the skill directory, so a reference file that is, or
// contains, a symbolic link pointing outside the directory is rejected instead
// of being read.
func (s *DirSource) discoverSkill(name string) (Skill, []string, error) {
	dir := filepath.Join(s.root, name)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Skill{}, nil, fmt.Errorf("open the skill directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	fsys := root.FS()
	data, err := fs.ReadFile(fsys, SkillFileName)
	if err != nil {
		return Skill{}, nil, fmt.Errorf("read %s: %w", SkillFileName, err)
	}
	parsed, err := ParseSkillFile(data)
	if err != nil {
		return Skill{}, nil, err
	}
	parsed.Dir = dir
	if err := ValidateSkillName(parsed.Name, name); err != nil {
		return Skill{}, nil, err
	}
	warnings, err := validateSkill(fsys, ".", parsed, s.policy, s.allowlist.contains(parsed.Name))
	if err != nil {
		return Skill{}, nil, err
	}
	parsed.Source = s.source
	return parsed, warnings, nil
}
