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
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/memory/summary"
	"dubbo-admin-ai/component/models"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/config"
	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/store"
	"dubbo-admin-ai/testutils"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/compat_oai"
)

func compatIntPtr(v int) *int { return &v }

// compiledCompatFixtureCompat is a non-default compatibility profile: the
// endpoint spells the output limit as max_completion_tokens, asks for thinking
// with a boolean enable_thinking switch, and caps the thinking budget through a
// thinking_budget key.
func compiledCompatFixtureCompat(format models.ThinkingFormat) models.ResolvedCompat {
	return models.ResolveCompat(&models.Compat{
		ThinkingFormat:      format,
		ThinkingBudgetField: "thinking_budget",
		ThinkingBudget:      compatIntPtr(1024),
		MaxTokensField:      "max_completion_tokens",
	}, nil)
}

// shippedDashScopeCompat loads the DashScope provider compat from the shipped
// models.yaml through the real config loader, so wire tests exercise the exact
// profile production ships: the qwen switch, max_tokens and an explicit
// enable_thinking: always.
func shippedDashScopeCompat(t *testing.T) models.ResolvedCompat {
	t.Helper()
	modelsYAML := filepath.Join("..", "..", "models", "models.yaml")
	schemaDir, err := filepath.Abs(filepath.Join("..", "..", "..", "schema", "json"))
	if err != nil {
		t.Fatalf("resolve schema dir: %v", err)
	}
	t.Setenv("SCHEMA_DIR", schemaDir)
	loaded, err := config.NewLoader(modelsYAML).LoadComponent("models.yaml")
	if err != nil {
		t.Fatalf("load shipped models.yaml: %v", err)
	}
	var spec models.ModelsSpec
	if err := loaded.Spec.Decode(&spec); err != nil {
		t.Fatalf("decode shipped models spec: %v", err)
	}
	dashscope, ok := spec.Providers["dashscope"]
	if !ok || dashscope.Compat == nil {
		t.Fatal("shipped models.yaml has no dashscope compat block")
	}
	if err := dashscope.Compat.Validate("dashscope"); err != nil {
		t.Fatalf("shipped dashscope compat is invalid: %v", err)
	}
	return models.ResolveCompat(dashscope.Compat, nil)
}

func singleProviderRequest(t *testing.T, provider *providerFixture) map[string]any {
	t.Helper()
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.requests) != 1 {
		t.Fatalf("provider requests = %d, want 1", len(provider.requests))
	}
	return provider.requests[0]
}

func requireRequestNumber(t *testing.T, body map[string]any, key string, want float64) {
	t.Helper()
	got, ok := body[key].(float64)
	if !ok || got != want {
		t.Fatalf("request %q = %v, want %v; body: %s", key, body[key], want, mustJSON(body))
	}
}

func requireRequestAbsent(t *testing.T, body map[string]any, key string) {
	t.Helper()
	if value, ok := body[key]; ok {
		t.Fatalf("request unexpectedly contains %q = %v; body: %s", key, value, mustJSON(body))
	}
}

func mustJSON(v any) string {
	encoded, _ := json.Marshal(v)
	return string(encoded)
}

