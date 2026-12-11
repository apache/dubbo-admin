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

// Package skill implements the reusable-knowledge mechanism of the operations
// agent. A skill is a directory holding a SKILL.md file with YAML frontmatter
// (name, description) and a markdown body, plus optional reference files.
//
// The package keeps three concerns apart:
//
//   - parsing: turning a SKILL.md file into a Skill (parser.go)
//   - discovery: finding skills in the enterprise, customer, user-level and
//     built-in directories (source.go), validating them at startup
//     (validate.go), and merging those sources into one catalog with a defined
//     override order (catalog.go)
//   - retrieval: finding the skills that match a symptom (search.go)
//
// Skills are never evidence about a system. They only describe how to
// investigate; the diagnostic tools remain the source of truth.
package skill

import "fmt"

// Source identifiers. They double as the priority order of the sources: a
// source declared earlier in the configuration wins over a later one with the
// same skill name.
const (
	// SourceBuiltin is the set of skills carried by the binary itself.
	SourceBuiltin = "builtin"
	// SourceEnterprise is the customer's architecture manual, produced offline
	// by tools such as Claude Code and mounted into the deployment.
	SourceEnterprise = "enterprise"
	// SourceCustomer is what the deployment itself accumulated.
	SourceCustomer = "customer"
	// SourceUser is the directory of the user running the deployment, by
	// default ~/.dubbo-admin/skills.
	SourceUser = "user"
)

// Skill is one reusable workflow.
type Skill struct {
	// Name is the frontmatter name. It is the unique key of the catalog.
	Name string
	// Description states when the skill applies. It is the only part of a
	// skill that the retrieval stage sees.
	Description string
	// Body is the markdown body of SKILL.md, with the frontmatter removed.
	Body string
	// Dir is the absolute directory holding the skill.
	Dir string
	// Source is one of SourceBuiltin, SourceEnterprise, SourceCustomer or
	// SourceUser.
	Source string
	// Meta carries the applicability and origin information.
	Meta SkillMeta
}

// SkillMeta records where a skill came from and where it applies.
type SkillMeta struct {
	// Origin is where the content came from: a session id, a trace id, or
	// "manual".
	Origin string
	// AppliesTo scopes the skill to a version or a component range.
	AppliesTo string
}

// SkillDesc is the retrieval-facing view of a skill: just enough to decide
// whether the skill is worth loading.
type SkillDesc struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

// Catalog is the read side of the skill store.
type Catalog interface {
	// List returns every active skill.
	List() []SkillDesc
	// Get returns the full skill with the given name.
	Get(name string) (Skill, bool)
	// Search returns the skills whose name or description match the query.
	Search(query string, topK int) []SkillDesc
	// ReadFile returns the content of a file attached to a skill. The path is
	// relative to the skill directory and may not escape it.
	ReadFile(name, relPath string) ([]byte, error)
	// Refresh rescans the sources and rebuilds the index.
	Refresh() error
}

// errNoSuchSkill reports a name that the catalog does not know.
func errNoSuchSkill(name string) error {
	return fmt.Errorf("skill %q not found", name)
}
