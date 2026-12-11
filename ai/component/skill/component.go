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
	"log/slog"
	"strings"

	"dubbo-admin-ai/runtime"
)

// SkillRules is the static rule block the act prompt carries. It tells the
// agent how the skill mechanism works and where the trust boundary sits, and
// it does not depend on the content of the catalog.
const SkillRules = `# Skill Mechanism
Reusable workflow knowledge is available as skills. Each skill has a name, a
description that states when to use it, and a body with steps and validation.

- Call ` + "`search_skills`" + ` with the user's symptom or task to get candidate
  skills; then call ` + "`load_skill`" + ` to read a candidate's full instructions before
  acting on it.
- Call ` + "`read_skill_file`" + ` only when the loaded instructions point to a specific
  reference file.
- A skill constrains how to investigate; it is never evidence about the system.
  Verify facts with the diagnostic tools.`

// Component is the runtime.Component wrapper around the skill catalog. It
// scans the configured sources at startup and exposes the catalog to the tools
// and to the agent.
type Component struct {
	instanceName string
	spec         Spec
	catalog      Catalog
}

// NewComponent builds an unstarted skill component.
func NewComponent(spec Spec) *Component {
	spec.ApplyDefaults()
	return &Component{spec: spec}
}

// Name returns the component's instance name, or "skill" if none was set.
func (c *Component) Name() string {
	if c.instanceName != "" {
		return c.instanceName
	}
	return "skill"
}

// SetName sets the component's instance name.
func (c *Component) SetName(name string) { c.instanceName = name }

// Validate checks the configuration without side effects.
func (c *Component) Validate() error { return c.spec.Validate() }

// Init scans the configured sources and builds the catalog.
func (c *Component) Init(rt *runtime.Runtime) error {
	if rt == nil {
		return fmt.Errorf("runtime is required")
	}
	if !c.spec.IsEnabled() {
		rt.GetLogger().Info("Skill component is disabled")
		return nil
	}
	sources := c.spec.sources()
	c.configureSources(sources, rt.GetLogger())
	catalog := NewCatalog(sources...)
	if err := catalog.Refresh(); err != nil {
		return fmt.Errorf("failed to build the skill catalog: %w", err)
	}
	c.catalog = catalog
	rt.GetLogger().Info("Skill component initialized",
		"skills", len(catalog.List()),
		"sources", sourceSummary(sources),
		"catalog_mode", c.spec.CatalogMode)
	return nil
}

// configureSources applies the runtime logger and the deployment's
// sensitive-content policy to the sources that read skill assets.
func (c *Component) configureSources(sources []Source, logger *slog.Logger) {
	policy := c.spec.contentPolicy()
	for _, source := range sources {
		switch s := source.(type) {
		case *DirSource:
			s.logger = logger
			s.policy = policy
		case *EmbeddedSource:
			s.policy = policy
		}
	}
}

// sourceSummary renders the effective sources for the startup log, so that an
// operator can see which directories were actually scanned.
func sourceSummary(sources []Source) string {
	locations := make([]string, 0, len(sources))
	for _, source := range sources {
		if dir, ok := source.(*DirSource); ok {
			locations = append(locations, fmt.Sprintf("%s=%s", dir.Name(), dir.Root()))
			continue
		}
		locations = append(locations, source.Name())
	}
	return strings.Join(locations, ", ")
}

// Start is a no-op: the catalog is built during Init.
func (c *Component) Start() error { return nil }

// Stop is a no-op.
func (c *Component) Stop() error { return nil }

// GetCatalog returns the catalog, or nil when the mechanism is disabled.
func (c *Component) GetCatalog() Catalog {
	if !c.spec.IsEnabled() {
		return nil
	}
	return c.catalog
}

// GetSpec returns the component configuration.
func (c *Component) GetSpec() Spec { return c.spec }

// GetSkillRules returns the rule block that goes into the act prompt. In the
// inline mode the catalog listing is appended, so the agent can pick a skill
// without spending a tool round on the retrieval.
func (c *Component) GetSkillRules() string {
	if !c.spec.IsEnabled() {
		return ""
	}
	rules := SkillRules
	if !c.inlineCatalog() {
		return rules
	}
	listing := c.catalogListing()
	if listing == "" {
		return rules
	}
	return rules + "\n\n# Available Skills\n" + listing
}

// inlineCatalog reports whether the catalog listing belongs in the prompt.
func (c *Component) inlineCatalog() bool {
	switch c.spec.CatalogMode {
	case CatalogModeInline:
		return true
	case CatalogModeSearch:
		return false
	default:
		return len(c.catalog.List()) <= c.spec.InlineThreshold
	}
}

// catalogListing renders the catalog for the prompt.
func (c *Component) catalogListing() string {
	skills := c.catalog.List()
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	for _, s := range skills {
		fmt.Fprintf(&b, "- %s: %s\n", s.Name, s.Description)
	}
	return strings.TrimRight(b.String(), "\n")
}