// TestCompiledRequestsApplyProviderCompat drives the real production request
// path — compile, compiledPrompt.Render, genkit dispatch — against an httptest
// provider and asserts the fields that reached the wire. It fails if the
// compiled path stops calling compat.ApplyRequest, or if sampling parameters
// are not dropped for the formats that reject them alongside reasoning.
func TestCompiledRequestsApplyProviderCompat(t *testing.T) {
	tests := []struct {
		name        string
		format      models.ThinkingFormat
		wantDropped bool
	}{
		{name: "qwen keeps sampling and sends the boolean thinking switch", format: models.ThinkingFormatQwen},
		{name: "openai drops sampling and sends the effort level", format: models.ThinkingFormatOpenAI, wantDropped: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := &providerFixture{}
			ra, backend, _, _, _ := compilerAgentFixtureWith(t, provider, compiledCompatFixtureCompat(tc.format), func(spec *AgentSpec) {
				spec.Temperature = 0.7
				spec.TopP = 0.9
				spec.ReasoningEffort = "high"
			})
			runCompiledInteraction(t, ra, backend, "compat")

			provider.mu.Lock()
			requests := append([]map[string]any(nil), provider.requests...)
			provider.mu.Unlock()
			if len(requests) != 1 {
				t.Fatalf("provider requests = %d, want 1", len(requests))
			}
			body := requests[0]

			// The configured length field carries the output reservation, and
			// the standard spelling must not be sent as well.
			requireRequestNumber(t, body, "max_completion_tokens", 512)
			requireRequestAbsent(t, body, "max_tokens")
			// The thinking cap travels whether or not the call reasons.
			requireRequestNumber(t, body, "thinking_budget", 1024)

			if tc.wantDropped {
				requireRequestAbsent(t, body, "temperature")
				requireRequestAbsent(t, body, "top_p")
				requireRequestAbsent(t, body, "enable_thinking")
				if body["reasoning_effort"] != "high" {
					t.Fatalf("reasoning_effort = %v, want high; body: %s", body["reasoning_effort"], mustJSON(body))
				}
				return
			}
			// This format accepts sampling parameters next to a reasoning
			// request, so the configured values must survive, and thinking is
			// requested with the boolean switch rather than an effort level.
			requireRequestNumber(t, body, "temperature", 0.7)
			requireRequestNumber(t, body, "top_p", 0.9)
			if body["enable_thinking"] != true {
				t.Fatalf("enable_thinking = %v, want true; body: %s", body["enable_thinking"], mustJSON(body))
			}
			requireRequestAbsent(t, body, "reasoning_effort")
		})
	}
}

