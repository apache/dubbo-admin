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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	comp "dubbo-admin-ai/component/context"
	compSkill "dubbo-admin-ai/component/skill"
	memorystore "dubbo-admin-ai/store/memory"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

func TestShippedTemplateUpgradePreservesOldSessions(t *testing.T) {
	t.Setenv(compSkill.SkillsDirsEnv, "")
	t.Setenv("HOME", t.TempDir())
	provider, g := newCompiledTestModel(t)
	normalTool := genkitDefineTestTool(t, g, "dubbo_service_status")

	promptsDir := filepath.Join("..", "..", "..", "prompts")
	archivePath := filepath.Join(promptsDir, "react-v1.json")
	archiveData, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read archived template: %v", err)
	}
	var archived comp.Template
	if err := json.Unmarshal(archiveData, &archived); err != nil {
		t.Fatalf("decode archived template: %v", err)
	}
	const oldRef = "react@1:7f51b71a8de1c21880efb0f1295203f01b0a0ecfee777525c27e76cdeb03594b"
	if archived.Ref() != oldRef {
		t.Fatalf("archived template ref = %s, want baseline %s", archived.Ref(), oldRef)
	}
	if strings.Contains(archived.Shared, "# Controlled Skill Instructions") {
		t.Fatal("archived v1 template contains the new skill instruction section")
	}

	// Simulate a Session created before the prompt change on template v1.
	oldPromptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldPromptDir, "agentReasonAct.txt"), []byte(archived.Shared), 0o600); err != nil {
		t.Fatal(err)
	}
	oldSpec := &AgentSpec{
		AgentType:         "react",
		Model:             "fixture/fixture",
		PromptBasePath:    oldPromptDir,
		PromptFile:        "agentReasonAct.txt",
		TemplateID:        "react",
		TemplateVersion:   "1",
		MaxIterations:     2,
		ChannelBufferSize: 16,
		MaxTokens:         2048,
		Timeout:           5,
	}
	oldSpec.ApplyDefaults()
	s := memorystore.NewMemoryStore(10)
	createAgentSession(t, s, "compiled")
	oldAgent, err := NewReActAgentWithStore(g, s, oldSpec, newToolTimeoutResolver(5, nil), nil, []ai.ToolRef{normalTool}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(oldAgent.Stop)
	if oldAgent.TemplateReference() != oldRef {
		t.Fatalf("old agent ref = %s, want %s", oldAgent.TemplateReference(), oldRef)
	}
	runCompiledInteraction(t, oldAgent, s, "before-upgrade")

	// Restart on the shipped v2 prompt with Skill disabled (no skill rules) and
	// the archived v1 definition registered.
	newSpec := &AgentSpec{
		AgentType:            "react",
		Model:                "fixture/fixture",
		PromptBasePath:       promptsDir,
		PromptFile:           "agentReasonAct.txt",
		TemplateID:           "react",
		TemplateVersion:      "2",
		TemplateArchiveFiles: []string{archivePath},
		MaxIterations:        2,
		ChannelBufferSize:    16,
		MaxTokens:            2048,
		Timeout:              5,
	}
	newSpec.ApplyDefaults()
	newAgent, err := NewReActAgentWithStore(g, s, newSpec, newToolTimeoutResolver(5, nil), nil, []ai.ToolRef{normalTool}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(newAgent.Stop)
	if !strings.HasPrefix(newAgent.TemplateReference(), "react@2:") {
		t.Fatalf("new agent ref = %s, want react@2", newAgent.TemplateReference())
	}
	runCompiledInteraction(t, newAgent, s, "after-upgrade")

	freshStore := memorystore.NewMemoryStore(10)
	createAgentSession(t, freshStore, "compiled")
	freshAgent, err := NewReActAgentWithStore(g, freshStore, newSpec, newToolTimeoutResolver(5, nil), nil, []ai.ToolRef{normalTool}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(freshAgent.Stop)
	runCompiledInteraction(t, freshAgent, freshStore, "new-session")

	provider.mu.Lock()
	requests := append([]map[string]any(nil), provider.requests...)
	provider.mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d, want 3", len(requests))
	}
	oldBefore := requestSystemPrompt(t, requests[0])
	oldAfter := requestSystemPrompt(t, requests[1])
	fresh := requestSystemPrompt(t, requests[2])
	if strings.Contains(oldBefore, "# Controlled Skill Instructions") || strings.Contains(oldAfter, "# Controlled Skill Instructions") {
		t.Fatalf("existing v1 session silently switched to the new prompt")
	}
	if !strings.Contains(fresh, "# Controlled Skill Instructions") {
		t.Fatalf("fresh v2 session did not receive the new prompt: %s", fresh)
	}

	// Relative archive paths resolve against prompt_base_path and dynamic skill
	// rules never alter the pinned template identity.
	relativeSpec := *newSpec
	relativeSpec.TemplateArchiveFiles = []string{"react-v1.json"}
	relativeAgent, err := NewReActAgentWithStore(g, memorystore.NewMemoryStore(10), &relativeSpec, newToolTimeoutResolver(5, nil), nil, []ai.ToolRef{normalTool}, compSkill.SkillRules)
	if err != nil {
		t.Fatalf("relative archive path failed: %v", err)
	}
	t.Cleanup(relativeAgent.Stop)
	if relativeAgent.TemplateReference() != newAgent.TemplateReference() {
		t.Fatalf("skill rules changed the v2 template ref: %s != %s", relativeAgent.TemplateReference(), newAgent.TemplateReference())
	}
}

func genkitDefineTestTool(t *testing.T, g *genkit.Genkit, name string) ai.Tool {
	t.Helper()
	return genkit.DefineTool(g, name, "Fixture tool", func(ctx *ai.ToolContext, input struct{}) (string, error) {
		return "ok", nil
	})
}
