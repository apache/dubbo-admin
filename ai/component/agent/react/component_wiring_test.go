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
	"strings"
	"testing"

	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/models"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/runtime"

	"github.com/firebase/genkit/go/genkit"
)

// registerModelsComponent registers a models component without initializing
// it. The initialization path calls genkit.Init, which may only run once per
// process, and the wiring under test does not need a registered model.
func registerModelsComponent(t *testing.T, rt *runtime.Runtime) {
	t.Helper()
	modelsComponent, err := models.NewModelsComponent("test/model", "test/embedding", map[string]models.ProviderConfig{
		"test": {BaseURL: "http://example.invalid"},
	})
	if err != nil {
		t.Fatalf("create models component: %v", err)
	}
	rt.RegisterComponent(modelsComponent)
}

func TestNewAgentComponentAppliesContextWindowDefault(t *testing.T) {
	raw, err := NewAgentComponent(AgentSpec{ContextWindowTurns: 0})
	if err != nil {
		t.Fatalf("create agent component: %v", err)
	}
	component := raw.(*AgentComponent)
	if component.spec.ContextWindowTurns != defaultContextWindowTurns {
		t.Fatalf("context_window_turns = %d, want %d", component.spec.ContextWindowTurns, defaultContextWindowTurns)
	}
}

// newAgentTestRuntime builds a runtime with the components the agent needs.
// The models component is left out, so that a caller can decide whether the
// agent is expected to start without it.
func newAgentTestRuntime(t *testing.T) (*runtime.Runtime, *hooks.Component) {
	t.Helper()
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
	toolsComponent, err := tools.NewToolsComponent(tools.ToolConfig{})
	if err != nil {
		t.Fatalf("create tools component: %v", err)
	}
	rt.RegisterComponent(toolsComponent)

	hooksComponent := hooks.NewComponent(hooks.Spec{})
	if err := hooksComponent.Init(rt); err != nil {
		t.Fatalf("initialize hooks component: %v", err)
	}
	rt.RegisterComponent(hooksComponent)
	return rt, hooksComponent
}

func TestAgentComponentKeepsEmptyManagerForLateHookRegistration(t *testing.T) {
	rt, hooksComponent := newAgentTestRuntime(t)

	registerModelsComponent(t, rt)

	agentComponentRaw, err := NewAgentComponent(AgentSpec{AgentType: "react", Model: "test/model", PromptBasePath: "../../../prompts", PromptFile: "agentReasonAct.txt", MaxIterations: 1, ChannelBufferSize: 1})
	if err != nil {
		t.Fatalf("create agent component: %v", err)
	}
	agentComponent := agentComponentRaw.(*AgentComponent)
	if err := agentComponent.Init(rt); err != nil {
		t.Fatalf("initialize agent component: %v", err)
	}
	if agentComponent.Agent.hookManager != hooksComponent.GetManager() {
		t.Fatal("agent did not retain the hooks manager")
	}

	calls := 0
	if err := hooksComponent.GetManager().Register(hooks.Registration{
		Events: []hooks.Event{hooks.EventInteractionStart},
		Hook: func(ctx context.Context, _ hooks.State) context.Context {
			calls++
			return ctx
		},
	}); err != nil {
		t.Fatalf("register late hook: %v", err)
	}
	emitHook(agentComponent.Agent.hookManager, context.Background(), hooks.State{Event: hooks.EventInteractionStart})
	if calls != 1 {
		t.Fatalf("late hook calls = %d, want 1", calls)
	}
}

// The agent cannot spell a request without the endpoint quirks, so a missing
// models component has to stop the startup.
//
// Falling back to the conservative defaults hides the misconfiguration until
// the endpoint rejects a request in the middle of a conversation, which is
// the failure the compatibility layer exists to prevent.
func TestAgentComponentRequiresTheModelsComponent(t *testing.T) {
	rt, _ := newAgentTestRuntime(t)

	agentComponentRaw, err := NewAgentComponent(AgentSpec{AgentType: "react", Model: "test/model", PromptBasePath: "../../../prompts", PromptFile: "agentReasonAct.txt", MaxIterations: 1, ChannelBufferSize: 1})
	if err != nil {
		t.Fatalf("create agent component: %v", err)
	}
	agentComponent := agentComponentRaw.(*AgentComponent)

	err = agentComponent.Init(rt)
	if err == nil {
		t.Fatal("the agent started without a models component")
	}
	if !strings.Contains(err.Error(), "models component not found") {
		t.Fatalf("Init() error = %v, want it to name the missing models component", err)
	}
}

// The models component has to be in place before the agent reads the
// endpoint quirks, so the order of the two registrations is part of the
// contract rather than a matter of luck.
func TestAgentComponentReadsTheModelCompatOfTheConfiguredModel(t *testing.T) {
	rt, _ := newAgentTestRuntime(t)

	modelsComponent, err := models.NewModelsComponent("test/model", "test/embedding", map[string]models.ProviderConfig{
		"test": {
			BaseURL: "http://example.invalid",
			Compat:  &models.Compat{ThinkingFormat: models.ThinkingFormatQwen},
			Models: []models.ModelInfo{{
				Name: "model",
				Key:  "model-plus",
				Type: "chat",
				Compat: &models.Compat{
					ThinkingFormat: models.ThinkingFormatOpenAI,
				},
			}},
		},
	})
	if err != nil {
		t.Fatalf("create models component: %v", err)
	}
	rt.RegisterComponent(modelsComponent)

	agentComponentRaw, err := NewAgentComponent(AgentSpec{AgentType: "react", Model: "test/model-plus", PromptBasePath: "../../../prompts", PromptFile: "agentReasonAct.txt", MaxIterations: 1, ChannelBufferSize: 1})
	if err != nil {
		t.Fatalf("create agent component: %v", err)
	}
	agentComponent := agentComponentRaw.(*AgentComponent)
	if err := agentComponent.Init(rt); err != nil {
		t.Fatalf("initialize agent component: %v", err)
	}
	if agentComponent.Agent.compat.ThinkingFormat != models.ThinkingFormatOpenAI {
		t.Fatalf("thinking_format = %q, want the model-level openai", agentComponent.Agent.compat.ThinkingFormat)
	}
}
