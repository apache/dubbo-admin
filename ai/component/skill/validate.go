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
// reference files that really exist inside the skill directory. The
// description, the body and every file that read_skill_file can serve must
// not carry credentials, private keys or environment-specific identifiers:
// all of them can enter the model context. A failure names the file and the
// problem so that the operator can fix the asset.
func validateSkill(fsys fs.FS, dir string, skill Skill, policy ContentPolicy) error {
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
	if kinds := ValidateSkillContent(skill.Description, policy); len(kinds) > 0 {
		return fmt.Errorf("%s description carries sensitive content: %s", SkillFileName, strings.Join(kinds, ", "))
	}
	if kinds := ValidateSkillContent(skill.Body, policy); len(kinds) > 0 {
		return fmt.Errorf("%s body carries sensitive content: %s", SkillFileName, strings.Join(kinds, ", "))
	}
	return validateReferenceFiles(fsys, dir, policy)
}

// validateReferenceFiles applies the sensitive-content detector to every file
// that read_skill_file can serve. The tool accepts any .md or .txt file under
// the skill directory, not only the ones the body names, so all of them are
// checked. Files with other extensions are skipped because the tool refuses
// them.
func validateReferenceFiles(fsys fs.FS, dir string, policy ContentPolicy) error {
	return fs.WalkDir(fsys, dir, func(p string, entry fs.DirEntry, err error) error {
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
			return fmt.Errorf("reference file %q carries sensitive content: %s", p, strings.Join(kinds, ", "))
		}
		return nil
	})
}
