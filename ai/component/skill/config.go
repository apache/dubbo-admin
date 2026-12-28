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
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Catalog modes decide how much of the catalog the agent sees.
const (
	// CatalogModeAuto switches between inline and search by catalog size.
	CatalogModeAuto = "auto"
	// CatalogModeInline keeps the whole catalog in the act prompt.
	CatalogModeInline = "inline"
	// CatalogModeSearch only exposes the retrieval tool.
	CatalogModeSearch = "search"
)

// Defaults for the component configuration.
const (
	// DefaultInlineThreshold is the catalog size at which the automatic mode
	// stops inlining the catalog.
	DefaultInlineThreshold = 20
	// DefaultSearchTopK is the number of candidates the retrieval returns.
	DefaultSearchTopK = 5
	// SkillsDirsEnv names the environment variable that overrides the
	// user-level skill directories. It holds a list of paths separated by
	// os.PathListSeparator, the same convention as PATH.
	SkillsDirsEnv = "DUBBO_ADMIN_SKILLS_DIRS"
	// DefaultUserSkillsDir is the user-level skill directory, relative to the
	// home directory, used when neither the environment variable nor
	// user_paths is set.
	DefaultUserSkillsDir = ".dubbo-admin/skills"
)

// Spec is the configuration of the skill component.
type Spec struct {
	// Enabled turns the whole mechanism on or off.
	Enabled *bool `yaml:"enabled,omitempty"`
	// Builtin serves the skills carried by the binary.
	Builtin *bool `yaml:"builtin,omitempty"`
	// EnterprisePaths are the directories holding the customer's architecture
	// manual, in decreasing priority.
	EnterprisePaths []string `yaml:"enterprise_paths,omitempty"`
	// CustomerPaths are the directories the deployment accumulates its own
	// skills in, in decreasing priority.
	CustomerPaths []string `yaml:"customer_paths,omitempty"`
	// UserPaths are the user-level skill directories, in decreasing priority.
	// The environment variable named by SkillsDirsEnv overrides them; when
	// neither is set, DefaultUserSkillsDir under the home directory is used.
	UserPaths []string `yaml:"user_paths,omitempty"`
	// AllowedPrivateCIDRs lists private IPv4 ranges the skills may mention,
	// for example the service CIDR of a Kubernetes cluster (10.96.0.0/12).
	// An address inside one of these ranges is not a sensitive-content
	// finding. The allowlist applies to every source.
	AllowedPrivateCIDRs []string `yaml:"allowed_private_cidrs,omitempty"`
	// ValidationAllowlist names skills whose sensitive-content findings are
	// logged as warnings instead of failing discovery. It is an explicit
	// operator decision for curated prose that trips the heuristic detector
	// (for example a skill that explains how a "token: value" line is
	// structured). Structural checks (parsing, name/directory agreement and
	// reference paths) still apply to an allowlisted skill, and the findings
	// are still re-checked when a reference file is read at runtime.
	ValidationAllowlist []string `yaml:"validation_allowlist,omitempty"`
	// CatalogMode selects how the catalog reaches the agent.
	CatalogMode string `yaml:"catalog_mode,omitempty"`
	// InlineThreshold is the catalog size at which the automatic mode stops
	// inlining.
	InlineThreshold int `yaml:"inline_threshold,omitempty"`
	// SearchTopK is the number of candidates the retrieval returns.
	SearchTopK int `yaml:"search_top_k,omitempty"`
}

// ApplyDefaults fills in the values the configuration left out.
func (s *Spec) ApplyDefaults() {
	if s.Enabled == nil {
		enabled := true
		s.Enabled = &enabled
	}
	if s.Builtin == nil {
		builtin := true
		s.Builtin = &builtin
	}
	if s.CatalogMode == "" {
		s.CatalogMode = CatalogModeAuto
	}
	if s.InlineThreshold <= 0 {
		s.InlineThreshold = DefaultInlineThreshold
	}
	if s.SearchTopK <= 0 {
		s.SearchTopK = DefaultSearchTopK
	}
}

