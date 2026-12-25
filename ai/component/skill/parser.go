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
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// SkillFileName is the file that holds a skill's frontmatter and body.
const SkillFileName = "SKILL.md"

// frontmatterDelim opens and closes the YAML frontmatter block.
const frontmatterDelim = "---"

// frontmatter holds the fields of a SKILL.md header that the runtime reads.
// Unknown fields are accepted so that a skill can carry its own metadata.
type frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	AppliesTo   string `yaml:"applies_to,omitempty"`
	Origin      string `yaml:"origin,omitempty"`
}

// ParseSkillFile splits a SKILL.md file into its frontmatter and its body.
// The frontmatter must be the first thing in the file, delimited by two
// "---" lines. Both the name and the description are required: without a
// description the retrieval stage cannot tell when the skill applies.
func ParseSkillFile(data []byte) (Skill, error) {
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")

	rest, ok := stripFrontmatter(text)
	if !ok {
		return Skill{}, fmt.Errorf("%s must start with a %q frontmatter block", SkillFileName, frontmatterDelim)
	}
	var meta frontmatter
	if err := yaml.Unmarshal([]byte(rest.frontmatter), &meta); err != nil {
		return Skill{}, fmt.Errorf("invalid %s frontmatter: %w", SkillFileName, err)
	}
	meta.Name = strings.TrimSpace(meta.Name)
	meta.Description = strings.TrimSpace(meta.Description)
	if meta.Name == "" {
		return Skill{}, fmt.Errorf("%s frontmatter must declare a name", SkillFileName)
	}
	if meta.Description == "" {
		return Skill{}, fmt.Errorf("%s frontmatter must declare a description", SkillFileName)
	}
	return Skill{
		Name:        meta.Name,
		Description: meta.Description,
		Body:        strings.TrimSpace(rest.body),
		Meta: SkillMeta{
			AppliesTo: strings.TrimSpace(meta.AppliesTo),
			Origin:    strings.TrimSpace(meta.Origin),
		},
	}, nil
}

// ReadSkillFile parses the SKILL.md file of the given directory.
func ReadSkillFile(dir string) (Skill, error) {
	data, err := os.ReadFile(filepath.Join(dir, SkillFileName))
	if err != nil {
		return Skill{}, fmt.Errorf("read %s: %w", SkillFileName, err)
	}
	parsed, err := ParseSkillFile(data)
	if err != nil {
		return Skill{}, err
	}
	parsed.Dir = dir
	return parsed, nil
}

// ValidateSkillName checks that the frontmatter name matches the directory
// that holds the skill. A mismatch makes the skill ambiguous: two directories
// could claim the same name while the catalog keys it by name only.
func ValidateSkillName(name, dirName string) error {
	if name != dirName {
		return fmt.Errorf("skill name %q does not match its directory %q", name, dirName)
	}
	return nil
}

// frontmatterBlock is the raw text between the two delimiter lines.
type frontmatterBlock struct {
	frontmatter string
	body        string
}

// stripFrontmatter removes the leading frontmatter block from the text.
func stripFrontmatter(text string) (frontmatterBlock, bool) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != frontmatterDelim {
		return frontmatterBlock{}, false
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == frontmatterDelim {
			return frontmatterBlock{
				frontmatter: strings.Join(lines[1:i], "\n"),
				body:        strings.Join(lines[i+1:], "\n"),
			}, true
		}
	}
	return frontmatterBlock{}, false
}
