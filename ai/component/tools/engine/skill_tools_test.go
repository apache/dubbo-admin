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

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/runtime"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

// skillRuntime builds a runtime that serves the skills of one directory.
func skillRuntime(t *testing.T, root string) *runtime.Runtime {
	t.Helper()
	return skillRuntimeWithSpec(t, root, nil)
}

// skillRuntimeWithSpec builds a runtime with a customized skill spec.
func skillRuntimeWithSpec(t *testing.T, root string, configure func(*compSkill.Spec)) *runtime.Runtime {
	t.Helper()
	rt := runtime.NewRuntime()
	rt.SetGenkitRegistry(genkit.Init(context.Background()))
	spec := compSkill.Spec{CustomerPaths: []string{root}}
	if configure != nil {
		configure(&spec)
	}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	if err := component.Init(rt); err != nil {
		t.Fatalf("skill component Init() error: %v", err)
	}
	rt.RegisterComponent(component)
	return rt
}

// writeSkill creates a skill directory with a reference file.
func writeSkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\n# Steps\n\nCheck the network policy.\n"
	if err := os.WriteFile(filepath.Join(dir, compSkill.SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
	reference := "# Network\n\nThe policy drops the port.\n"
	if err := os.WriteFile(filepath.Join(dir, "references", "network.md"), []byte(reference), 0o600); err != nil {
		t.Fatalf("write reference file: %v", err)
	}
}

// toolByName returns one of the skill tools.
func toolByName(t *testing.T, tools []ai.Tool, name string) ai.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("the tool %q is missing", name)
	return nil
}

// runTool runs a tool and returns its output as JSON.
func runTool(t *testing.T, tool ai.Tool, input map[string]any) string {
	t.Helper()
	raw, err := tool.RunRaw(context.Background(), input)
	if err != nil {
		t.Fatalf("RunRaw() error: %v", err)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal the tool output: %v", err)
	}
	return string(data)
}

func TestSearchSkillsTool(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails and the pod cannot reach a sibling service.")

	rt := skillRuntime(t, root)
	component, err := rt.GetComponent("skill")
	if err != nil {
		t.Fatalf("GetComponent(skill) error: %v", err)
	}
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	search := toolByName(t, tools, SearchSkillsTool)

	output := runTool(t, search, map[string]any{"query": "CoreDNS resolution fails"})
	if !strings.Contains(output, "dns-failure") {
		t.Fatalf("the retrieval did not find the skill: %s", output)
	}
}

func TestSearchSkillsToolRequiresAQuery(t *testing.T) {
	rt := skillRuntime(t, t.TempDir())
	component, _ := rt.GetComponent("skill")
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	search := toolByName(t, tools, SearchSkillsTool)
	if _, err := search.RunRaw(context.Background(), map[string]any{}); err == nil {
		t.Fatal("the retrieval accepted an empty query")
	}
}

func TestLoadSkillTool(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")

	rt := skillRuntime(t, root)
	component, _ := rt.GetComponent("skill")
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	load := toolByName(t, tools, LoadSkillTool)

	output := runTool(t, load, map[string]any{"name": "dns-failure"})
	if !strings.Contains(output, "Check the network policy") {
		t.Fatalf("the skill body is missing from the output: %s", output)
	}
}

func TestLoadSkillToolRejectsAnUnknownSkill(t *testing.T) {
	rt := skillRuntime(t, t.TempDir())
	component, _ := rt.GetComponent("skill")
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	load := toolByName(t, tools, LoadSkillTool)
	if _, err := load.RunRaw(context.Background(), map[string]any{"name": "absent"}); err == nil {
		t.Fatal("the loader accepted an unknown skill")
	}
}

func TestReadSkillFileTool(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")

	rt := skillRuntime(t, root)
	component, _ := rt.GetComponent("skill")
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	read := toolByName(t, tools, ReadSkillFileTool)

	output := runTool(t, read, map[string]any{"name": "dns-failure", "path": "references/network.md"})
	if !strings.Contains(output, "The policy drops the port") {
		t.Fatalf("the reference file is missing from the output: %s", output)
	}
}

func TestReadSkillFileToolRejectsUnsafePaths(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")

	rt := skillRuntime(t, root)
	component, _ := rt.GetComponent("skill")
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	read := toolByName(t, tools, ReadSkillFileTool)

	for _, path := range []string{"../../etc/passwd", "/etc/passwd", "references/../../../etc/passwd"} {
		if _, err := read.RunRaw(context.Background(), map[string]any{"name": "dns-failure", "path": path}); err == nil {
			t.Fatalf("the reader accepted the unsafe path %q", path)
		}
	}
}

func TestDefineSkillToolsWithoutAComponent(t *testing.T) {
	rt := runtime.NewRuntime()
	rt.SetGenkitRegistry(genkit.Init(context.Background()))
	if tools := defineSkillTools(rt, nil); tools != nil {
		t.Fatalf("defineSkillTools() = %v, want no tools", tools)
	}
}

func TestSearchSkillsToolUsesConfiguredDefaultTopK(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 6; i++ {
		writeSkill(t, root, fmt.Sprintf("dns-failure-%d", i), "Use when CoreDNS resolution fails and the pod cannot reach a sibling service.")
	}
	rt := skillRuntimeWithSpec(t, root, func(spec *compSkill.Spec) {
		spec.SearchTopK = 1
		builtin := false
		spec.Builtin = &builtin
	})
	component, err := rt.GetComponent("skill")
	if err != nil {
		t.Fatalf("GetComponent(skill) error: %v", err)
	}
	tools := defineSkillTools(rt, component.(*compSkill.Component))
	search := toolByName(t, tools, SearchSkillsTool)

	resultCount := func(output string) int {
		t.Helper()
		var envelope struct {
			Result []map[string]any `json:"result"`
		}
		if err := json.Unmarshal([]byte(output), &envelope); err != nil {
			t.Fatalf("decode tool output %s: %v", output, err)
		}
		return len(envelope.Result)
	}
	if n := resultCount(runTool(t, search, map[string]any{"query": "CoreDNS resolution fails"})); n != 1 {
		t.Fatalf("search_skills default result count = %d, want configured search_top_k=1", n)
	}
	if n := resultCount(runTool(t, search, map[string]any{"query": "CoreDNS resolution fails", "top_k": 3})); n != 3 {
		t.Fatalf("search_skills explicit top_k=3 result count = %d, want 3", n)
	}
}