// Validate checks the configuration.
func (s *Spec) Validate() error {
	if s == nil {
		return fmt.Errorf("skill spec is required")
	}
	switch s.CatalogMode {
	case "", CatalogModeAuto, CatalogModeInline, CatalogModeSearch:
	default:
		return fmt.Errorf("catalog_mode must be one of %q, %q or %q", CatalogModeAuto, CatalogModeInline, CatalogModeSearch)
	}
	if s.InlineThreshold < 0 {
		return fmt.Errorf("inline_threshold must not be negative")
	}
	if s.SearchTopK < 0 {
		return fmt.Errorf("search_top_k must not be negative")
	}
	paths := append(append([]string{}, s.EnterprisePaths...), s.CustomerPaths...)
	paths = append(paths, s.UserPaths...)
	for _, path := range paths {
		if err := validateSkillPath(path); err != nil {
			return err
		}
	}
	// DUBBO_ADMIN_SKILLS_DIRS replaces user_paths, so it obeys the same rules:
	// every non-blank entry must be an absolute path.
	for _, path := range envUserPaths() {
		if err := validateSkillPath(path); err != nil {
			return fmt.Errorf("%s: %w", SkillsDirsEnv, err)
		}
	}
	for _, raw := range s.AllowedPrivateCIDRs {
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("allowed_private_cidrs must not contain blank entries")
		}
		if _, _, err := net.ParseCIDR(strings.TrimSpace(raw)); err != nil {
			return fmt.Errorf("allowed_private_cidrs entry %q is not a CIDR: %w", raw, err)
		}
	}
	for _, raw := range s.ValidationAllowlist {
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("validation_allowlist must not contain blank entries")
		}
	}
	return nil
}

// validateSkillPath applies the shared rules for configured and environment
// skill directories: a path must not be blank and must be absolute, so a
// relative path is never resolved against the process working directory.
func validateSkillPath(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("skill paths must not be blank")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("skill path %q must be absolute", path)
	}
	return nil
}

// envUserPaths returns the non-blank paths from DUBBO_ADMIN_SKILLS_DIRS, or nil
// when the variable is unset or contains no paths.
func envUserPaths() []string {
	raw, ok := os.LookupEnv(SkillsDirsEnv)
	if !ok {
		return nil
	}
	return splitPathList(raw)
}

// contentPolicy builds the sensitive-content policy from the configuration.
// Spec.Validate rejects malformed CIDRs; this method stays quiet about them so
// that a component initialized without validation does not fail on config
// parsing.
func (s *Spec) contentPolicy() ContentPolicy {
	networks := make([]*net.IPNet, 0, len(s.AllowedPrivateCIDRs))
	for _, raw := range s.AllowedPrivateCIDRs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		networks = append(networks, network)
	}
	return ContentPolicy{AllowedPrivateCIDRs: networks}
}

// userPaths resolves the user-level skill directories. An explicit environment
// variable wins over the configuration, which wins over the home-directory
// default. Entries from the environment follow the same validation as
// user_paths, so a relative path is rejected by Validate. A home directory that
// cannot be determined yields no source.
func (s *Spec) userPaths() []string {
	if paths := envUserPaths(); len(paths) > 0 {
		return paths
	}
	if len(s.UserPaths) > 0 {
		return s.UserPaths
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{filepath.Join(home, DefaultUserSkillsDir)}
}

// splitPathList splits an os.PathListSeparator separated list and drops blank
// entries, so that an empty or malformed variable does not add empty sources.
func splitPathList(raw string) []string {
	parts := strings.Split(raw, string(os.PathListSeparator))
	paths := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			paths = append(paths, trimmed)
		}
	}
	return paths
}

// IsEnabled reports whether the mechanism is on.
func (s *Spec) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// UsesBuiltin reports whether the built-in skills are served.
func (s *Spec) UsesBuiltin() bool { return s.Builtin == nil || *s.Builtin }

// sources builds the source list in priority order: the enterprise paths
// first, then the customer paths, then the user-level paths, then the built-in
// skills.
func (s *Spec) sources() []Source {
	var sources []Source
	priority := 0
	for _, path := range s.EnterprisePaths {
		sources = append(sources, NewDirSource(path, SourceEnterprise, priority))
		priority++
	}
	for _, path := range s.CustomerPaths {
		sources = append(sources, NewDirSource(path, SourceCustomer, priority))
		priority++
	}
	for _, path := range s.userPaths() {
		sources = append(sources, NewDirSource(path, SourceUser, priority))
		priority++
	}
	if s.UsesBuiltin() {
		sources = append(sources, NewEmbeddedSource())
	}
	return sources
}