// TestSummaryModelUsesItsOwnProviderCompat proves each request is shaped by
// the compatibility profile of the model it is addressed to. A separately
// configured summary model points at its own endpoint, whose wire spelling must
// not inherit the main model's provider profile.
func TestSummaryModelUsesItsOwnProviderCompat(t *testing.T) {
	mainProvider := &providerFixture{}
	summaryProvider := &providerFixture{}
	mainServer := httptest.NewServer(mainProvider)
	t.Cleanup(mainServer.Close)
	summaryServer := httptest.NewServer(summaryProvider)
	t.Cleanup(summaryServer.Close)

	const (
		mainProviderName    = "primary"
		summaryProviderName = "aux"
		mainModel           = mainProviderName + "/model"
		summaryModel        = summaryProviderName + "/summary"
	)
	mainPlugin := &compat_oai.OpenAICompatible{Provider: mainProviderName, APIKey: "test", BaseURL: mainServer.URL + "/v1"}
	summaryPlugin := &compat_oai.OpenAICompatible{Provider: summaryProviderName, APIKey: "test", BaseURL: summaryServer.URL + "/v1"}
	g := genkit.Init(context.Background(), genkit.WithPlugins(mainPlugin, summaryPlugin))
	genkit.RegisterAction(g, mainPlugin.DefineModel(mainProviderName, "model", ai.ModelOptions{Supports: &compat_oai.BasicText}))
	genkit.RegisterAction(g, summaryPlugin.DefineModel(summaryProviderName, "summary", ai.ModelOptions{Supports: &compat_oai.BasicText}))

	rt := runtime.NewRuntime()
	rt.SetGenkitRegistry(g)
	memoryComponentRaw, err := memory.NewMemoryComponentFromSpec(*memory.DefaultMemorySpec())
	if err != nil {
		t.Fatalf("create memory component: %v", err)
	}
	memoryComponent := memoryComponentRaw.(*memory.MemoryComponent)
	if err := memoryComponent.Init(rt); err != nil {
		t.Fatalf("initialize memory component: %v", err)
	}
	t.Cleanup(func() { _ = memoryComponent.Stop() })
	rt.RegisterComponent(memoryComponent)
	toolsComponent, err := tools.NewToolsComponent(tools.ToolConfig{})
	if err != nil {
		t.Fatalf("create tools component: %v", err)
	}
	rt.RegisterComponent(toolsComponent)
	modelsComponent, err := models.NewModelsComponent(mainModel, mainProviderName+"/embed", map[string]models.ProviderConfig{
		mainProviderName: {
			APIKey:  "test",
			BaseURL: mainServer.URL + "/v1",
			Compat: &models.Compat{
				ThinkingFormat:      models.ThinkingFormatQwen,
				ThinkingBudgetField: "thinking_budget",
				ThinkingBudget:      compatIntPtr(1024),
				MaxTokensField:      "max_completion_tokens",
			},
			Models: []models.ModelInfo{{Name: "model", Key: "model", Type: "chat"}},
		},
		summaryProviderName: {
			APIKey:  "test",
			BaseURL: summaryServer.URL + "/v1",
			// No compat block: the conservative defaults spell the output limit
			// as max_tokens and carry reasoning_effort.
			Models: []models.ModelInfo{{Name: "summary", Key: "summary", Type: "chat"}},
		},
	})
	if err != nil {
		t.Fatalf("create models component: %v", err)
	}
	rt.RegisterComponent(modelsComponent)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.txt"), []byte("Shared policy"), 0600); err != nil {
		t.Fatal(err)
	}
	spec := AgentSpec{
		AgentType: "react", Model: mainModel, PromptBasePath: dir, PromptFile: "policy.txt",
		MaxIterations: 1, ChannelBufferSize: 16, MaxTokens: 512, Timeout: 5,
		Temperature: 0.7, TopP: 0.9, ReasoningEffort: "high",
	}
	spec.ConversationSummary.Enabled = true
	spec.ConversationSummary.Model = summaryModel
	agentComponentRaw, err := NewAgentComponent(spec)
	if err != nil {
		t.Fatalf("create agent component: %v", err)
	}
	agentComponent := agentComponentRaw.(*AgentComponent)
	if err := agentComponent.Init(rt); err != nil {
		t.Fatalf("initialize agent component: %v", err)
	}
	ra := agentComponent.Agent
	t.Cleanup(ra.Stop)

	conversationStore, err := memoryComponent.GetStore()
	if err != nil {
		t.Fatalf("get conversation store: %v", err)
	}
	backend, ok := conversationStore.(store.BackendStore)
	if !ok {
		t.Fatalf("conversation store %T does not support interactions", conversationStore)
	}
	createAgentSession(t, conversationStore, "compiled")
	runCompiledInteraction(t, ra, backend, "compat")

	ctx := testutils.ContextWithTestAccess(context.Background())
	if _, err := ra.generateSummary(ctx, summary.GenerateRequest{
		ActiveTurn:    1,
		Access:        testutils.TestAccess(),
		SessionID:     "compiled",
		InteractionID: "summary-compat",
		Model:         summaryModel,
		OutputTokens:  768,
		Batch:         store.SummaryBatch{Text: "summary evidence"},
	}); err != nil {
		t.Fatalf("generate summary: %v", err)
	}

	requests := func(provider *providerFixture) []map[string]any {
		provider.mu.Lock()
		defer provider.mu.Unlock()
		return append([]map[string]any(nil), provider.requests...)
	}
	mainRequests := requests(mainProvider)
	if len(mainRequests) != 1 {
		t.Fatalf("main provider requests = %d, want 1", len(mainRequests))
	}
	summaryRequests := requests(summaryProvider)
	if len(summaryRequests) != 1 {
		t.Fatalf("summary provider requests = %d, want 1", len(summaryRequests))
	}

	mainBody := mainRequests[0]
	requireRequestNumber(t, mainBody, "max_completion_tokens", 512)
	requireRequestAbsent(t, mainBody, "max_tokens")
	requireRequestNumber(t, mainBody, "thinking_budget", 1024)
	if mainBody["enable_thinking"] != true {
		t.Fatalf("main enable_thinking = %v, want true; body: %s", mainBody["enable_thinking"], mustJSON(mainBody))
	}
	requireRequestAbsent(t, mainBody, "reasoning_effort")

	summaryBody := summaryRequests[0]
	requireRequestNumber(t, summaryBody, "max_tokens", 768)
	requireRequestAbsent(t, summaryBody, "max_completion_tokens")
	requireRequestAbsent(t, summaryBody, "enable_thinking")
	requireRequestAbsent(t, summaryBody, "thinking_budget")
	if summaryBody["reasoning_effort"] != "high" {
		t.Fatalf("summary reasoning_effort = %v, want high; body: %s", summaryBody["reasoning_effort"], mustJSON(summaryBody))
	}
}

