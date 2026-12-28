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
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestCatalogAllowlistLoadsCuratedSensitiveContentWithAWarning(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "leaky", "Use when the curated skill leaks.", "Set password: hunter2 before retrying.")

	var logs bytes.Buffer
	source := NewDirSource(root, SourceCustomer, 0)
	source.logger = slog.New(slog.NewTextHandler(&logs, nil))
	source.SetValidationAllowlist([]string{"leaky"})

	catalog := NewCatalog(source)
	if err := catalog.Refresh(); err != nil {
		t.Fatalf("Refresh() error = %v, want the allowlisted skill tolerated", err)
	}
	if _, ok := catalog.Get("leaky"); !ok {
		t.Fatalf("the allowlisted skill is missing: %+v", catalog.List())
	}
	got := logs.String()
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, "leaky") ||
		!strings.Contains(got, "credential assignment") {
		t.Fatalf("the tolerated finding was not logged as a warning: %q", got)
	}
}

func TestCatalogAllowlistStillRejectsABrokenReference(t *testing.T) {
	root := t.TempDir()
	writeSkillDir(t, root, "missing-ref", "Use when the reference is missing.", "Read `references/absent.md` before acting.")

	source := NewDirSource(root, SourceCustomer, 0)
	source.SetValidationAllowlist([]string{"missing-ref"})

	catalog := NewCatalog(source)
	err := catalog.Refresh()
	if err == nil || !strings.Contains(err.Error(), "absent.md") {
		t.Fatalf("Refresh() error = %v, want the missing reference to remain fatal", err)
	}
}
