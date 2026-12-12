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

package react

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dubbo-admin-ai/component/memory"
	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/runtime"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

func TestMissingSkillTools(t *testing.T) {
	all := []ai.ToolRef{
		ai.ToolName(compSkill.SearchSkillsToolName),
		ai.ToolName(compSkill.LoadSkillToolName),
		ai.ToolName(compSkill.ReadSkillFileToolName),
	}
	if missing := missingSkillTools(all); len(missing) != 0 {
		t.Fatalf("missingSkillTools() = %v, want none", missing)
	}

	partial := []ai.ToolRef{
		ai.ToolName(compSkill.SearchSkillsToolName),
		ai.ToolName(compSkill.LoadSkillToolName),
		ai.ToolName("some_other_tool"),
	}
	missing := missingSkillTools(partial)
	if len(missing) != 1 || missing[0] != compSkill.ReadSkillFileToolName {
		t.Fatalf("missingSkillTools() = %v, want [%s]", missing, compSkill.ReadSkillFileToolName)
	}
}

// TestAgentComponentOmitsSkillRulesWhenInternalToolsAreDisabled covers the
// deployment that enables the skill component while the tools component runs
// with internal tools off (mock- or MCP-only). The act prompt must not tell the
// model to call skill tools that were never registered.
func TestAgentComponentOmitsSkillRulesWhenInternalToolsAreDisabled(t *testing.T) {
	rt := runtime.NewRuntime()
	rt.SetGenkitRegistry(genkit.Init(context.Background()))

	memoryComponent, err := memory.NewMemoryComponentFromSpec(*memory.DefaultMemorySpec())
	if err != nil {
		t.Fatal(err)
	}
	if err := memoryComponent.Init(rt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memoryComponent.Stop() })
	rt.RegisterComponent(memoryComponent)

	root := t.TempDir()
	writeAgentTestSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")
	skillSpec := compSkill.Spec{CustomerPaths: []string{root}}
	skillSpec.ApplyDefaults()
	skillComponent := compSkill.NewComponent(skillSpec)
	if err := skillComponent.Init(rt); err != nil {
		t.Fatalf("initialize skill component: %v", err)
	}
	rt.RegisterComponent(skillComponent)

	// The zero ToolConfig leaves mock, internal and MCP tools disabled, so the
	// agent receives no tool references.
	toolsComponent, err := tools.NewToolsComponent(tools.ToolConfig{})
	if err != nil {
		t.Fatalf("create tools component: %v", err)
	}
	if err := toolsComponent.Init(rt); err != nil {
		t.Fatalf("initialize tools component: %v", err)
	}
	rt.RegisterComponent(toolsComponent)

	agentRaw, err := NewAgentComponent(AgentSpec{
		AgentType:         "react",
		Model:             "test/model",
		PromptBasePath:    "../../../prompts",
		PromptFile:        "agentReasonAct.txt",
		MaxIterations:     1,
		ChannelBufferSize: 1,
	})
	if err != nil {
		t.Fatalf("create agent component: %v", err)
	}
	agentComponent := agentRaw.(*AgentComponent)
	if err := agentComponent.Init(rt); err != nil {
		t.Fatalf("initialize agent component: %v", err)
	}
	if got := agentComponent.Agent.skillRules; got != "" {
		t.Fatalf("the skill rules were injected without the skill tools: %q", got)
	}
}

func writeAgentTestSkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("create skill directory: %v", err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, compSkill.SkillFileName), []byte(content), 0o600); err != nil {
		t.Fatalf("write skill file: %v", err)
	}
}