// TestSummaryRequestsApplyProviderCompat proves the auxiliary summary call
// renders through the same compatibility layer as the main loop.
func TestSummaryRequestsApplyProviderCompat(t *testing.T) {
	provider := &providerFixture{summaries: true}
	ra, _, _, _, _ := compilerAgentFixtureWith(t, provider, compiledCompatFixtureCompat(models.ThinkingFormatQwen), func(spec *AgentSpec) {
		spec.ReasoningEffort = "high"
		spec.ConversationSummary.Enabled = true
	})
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	if _, err := ra.generateSummary(ctx, summary.GenerateRequest{
		ActiveTurn:    1,
		Access:        access,
		SessionID:     "compiled",
		InteractionID: "summary-compat",
		Model:         ra.model,
		OutputTokens:  768,
		Batch:         store.SummaryBatch{Text: "summary evidence"},
	}); err != nil {
		t.Fatalf("generate summary: %v", err)
	}

	provider.mu.Lock()
	requests := append([]map[string]any(nil), provider.requests...)
	provider.mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("provider requests = %d, want 1", len(requests))
	}
	body := requests[0]
	requireRequestNumber(t, body, "max_completion_tokens", 768)
	requireRequestAbsent(t, body, "max_tokens")
	requireRequestNumber(t, body, "thinking_budget", 1024)
	if body["enable_thinking"] != true {
		t.Fatalf("enable_thinking = %v, want true; body: %s", body["enable_thinking"], mustJSON(body))
	}
}

// Explicit preserve_thinking has to reach both the compiled main request and
// the auxiliary summary request even when the thinking switch is omitted for
// that request, and only the preserve flag should remain in
// chat_template_kwargs.
func TestQwenChatTemplateKeepsExplicitPreserveThinkingWhenSwitchOmitted(t *testing.T) {
	combinations := []struct {
		name   string
		mode   models.EnableThinkingMode
		effort string
	}{
		{
			name:   "never with reasoning requested",
			mode:   models.EnableThinkingNever,
			effort: "high",
		},
		{
			name:   "when_requested without reasoning",
			mode:   models.EnableThinkingWhenRequested,
			effort: "",
		},
	}

	for _, combination := range combinations {
		for _, path := range []string{"compiled", "summary"} {
			t.Run(combination.name+"/"+path, func(t *testing.T) {
				provider := &providerFixture{summaries: path == "summary"}
				compat := models.ResolveCompat(&models.Compat{
					ThinkingFormat:   models.ThinkingFormatQwenChatTemplate,
					EnableThinking:   combination.mode,
					PreserveThinking: boolTestPtr(false),
				}, nil)
				ra, backend, _, _, _ := compilerAgentFixtureWith(t, provider, compat, func(spec *AgentSpec) {
					spec.ReasoningEffort = combination.effort
					if path == "summary" {
						spec.ConversationSummary.Enabled = true
					}
				})

				if path == "compiled" {
					runCompiledInteraction(t, ra, backend, "qwen-chat-template-preserve")
				} else {
					ctx := testutils.ContextWithTestAccess(context.Background())
					if _, err := ra.generateSummary(ctx, summary.GenerateRequest{
						ActiveTurn:    1,
						Access:        testutils.TestAccess(),
						SessionID:     "compiled",
						InteractionID: "qwen-chat-template-preserve",
						Model:         ra.model,
						OutputTokens:  768,
						Batch:         store.SummaryBatch{Text: "summary evidence"},
					}); err != nil {
						t.Fatalf("generate summary: %v", err)
					}
				}

				body := singleProviderRequest(t, provider)
				kwargs, ok := body["chat_template_kwargs"].(map[string]any)
				if !ok {
					t.Fatalf("chat_template_kwargs = %v, want a map; body: %s", body["chat_template_kwargs"], mustJSON(body))
				}
				got, present := kwargs["preserve_thinking"]
				if !present || got != false {
					t.Fatalf("preserve_thinking = %v (present=%v), want false; body: %s", got, present, mustJSON(body))
				}
				if value, present := kwargs["enable_thinking"]; present {
					t.Fatalf("enable_thinking = %v, want it absent when the thinking switch is omitted; body: %s", value, mustJSON(body))
				}
				requireRequestAbsent(t, body, "enable_thinking")
			})
		}
	}
}

