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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSkillFile(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		wantName    string
		wantDesc    string
		wantBody    string
		wantApplies string
		errLike     string
	}{
		{
			name: "valid frontmatter",
			content: `---
name: cluster-network-check
description: Use when a pod cannot reach a sibling service.
applies_to: dubbo 3.3
---

# Steps

Check the network policy.`,
			wantName:    "cluster-network-check",
			wantDesc:    "Use when a pod cannot reach a sibling service.",
			wantBody:    "# Steps\n\nCheck the network policy.",
			wantApplies: "dubbo 3.3",
		},
		{
			name:    "missing name",
			content: "---\ndescription: Use when something breaks.\n---\n\nbody",
			errLike: "must declare a name",
		},
		{
			name:    "missing description",
			content: "---\nname: some-skill\n---\n\nbody",
			errLike: "must declare a description",
		},
		{
			name:    "invalid yaml",
			content: "---\nname: [unclosed\n---\n\nbody",
			errLike: "invalid",
		},
		{
			name:    "no frontmatter",
			content: "# Just a markdown file",
			errLike: "must start with",
		},
		{
			name:    "unterminated frontmatter",
			content: "---\nname: some-skill\ndescription: Use when.\n\nbody without end",
			errLike: "must start with",
		},
		{
			name:    "blank name",
			content: "---\nname: \"   \"\ndescription: Use when.\n---\n\nbody",
			errLike: "must declare a name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := ParseSkillFile([]byte(tt.content))
			if tt.errLike != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errLike) {
					t.Fatalf("ParseSkillFile() error = %v, want %q", err, tt.errLike)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSkillFile() error: %v", err)
			}
			if parsed.Name != tt.wantName {
				t.Errorf("Name = %q, want %q", parsed.Name, tt.wantName)
			}
			if parsed.Description != tt.wantDesc {
				t.Errorf("Description = %q, want %q", parsed.Description, tt.wantDesc)
			}
			if parsed.Body != tt.wantBody {
				t.Errorf("Body = %q, want %q", parsed.Body, tt.wantBody)
			}
			if parsed.Meta.AppliesTo != tt.wantApplies {
				t.Errorf("AppliesTo = %q, want %q", parsed.Meta.AppliesTo, tt.wantApplies)
			}
		})
	}
}

func TestParseSkillFileKeepsBodyVerbatim(t *testing.T) {
	content := "---\nname: body-test\ndescription: Use when the body matters.\n---\n\nLine one.\n\nLine two with `code`.\n"
	parsed, err := ParseSkillFile([]byte(content))
	if err != nil {
		t.Fatalf("ParseSkillFile() error: %v", err)
	}
	if !strings.Contains(parsed.Body, "Line one.") || !strings.Contains(parsed.Body, "Line two with `code`.") {
		t.Fatalf("body was not preserved: %q", parsed.Body)
	}
	if strings.Contains(parsed.Body, "name: body-test") {
		t.Fatalf("the frontmatter leaked into the body: %q", parsed.Body)
	}
}

func TestParseSkillFileAcceptsCarriageReturns(t *testing.T) {
	content := "---\r\nname: crlf-skill\r\ndescription: Use when the file has CRLF line endings.\r\n---\r\n\r\nbody\r\n"
	parsed, err := ParseSkillFile([]byte(content))
	if err != nil {
		t.Fatalf("ParseSkillFile() error: %v", err)
	}
	if parsed.Name != "crlf-skill" {
		t.Fatalf("Name = %q, want %q", parsed.Name, "crlf-skill")
	}
	if parsed.Body != "body" {
		t.Fatalf("Body = %q, want %q", parsed.Body, "body")
	}
}

func TestReadSkillFile(t *testing.T) {
	dir := t.TempDir()
	content := "---\nname: read-test\ndescription: Use when reading from disk.\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
	parsed, err := ReadSkillFile(dir)
	if err != nil {
		t.Fatalf("ReadSkillFile() error: %v", err)
	}
	if parsed.Name != "read-test" {
		t.Errorf("Name = %q, want %q", parsed.Name, "read-test")
	}
	if parsed.Dir != dir {
		t.Errorf("Dir = %q, want %q", parsed.Dir, dir)
	}
}

func TestValidateSkillName(t *testing.T) {
	if err := ValidateSkillName("matching", "matching"); err != nil {
		t.Fatalf("ValidateSkillName() error: %v", err)
	}
	err := ValidateSkillName("declared", "directory")
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("ValidateSkillName() error = %v, want a mismatch error", err)
	}
}
