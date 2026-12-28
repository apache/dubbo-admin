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

	compSkill "dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/runtime"
	memorystore "dubbo-admin-ai/store/memory"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/compat_oai"
)

// newCompiledTestModel starts a local OpenAI-compatible fixture for a compiled
// agent interaction.
func newCompiledTestModel(t *testing.T) (*providerFixture, *genkit.Genkit) {
	t.Helper()
	provider := &providerFixture{}
	server := httptest.NewServer(provider)
	t.Cleanup(server.Close)
	plugin := &compat_oai.OpenAICompatible{Provider: "fixture", APIKey: "test", BaseURL: server.URL + "/v1"}
	g := genkit.Init(context.Background(), genkit.WithPlugins(plugin))
	genkit.RegisterAction(g, plugin.DefineModel("fixture", "fixture", ai.ModelOptions{Supports: &compat_oai.BasicText}))
	return provider, g
}

func defineSkillTestTools(t *testing.T, g *genkit.Genkit) []ai.ToolRef {
	t.Helper()
	lookup := genkit.DefineTool(g, "lookup", "Lookup fixture", func(ctx *ai.ToolContext, input struct {
		Name string `json:"name"`
	}) (map[string]any, error) {
		return map[string]any{"name": input.Name}, nil
	})
	refs := []ai.ToolRef{lookup}
	for _, name := range compSkill.ToolNames() {
		refs = append(refs, genkit.DefineTool(g, name, "Skill fixture "+name, func(ctx *ai.ToolContext, input skillTestToolInput) (map[string]any, error) {
			return map[string]any{"ok": true}, nil
		}))
	}
	return refs
}

func newInlineSkillComponent(t *testing.T, root string) *compSkill.Component {
	t.Helper()
	builtin := false
	spec := compSkill.Spec{
		Builtin:       &builtin,
		CustomerPaths: []string{root},
		CatalogMode:   compSkill.CatalogModeInline,
	}
	spec.ApplyDefaults()
	component := compSkill.NewComponent(spec)
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatalf("initialize skill component: %v", err)
	}
	return component
}

func TestCompiledAgentOmitsSkillPromptWhenFinalToolsLackSkillTools(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	t.Setenv("HOME", t.TempDir())
	tests := []struct {
		name           string
		allowedTools   []string
		requiredScopes map[string]string
		wantRules      bool
		wantCatalog    bool
		wantTool       map[string]bool
	}{
		{
			name:        "all_skill_tools_available",
			wantRules:   true,
			wantCatalog: true,
			wantTool: map[string]bool{
				"lookup": true, compSkill.SearchSkillsToolName: true, compSkill.LoadSkillToolName: true, compSkill.ReadSkillFileToolName: true,
			},
		},
		{
			name:         "allowlist_keeps_only_regular_tool",
			allowedTools: []string{"lookup"},
			wantRules:    false,
			wantCatalog:  false,
			wantTool: map[string]bool{
				"lookup": true, compSkill.SearchSkillsToolName: false, compSkill.LoadSkillToolName: false, compSkill.ReadSkillFileToolName: false,
			},
		},
		{
			name:           "scope_filters_search_skills",
			requiredScopes: map[string]string{compSkill.SearchSkillsToolName: "skill:search"},
			wantRules:      false,
			wantCatalog:    false,
			wantTool: map[string]bool{
				"lookup": true, compSkill.SearchSkillsToolName: false, compSkill.LoadSkillToolName: true, compSkill.ReadSkillFileToolName: true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider, g := newCompiledTestModel(t)
			root := t.TempDir()
			writeAgentTestSkill(t, root, "dns-failure", "Use when CoreDNS resolution fails.")
			skillComponent := newInlineSkillComponent(t, root)
			toolRefs := defineSkillTestTools(t, g)

			promptDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(promptDir, "policy.txt"), []byte("# Shared Policy"), 0o600); err != nil {
				t.Fatal(err)
			}
			spec := &AgentSpec{
				AgentType:          "react",
				Model:              "fixture/fixture",
				PromptBasePath:     promptDir,
				PromptFile:         "policy.txt",
				MaxIterations:      2,
				ChannelBufferSize:  16,
				MaxTokens:          512,
				Timeout:            5,
				AllowedTools:       tt.allowedTools,
				ToolRequiredScopes: tt.requiredScopes,
			}
			spec.ApplyDefaults()
			s := memorystore.NewMemoryStore(10)
			createAgentSession(t, s, "compiled")
			ra, err := NewReActAgentWithStore(g, s, spec, newToolTimeoutResolver(5, nil), nil, toolRefs, skillComponent.GetSkillRules())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(ra.Stop)
			runCompiledInteraction(t, ra, s, "skill-filter")

			provider.mu.Lock()
			requests := append([]map[string]any(nil), provider.requests...)
			provider.mu.Unlock()
			if len(requests) != 1 {
				t.Fatalf("provider requests = %d, want 1", len(requests))
			}
			system := requestSystemPrompt(t, requests[0])
			if got := strings.Contains(system, compSkill.SkillRules); got != tt.wantRules {
				t.Fatalf("system carries skill rules = %v, want %v: %s", got, tt.wantRules, system)
			}
			hasCatalog := strings.Contains(system, "# Available Skills") && strings.Contains(system, "<skill-catalog>")
			if hasCatalog != tt.wantCatalog {
				t.Fatalf("system carries inline catalog = %v, want %v: %s", hasCatalog, tt.wantCatalog, system)
			}
			if !tt.wantRules && strings.Contains(system, compSkill.SearchSkillsToolName) {
				t.Fatalf("system still tells the model to call unavailable search_skills: %s", system)
			}
			toolNames := requestToolNames(requests[0])
			for name, want := range tt.wantTool {
				if toolNames[name] != want {
					t.Fatalf("tool %q present = %v, want %v (tools: %v)", name, toolNames[name], want, toolNames)
				}
			}
		})
	}
}

