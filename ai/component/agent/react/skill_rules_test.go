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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dubbo-admin-ai/component/memory"
	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/runtime"
	memorystore "dubbo-admin-ai/store/memory"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/compat_oai"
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

// TestBuildPromptsNeutralizesTemplateSyntaxInInlineSkillCatalog exercises the
// legacy genkit prompt path (dotprompt renders ai.WithSystem) with inline skill
// metadata containing Go template / dotprompt delimiters. The inline catalog
// must render without error and contain no template action.
func TestBuildPromptsNeutralizesTemplateSyntaxInInlineSkillCatalog(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeAgentTestSkill(t, root, "template-skill", "'Use when {{#if x}} and {{ foo }} appear.'")

	builtin := false
	skillSpec := compSkill.Spec{
		Builtin:       &builtin,
		CustomerPaths: []string{root},
		CatalogMode:   compSkill.CatalogModeInline,
	}
	skillSpec.ApplyDefaults()
	skillComponent := compSkill.NewComponent(skillSpec)
	if err := skillComponent.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("initialize skill component: %v", err)
	}
	rules := skillComponent.GetSkillRules()

	promptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(promptDir, "policy.txt"), []byte("# Shared Policy"), 0o600); err != nil {
		t.Fatalf("write shared policy: %v", err)
	}
	g := genkit.Init(context.Background())
	spec := &AgentSpec{
		PromptBasePath: promptDir,
		PromptFile:     "policy.txt",
		Temperature:    0,
		MaxTokens:      512,
	}
	act, _, err := (&ReActAgent{skillRules: rules}).buildPrompts(g, spec, "test/model", nil)
	if err != nil {
		t.Fatalf("buildPrompts() error: %v", err)
	}
	actOpts, err := act.Render(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("rendering the act prompt with template-like skill metadata failed: %v", err)
	}
	system := onlySystemMessage(t, actOpts.Messages)
	if strings.Contains(system, "{{") || strings.Contains(system, "}}") {
		t.Fatalf("rendered act prompt still contains template delimiters: %s", system)
	}
	want := "- template-skill: Use when { {#if x} } and { { foo } } appear."
	if !strings.Contains(system, want) {
		t.Fatalf("rendered act prompt does not contain the neutralized catalog entry %q: %s", want, system)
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

type skillTestToolInput struct {
	Query string `json:"query,omitempty"`
	Name  string `json:"name,omitempty"`
	Path  string `json:"path,omitempty"`
}

// TestCompiledAgentOutgoingRequestCarriesSkillPromptByMode runs a compiled
// agent interaction against a local model endpoint and inspects the first
// outgoing HTTP request. The compiled path renders the template rather than
// buildPrompts, so the skill rules and inline catalog must live in the
// template's act policy.
func TestCompiledAgentOutgoingRequestCarriesSkillPromptByMode(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	t.Setenv("HOME", t.TempDir())
	tests := []struct {
		name           string
		enabled        bool
		mode           string
		wantRules      bool
		wantCatalog    bool
		wantSkillTools bool
	}{
		{name: "inline", enabled: true, mode: compSkill.CatalogModeInline, wantRules: true, wantCatalog: true, wantSkillTools: true},
		{name: "search", enabled: true, mode: compSkill.CatalogModeSearch, wantRules: true, wantCatalog: false, wantSkillTools: true},
		{name: "disabled", enabled: false, mode: compSkill.CatalogModeSearch, wantRules: false, wantCatalog: false, wantSkillTools: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := &providerFixture{}
			server := httptest.NewServer(provider)
			t.Cleanup(server.Close)
			plugin := &compat_oai.OpenAICompatible{Provider: "fixture", APIKey: "test", BaseURL: server.URL + "/v1"}
			g := genkit.Init(context.Background(), genkit.WithPlugins(plugin))
			genkit.RegisterAction(g, plugin.DefineModel("fixture", "fixture", ai.ModelOptions{Supports: &compat_oai.BasicText}))

			root := t.TempDir()
			writeAgentTestSkill(t, root, "dns-failure", "'Use when CoreDNS resolution fails with {{#if x}} and {{ foo }}.'")
			enabled := tt.enabled
			builtin := false
			skillSpec := compSkill.Spec{
				Enabled:       &enabled,
				Builtin:       &builtin,
				CustomerPaths: []string{root},
				CatalogMode:   tt.mode,
			}
			skillSpec.ApplyDefaults()
			skillComponent := compSkill.NewComponent(skillSpec)
			if err := skillComponent.Init(runtime.NewRuntime()); err != nil {
				t.Fatalf("initialize skill component: %v", err)
			}
			// Mirror the tools component: the skill tools only exist when the
			// skill component serves a catalog.
			var toolRefs []ai.ToolRef
			if skillComponent.GetCatalog() != nil {
				for _, name := range compSkill.ToolNames() {
					toolRefs = append(toolRefs, genkit.DefineTool(g, name, "Skill fixture "+name, func(ctx *ai.ToolContext, input skillTestToolInput) (map[string]any, error) {
						return map[string]any{"ok": true}, nil
					}))
				}
			}

			promptDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(promptDir, "policy.txt"), []byte("Shared policy"), 0o600); err != nil {
				t.Fatal(err)
			}
			spec := &AgentSpec{
				AgentType:         "react",
				Model:             "fixture/fixture",
				PromptBasePath:    promptDir,
				PromptFile:        "policy.txt",
				MaxIterations:     2,
				ChannelBufferSize: 16,
				MaxTokens:         512,
				Timeout:           5,
			}
			spec.ApplyDefaults()
			s := memorystore.NewMemoryStore(10)
			createAgentSession(t, s, "compiled")
			ra, err := NewReActAgentWithStore(g, s, spec, newToolTimeoutResolver(5, nil), nil, toolRefs, skillComponent.GetSkillRules())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(ra.Stop)
			runCompiledInteraction(t, ra, s, "skill-prompt")

			provider.mu.Lock()
			requests := append([]map[string]any(nil), provider.requests...)
			provider.mu.Unlock()
			if len(requests) != 1 {
				t.Fatalf("provider requests = %d, want 1", len(requests))
			}
			system := requestSystemPrompt(t, requests[0])
			hasRules := strings.Contains(system, compSkill.SkillRules)
			if hasRules != tt.wantRules {
				t.Fatalf("system carries skill rules = %v, want %v: %s", hasRules, tt.wantRules, system)
			}
			if !tt.wantRules && strings.Contains(system, "# Skill Mechanism") {
				t.Fatalf("system carries a partial skill rules block: %s", system)
			}
			hasCatalog := strings.Contains(system, "# Available Skills") &&
				strings.Contains(system, "<skill-catalog>") &&
				strings.Contains(system, "- dns-failure: Use when CoreDNS resolution fails with { {#if x} } and { { foo } }.")
			if hasCatalog != tt.wantCatalog {
				t.Fatalf("system carries inline catalog = %v, want %v: %s", hasCatalog, tt.wantCatalog, system)
			}
			if strings.Contains(system, "{{") || strings.Contains(system, "}}") {
				t.Fatalf("compiled system prompt carries template delimiters: %s", system)
			}
			toolNames := requestToolNames(requests[0])
			for _, name := range compSkill.ToolNames() {
				if toolNames[name] != tt.wantSkillTools {
					t.Fatalf("tool %q present = %v, want %v (tools: %v)", name, toolNames[name], tt.wantSkillTools, toolNames)
				}
			}
		})
	}
}

func requestSystemPrompt(t *testing.T, request map[string]any) string {
	t.Helper()
	messages, _ := request["messages"].([]any)
	var systems []string
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		if message["role"] != "system" {
			continue
		}
		content, _ := message["content"].(string)
		systems = append(systems, content)
	}
	if len(systems) != 1 {
		t.Fatalf("provider request has %d system messages, want 1: %v", len(systems), messages)
	}
	return systems[0]
}

func requestToolNames(request map[string]any) map[string]bool {
	names := map[string]bool{}
	tools, _ := request["tools"].([]any)
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		function, _ := tool["function"].(map[string]any)
		if name, ok := function["name"].(string); ok {
			names[name] = true
		}
	}
	return names
}
