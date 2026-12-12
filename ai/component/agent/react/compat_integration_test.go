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
	"testing"

	"dubbo-admin-ai/component/memory/summary"
	"dubbo-admin-ai/component/models"
	"dubbo-admin-ai/store"
	"dubbo-admin-ai/testutils"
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