// TestShippedDashScopeCompatWithoutReasoningEffort pins the shipped default on
// the wire. With no reasoning_effort configured, the DashScope compat still
// sends enable_thinking: false on every request, uses max_tokens, and carries
// neither reasoning_effort nor a thinking_budget.
func TestShippedDashScopeCompatWithoutReasoningEffort(t *testing.T) {
	compat := shippedDashScopeCompat(t)
	if compat.ThinkingFormat != models.ThinkingFormatQwen {
		t.Fatalf("shipped dashscope thinking_format = %q, want qwen", compat.ThinkingFormat)
	}
	if compat.MaxTokensField != "max_tokens" {
		t.Fatalf("shipped dashscope max_tokens_field = %q, want max_tokens", compat.MaxTokensField)
	}
	if compat.EnableThinking != models.EnableThinkingAlways {
		t.Fatalf("shipped dashscope enable_thinking = %q, want always", compat.EnableThinking)
	}

	assertBody := func(t *testing.T, body map[string]any, wantMaxTokens float64) {
		t.Helper()
		requireRequestNumber(t, body, "max_tokens", wantMaxTokens)
		requireRequestAbsent(t, body, "max_completion_tokens")
		if body["enable_thinking"] != false {
			t.Fatalf("enable_thinking = %v, want false; body: %s", body["enable_thinking"], mustJSON(body))
		}
		requireRequestAbsent(t, body, "reasoning_effort")
		requireRequestAbsent(t, body, "thinking_budget")
	}

	t.Run("compiled main request", func(t *testing.T) {
		provider := &providerFixture{}
		ra, backend, _, _, _ := compilerAgentFixtureWith(t, provider, compat, func(spec *AgentSpec) {
			spec.ReasoningEffort = ""
		})
		runCompiledInteraction(t, ra, backend, "dashscope-default")
		assertBody(t, singleProviderRequest(t, provider), 512)
	})

	t.Run("summary request", func(t *testing.T) {
		provider := &providerFixture{summaries: true}
		ra, _, _, _, _ := compilerAgentFixtureWith(t, provider, compat, func(spec *AgentSpec) {
			spec.ReasoningEffort = ""
			spec.ConversationSummary.Enabled = true
		})
		ctx := testutils.ContextWithTestAccess(context.Background())
		if _, err := ra.generateSummary(ctx, summary.GenerateRequest{
			ActiveTurn:    1,
			Access:        testutils.TestAccess(),
			SessionID:     "compiled",
			InteractionID: "dashscope-summary",
			Model:         ra.model,
			OutputTokens:  768,
			Batch:         store.SummaryBatch{Text: "summary evidence"},
		}); err != nil {
			t.Fatalf("generate summary: %v", err)
		}
		assertBody(t, singleProviderRequest(t, provider), 768)
	})
}

// keep_sampling_params_with_reasoning overrides the format default on the
// compiled production path: an OpenAI-format endpoint that accepts sampling
// parameters alongside a reasoning effort keeps them, and a format that
// normally keeps them can drop them explicitly.
func TestCompiledRequestsSamplingOverride(t *testing.T) {
	tests := []struct {
		name        string
		format      models.ThinkingFormat
		keep        *bool
		wantDropped bool
	}{
		{
			name:        "openai keeps sampling when the override is true",
			format:      models.ThinkingFormatOpenAI,
			keep:        boolTestPtr(true),
			wantDropped: false,
		},
		{
			name:        "qwen drops sampling when the override is false",
			format:      models.ThinkingFormatQwen,
			keep:        boolTestPtr(false),
			wantDropped: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := &providerFixture{}
			compat := models.ResolveCompat(&models.Compat{
				ThinkingFormat:                  tc.format,
				MaxTokensField:                  "max_completion_tokens",
				KeepSamplingParamsWithReasoning: tc.keep,
			}, nil)
			ra, backend, _, _, _ := compilerAgentFixtureWith(t, provider, compat, func(spec *AgentSpec) {
				spec.Temperature = 0.7
				spec.TopP = 0.9
				spec.ReasoningEffort = "high"
			})
			runCompiledInteraction(t, ra, backend, "compat-sampling")
			body := singleProviderRequest(t, provider)

			if tc.wantDropped {
				requireRequestAbsent(t, body, "temperature")
				requireRequestAbsent(t, body, "top_p")
			} else {
				requireRequestNumber(t, body, "temperature", 0.7)
				requireRequestNumber(t, body, "top_p", 0.9)
			}
			if tc.format == models.ThinkingFormatOpenAI {
				if body["reasoning_effort"] != "high" {
					t.Fatalf("reasoning_effort = %v, want high; body: %s", body["reasoning_effort"], mustJSON(body))
				}
				requireRequestAbsent(t, body, "enable_thinking")
			} else {
				if body["enable_thinking"] != true {
					t.Fatalf("enable_thinking = %v, want true; body: %s", body["enable_thinking"], mustJSON(body))
				}
				requireRequestAbsent(t, body, "reasoning_effort")
			}
		})
	}
}