func TestPinnedSessionSurvivesSkillCatalogAndInternalToolChanges(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	t.Setenv("HOME", t.TempDir())
	provider, g := newCompiledTestModel(t)
	root := t.TempDir()
	writeAgentTestSkill(t, root, "skill-one", "Use when alpha failures occur.")
	skillComponent := newInlineSkillComponent(t, root)
	toolRefs := defineSkillTestTools(t, g)

	promptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(promptDir, "policy.txt"), []byte("# Shared Policy"), 0o600); err != nil {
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

	ra, err := NewReActAgentWithStore(g, s, spec, newToolTimeoutResolver(5, nil), nil, toolRefs, "")
	if err != nil {
		t.Fatal(err)
	}
	ra.skillRulesProvider = skillComponent.GetSkillRules
	t.Cleanup(ra.Stop)
	pinned := ra.templateRef
	runCompiledInteraction(t, ra, s, "before-skill-change")

	writeAgentTestSkill(t, root, "skill-two", "Use when beta failures occur.")
	if err := skillComponent.GetCatalog().Refresh(); err != nil {
		t.Fatalf("refresh catalog after add: %v", err)
	}
	if ra.templateRef != pinned {
		t.Fatalf("adding a skill changed the pinned template ref: %s != %s", ra.templateRef, pinned)
	}
	runCompiledInteraction(t, ra, s, "after-skill-add")

	if err := os.RemoveAll(filepath.Join(root, "skill-one")); err != nil {
		t.Fatal(err)
	}
	if err := skillComponent.GetCatalog().Refresh(); err != nil {
		t.Fatalf("refresh catalog after delete: %v", err)
	}
	if ra.templateRef != pinned {
		t.Fatalf("removing a skill changed the pinned template ref: %s != %s", ra.templateRef, pinned)
	}
	runCompiledInteraction(t, ra, s, "after-skill-delete")

	// Restart with internal tools disabled (only the regular lookup tool).
	reduced, err := NewReActAgentWithStore(g, s, spec, newToolTimeoutResolver(5, nil), nil, []ai.ToolRef{genkit.LookupTool(g, "lookup")}, "")
	if err != nil {
		t.Fatal(err)
	}
	reduced.skillRulesProvider = skillComponent.GetSkillRules
	t.Cleanup(reduced.Stop)
	if reduced.templateRef != pinned {
		t.Fatalf("disabling internal tools changed the pinned template ref: %s != %s", reduced.templateRef, pinned)
	}
	runCompiledInteraction(t, reduced, s, "without-internal-tools")

	// Restart again with the skill tools enabled.
	full, err := NewReActAgentWithStore(g, s, spec, newToolTimeoutResolver(5, nil), nil, toolRefs, "")
	if err != nil {
		t.Fatal(err)
	}
	full.skillRulesProvider = skillComponent.GetSkillRules
	t.Cleanup(full.Stop)
	if full.templateRef != pinned {
		t.Fatalf("re-enabling internal tools changed the pinned template ref: %s != %s", full.templateRef, pinned)
	}
	runCompiledInteraction(t, full, s, "with-internal-tools")

	provider.mu.Lock()
	requests := append([]map[string]any(nil), provider.requests...)
	provider.mu.Unlock()
	if len(requests) != 5 {
		t.Fatalf("provider requests = %d, want 5", len(requests))
	}
	systems := make([]string, len(requests))
	for i, request := range requests {
		systems[i] = requestSystemPrompt(t, request)
	}
	if !strings.Contains(systems[0], "- skill-one:") || strings.Contains(systems[0], "- skill-two:") {
		t.Fatalf("initial catalog mismatch: %s", systems[0])
	}
	if !strings.Contains(systems[1], "- skill-one:") || !strings.Contains(systems[1], "- skill-two:") {
		t.Fatalf("catalog after add mismatch: %s", systems[1])
	}
	if strings.Contains(systems[2], "- skill-one:") || !strings.Contains(systems[2], "- skill-two:") {
		t.Fatalf("catalog after delete mismatch: %s", systems[2])
	}
	if strings.Contains(systems[3], compSkill.SkillRules) || strings.Contains(systems[3], "# Available Skills") {
		t.Fatalf("skill prompt leaked without internal tools: %s", systems[3])
	}
	toolNames := requestToolNames(requests[3])
	if toolNames[compSkill.SearchSkillsToolName] || toolNames[compSkill.LoadSkillToolName] || toolNames[compSkill.ReadSkillFileToolName] {
		t.Fatalf("skill tools advertised without internal tools: %v", toolNames)
	}
	if !strings.Contains(systems[4], compSkill.SkillRules) || !strings.Contains(systems[4], "- skill-two:") {
		t.Fatalf("skill prompt missing after re-enabling internal tools: %s", systems[4])
	}
}
