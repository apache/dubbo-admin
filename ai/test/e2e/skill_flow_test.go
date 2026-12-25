//go:build integration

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

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	compSkill "dubbo-admin-ai/component/skill"
	appruntime "dubbo-admin-ai/runtime"

	"github.com/firebase/genkit/go/genkit"
)

// createSkillConfig builds a configuration whose skill component serves the
// given skills directory.
func createSkillConfig(t *testing.T, skillsRoot string) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	aiDir := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	tmpDir := t.TempDir()
	toSlash := func(p string) string { return strings.ReplaceAll(p, "\\", "/") }

	agentConfigPath := filepath.Join(tmpDir, "agent.yaml")
	agentContent, _ := os.ReadFile(filepath.Join(aiDir, "component", "agent", "agent.yaml"))
	modified := strings.Replace(string(agentContent), `prompt_base_path: "./prompts"`,
		fmt.Sprintf(`prompt_base_path: "%s"`, toSlash(filepath.Join(aiDir, "prompts"))), 1)
	if err := os.WriteFile(agentConfigPath, []byte(modified), 0o644); err != nil {
		t.Fatalf("write the agent config: %v", err)
	}

	skillConfigPath := filepath.Join(tmpDir, "skill.yaml")
	skillConfig := fmt.Sprintf(`type: skill
spec:
  enabled: true
  builtin: true
  customer_paths:
    - "%s"
  catalog_mode: search
  search_top_k: 5
`, toSlash(skillsRoot))
	if err := os.WriteFile(skillConfigPath, []byte(skillConfig), 0o644); err != nil {
		t.Fatalf("write the skill config: %v", err)
	}

	content := fmt.Sprintf(`project: dubbo-admin-ai
version: 1.0.0
components:
  logger: %s
  memory: %s
  models: %s
  server: %s
  tools: %s
  hooks: %s
  rag: %s
  skill: %s
  agent: %s
`,
		toSlash(filepath.Join(aiDir, "component", "logger", "logger.yaml")),
		toSlash(filepath.Join(aiDir, "component", "memory", "memory.yaml")),
		toSlash(filepath.Join(aiDir, "component", "models", "models.yaml")),
		toSlash(filepath.Join(aiDir, "component", "server", "server.yaml")),
		toSlash(filepath.Join(aiDir, "component", "tools", "tools.yaml")),
		toSlash(filepath.Join(aiDir, "component", "hooks", "hooks.yaml")),
		toSlash(filepath.Join(aiDir, "component", "rag", "rag.yaml")),
		toSlash(skillConfigPath),
		toSlash(agentConfigPath),
	)
	configPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write the config: %v", err)
	}
	return configPath
}

// writeE2ESkill creates a skill with a reference file.
func writeE2ESkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o750); err != nil {
		t.Fatalf("create the skill directory: %v", err)
	}
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n# Steps\n\nCheck the network policy.\n", name, description)
	if err := os.WriteFile(filepath.Join(dir, compSkill.SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write the skill file: %v", err)
	}
	reference := "# Network\n\nThe policy drops the port.\n"
	if err := os.WriteFile(filepath.Join(dir, "references", "network.md"), []byte(reference), 0o600); err != nil {
		t.Fatalf("write the reference file: %v", err)
	}
}

// TestSkillFlow walks the mechanism the way the agent does: find a candidate,
// load it, and read the reference file it points at.
func TestSkillFlow(t *testing.T) {
	skillsRoot := t.TempDir()
	writeE2ESkill(t, skillsRoot, "dns-failure", "Use when CoreDNS resolution fails and the pod cannot reach a sibling service.")

	configPath := createSkillConfig(t, skillsRoot)
	rt, err := appruntime.Bootstrap(configPath, registerFactories)
	if err != nil {
		t.Fatalf("Bootstrap() error: %v", err)
	}
	defer rt.StopAll()

	component, err := rt.GetComponent("skill")
	if err != nil {
		t.Fatalf("GetComponent(skill) error: %v", err)
	}
	skillComponent, ok := component.(*compSkill.Component)
	if !ok {
		t.Fatalf("the skill component has the wrong type %T", component)
	}
	catalog := skillComponent.GetCatalog()
	if catalog == nil {
		t.Fatal("the skill component serves no catalog")
	}

	g := rt.GetGenkitRegistry()
	if g == nil {
		t.Fatal("the genkit registry is missing")
	}
	tool := genkit.LookupTool(g, "search_skills")
	if tool == nil {
		t.Fatal("the search_skills tool is not registered")
	}

	raw, err := tool.RunRaw(context.Background(), map[string]any{"query": "CoreDNS resolution fails"})
	if err != nil {
		t.Fatalf("search_skills() error: %v", err)
	}
	output, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal the output: %v", err)
	}
	if !strings.Contains(string(output), "dns-failure") {
		t.Fatalf("the retrieval did not find the skill: %s", output)
	}

	load := genkit.LookupTool(g, "load_skill")
	if load == nil {
		t.Fatal("the load_skill tool is not registered")
	}
	raw, err = load.RunRaw(context.Background(), map[string]any{"name": "dns-failure"})
	if err != nil {
		t.Fatalf("load_skill() error: %v", err)
	}
	output, err = json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal the output: %v", err)
	}
	if !strings.Contains(string(output), "Check the network policy") {
		t.Fatalf("the skill body is missing from the output: %s", output)
	}

	read := genkit.LookupTool(g, "read_skill_file")
	if read == nil {
		t.Fatal("the read_skill_file tool is not registered")
	}
	raw, err = read.RunRaw(context.Background(), map[string]any{"name": "dns-failure", "path": "references/network.md"})
	if err != nil {
		t.Fatalf("read_skill_file() error: %v", err)
	}
	output, err = json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal the output: %v", err)
	}
	if !strings.Contains(string(output), "The policy drops the port") {
		t.Fatalf("the reference file is missing from the output: %s", output)
	}

	// Skill drafting and self-evolution are out of scope for the first phase,
	// so no tool may write a skill back into the deployment.
	if genkit.LookupTool(g, "propose_skill") != nil {
		t.Fatal("the propose_skill tool is registered although skill drafting is out of scope")
	}
}
