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
	"path"
	"regexp"
	"strings"
)

// referencePattern finds the reference files a skill body points at. A
// reference is a path under references/ written inside backticks, for example
// `references/network.md`.
var referencePattern = regexp.MustCompile("`(references/[^`]+)`")

// referencedFiles returns the distinct reference paths mentioned in a body.
func referencedFiles(body string) []string {
	matches := referencePattern.FindAllStringSubmatch(body, -1)
	seen := make(map[string]bool, len(matches))
	refs := make([]string, 0, len(matches))
	for _, match := range matches {
		ref := strings.TrimSpace(match[1])
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs
}

// validateSkill checks a skill at startup. The body must only point at
// reference files that really exist inside the skill directory. Every field
// that can enter the model context -- the name, description, applies_to/origin
// metadata, body and every file that read_skill_file can serve -- must not
// carry credentials, private keys or environment-specific identifiers. A
// failure names the file and the problem so that the operator can fix the
// asset.
//
// tolerateContentFindings turns a sensitive-content finding into a warning for
// a skill named in validation_allowlist. Structural problems (a bad reference
// path, a missing reference file or an unreadable file) are always errors.
func validateSkill(fsys fs.FS, dir string, skill Skill, policy ContentPolicy, tolerateContentFindings bool) ([]string, error) {
	if err := validateSkillReferences(fsys, dir, skill); err != nil {
		return nil, err
	}
	findings, err := sensitiveContentFindings(fsys, dir, skill, policy)
	if err != nil {
		return nil, err
	}
	if len(findings) == 0 {
		return nil, nil
	}
	if tolerateContentFindings {
		return findings, nil
	}
	return nil, fmt.Errorf("%s", strings.Join(findings, "; "))
}

// validateSkillReferences checks that the body points only at reference files
// that exist inside the skill directory and that read_skill_file may serve.
func validateSkillReferences(fsys fs.FS, dir string, skill Skill) error {
	for _, ref := range referencedFiles(skill.Body) {
		clean, err := safeReferencePath(ref)
		if err != nil {
			return fmt.Errorf("%s references %q: %w", SkillFileName, ref, err)
		}
		info, err := fs.Stat(fsys, path.Join(dir, clean))
		if err != nil {
			return fmt.Errorf("%s references %q, which does not exist: %w", SkillFileName, ref, err)
		}
		if info.IsDir() {
			return fmt.Errorf("%s references %q, which is a directory, not a file", SkillFileName, ref)
		}
	}
	return nil
}

// sensitiveContentFindings applies the sensitive-content detector to
// everything that can enter the model context: the name, description,
// applies_to and origin metadata, the body and every file that read_skill_file
// can serve. The tool accepts any .md or .txt file under the skill directory,
// not only the ones the body names, so all of them are checked. Files with
// other extensions are skipped because the tool refuses them.
func sensitiveContentFindings(fsys fs.FS, dir string, skill Skill, policy ContentPolicy) ([]string, error) {
	var findings []string
	fields := []struct {
		label string
		text  string
	}{
		{"name", skill.Name},
		{"description", skill.Description},
		{"applies_to", skill.Meta.AppliesTo},
		{"origin", skill.Meta.Origin},
		{"body", skill.Body},
	}
	for _, field := range fields {
		if field.text == "" {
			continue
		}
		if kinds := ValidateSkillContent(field.text, policy); len(kinds) > 0 {
			findings = append(findings, fmt.Sprintf("%s %s carries sensitive content: %s", SkillFileName, field.label, strings.Join(kinds, ", ")))
		}
	}
	referenceFindings, err := referenceContentFindings(fsys, dir, policy)
	if err != nil {
		return nil, err
	}
	return append(findings, referenceFindings...), nil
}

// referenceContentFindings checks every .md / .txt file under dir. A file that
// cannot be read is a structural error, not a tolerated finding.
func referenceContentFindings(fsys fs.FS, dir string, policy ContentPolicy) ([]string, error) {
	var findings []string
	err := fs.WalkDir(fsys, dir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !allowedReferenceExtensions[strings.ToLower(path.Ext(p))] {
			return nil
		}
		if path.Clean(p) == path.Join(dir, SkillFileName) {
			return nil
		}
		data, err := readLimitedFile(fsys, p, maxReferenceFileSize)
		if err != nil {
			return fmt.Errorf("reference file %q: %w", p, err)
		}
		if kinds := ValidateSkillContent(string(data), policy); len(kinds) > 0 {
			findings = append(findings, fmt.Sprintf("reference file %q carries sensitive content: %s", p, strings.Join(kinds, ", ")))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return findings, nil
}
