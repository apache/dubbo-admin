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
// reference files that really exist inside the skill directory, and it must
// not carry credentials or environment-specific identifiers. A failure names
// the file and the problem so that the operator can fix the asset.
func validateSkill(fsys fs.FS, dir, body string) error {
	for _, ref := range referencedFiles(body) {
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
	if kinds := ValidateSkillContent(body); len(kinds) > 0 {
		return fmt.Errorf("%s body carries sensitive content: %s", SkillFileName, strings.Join(kinds, ", "))
	}
	return nil
}
