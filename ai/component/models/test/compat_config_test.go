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

package modelstest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dubbo-admin-ai/component/models"
	"dubbo-admin-ai/config"
)

// loadModelsSpec runs the real shipped models.yaml through the real config
// loader, so schema validation, ${VAR} expansion and strict field checking all
// apply. The provider and model_info schema definitions set
// additionalProperties:false, which means a compat key added to the Go struct
// but not to the JSON schema is rejected here rather than at startup.
func loadModelsSpec(t *testing.T) *models.ModelsSpec {
	t.Helper()

	modelsYAML := filepath.Join("..", "models.yaml")
	schemaDir, err := filepath.Abs(filepath.Join("..", "..", "..", "schema", "json"))
	if err != nil {
		t.Fatalf("resolve schema dir: %v", err)
	}
	t.Setenv("SCHEMA_DIR", schemaDir)

	loaded, err := config.NewLoader(modelsYAML).LoadComponent("models.yaml")
	if err != nil {
		t.Fatalf("load %s: %v", modelsYAML, err)
	}

	var spec models.ModelsSpec
	if err := loaded.Spec.Decode(&spec); err != nil {
		t.Fatalf("decode models spec: %v", err)
	}
	return &spec
}

func TestShippedModelsYAML_Loads(t *testing.T) {
	spec := loadModelsSpec(t)
	if spec.DefaultModel == "" {
		t.Error("default_model should be set")
	}
	if len(spec.Providers) == 0 {
		t.Fatal("expected at least one provider")
	}
}

func TestShippedDashScopeCompat(t *testing.T) {
	spec := loadModelsSpec(t)

	dashscope, ok := spec.Providers["dashscope"]
	if !ok {
		t.Fatal("dashscope provider missing from models.yaml")
	}
	if dashscope.Compat == nil {
		t.Fatal("dashscope should carry a compat block")
	}

	// The block has to survive cross-field validation, or the service refuses
	// to start.
	if err := dashscope.Compat.Validate("dashscope"); err != nil {
		t.Fatalf("shipped dashscope compat is invalid: %v", err)
	}

	resolved := models.ResolveCompat(dashscope.Compat, nil)
	if resolved.ThinkingFormat != models.ThinkingFormatQwen {
		t.Errorf("thinking_format = %q, want qwen", resolved.ThinkingFormat)
	}
	if resolved.MaxTokensField != "max_tokens" {
		t.Errorf("max_tokens_field = %q, want max_tokens", resolved.MaxTokensField)
	}
	// Boolean-switch formats send enable_thinking on every request; the shipped
	// config makes the default explicit so the wire behavior is visible.
	if dashscope.Compat.EnableThinking != models.EnableThinkingAlways {
		t.Errorf("enable_thinking = %q, want always", dashscope.Compat.EnableThinking)
	}
	if resolved.EnableThinking != models.EnableThinkingAlways {
		t.Errorf("resolved enable_thinking = %q, want always", resolved.EnableThinking)
	}
	// The shipped config sets no cap: the endpoint decides how much it thinks.
	// A budget field on its own would send nothing, and sending -1 would look
	// like a guard while bounding nothing.
	if resolved.ThinkingBudgetField != "" {
		t.Errorf("thinking_budget_field = %q, want it unset", resolved.ThinkingBudgetField)
	}
	if resolved.ThinkingBudget != 0 {
		t.Errorf("thinking_budget = %d, want it unset", resolved.ThinkingBudget)
	}
	// The capabilities that are not wired up yet stay at their conservative
	// defaults. The shipped block cannot set them at all: Validate refuses a
	// reserved field, and the block above has to survive that check.
	if resolved.SupportsDeveloperRole {
		t.Error("dashscope should not be marked as accepting the developer role")
	}
	if resolved.SupportsStrictMode {
		t.Error("the Qwen family rejects strict tool definitions")
	}
}

// A model that is not configured individually must inherit the provider block
// rather than silently reverting to defaults.
func TestShippedCompat_InheritedByModels(t *testing.T) {
	spec := loadModelsSpec(t)
	dashscope := spec.Providers["dashscope"]

	for _, m := range dashscope.Models {
		if m.Compat != nil {
			t.Errorf("model %q overrides compat; the inheritance case is not covered", m.Name)
		}
		resolved := models.ResolveCompat(dashscope.Compat, m.Compat)
		if resolved.ThinkingFormat != models.ThinkingFormatQwen {
			t.Errorf("model %q: thinking_format = %q, want qwen inherited from the provider",
				m.Name, resolved.ThinkingFormat)
		}
		if resolved.EnableThinking != models.EnableThinkingAlways {
			t.Errorf("model %q: enable_thinking = %q, want always inherited from the provider",
				m.Name, resolved.EnableThinking)
		}
	}
}

// Models with no compat block anywhere must still resolve, using the
// conservative defaults rather than failing.
func TestShippedSiliconFlowFallsBackToDefaults(t *testing.T) {
	spec := loadModelsSpec(t)
	siliconflow, ok := spec.Providers["siliconflow"]
	if !ok {
		t.Fatal("siliconflow provider missing from models.yaml")
	}

	resolved := models.ResolveCompat(siliconflow.Compat, nil)
	if resolved.ThinkingFormat != models.ThinkingFormatOpenAI {
		t.Errorf("thinking_format = %q, want the openai default", resolved.ThinkingFormat)
	}
	if resolved.MaxTokensField != "max_tokens" {
		t.Errorf("max_tokens_field = %q, want the max_tokens default", resolved.MaxTokensField)
	}
	if !resolved.SupportsForcedToolChoice {
		t.Error("forced tool choice should default to allowed")
	}
}

// A compat block carrying a value the Go side does not know must be rejected by
// the JSON schema, not silently ignored.
func TestCompatSchemaRejectsUnknownField(t *testing.T) {
	schemaDir, err := filepath.Abs(filepath.Join("..", "..", "..", "schema", "json"))
	if err != nil {
		t.Fatalf("resolve schema dir: %v", err)
	}
	t.Setenv("SCHEMA_DIR", schemaDir)

	_, err = config.NewLoader("config.yaml").LoadComponent(
		"testdata/unknown_compat_field.yaml")
	if err == nil {
		t.Fatal("expected the loader to reject an unknown compat key")
	}
}

// Guard the shipped schema itself: the compat block must be reachable from both
// provider and model_info, or operators can only set it at one level.
func TestCompatSchemaReachableFromBothLevels(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "schema", "json", "models.schema.json"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	defsKey := "$" + "defs"
	defs, _ := doc[defsKey].(map[string]any)
	if defs == nil {
		t.Fatalf("schema has no %s", defsKey)
	}
	if _, ok := defs["compat"]; !ok {
		t.Fatal("schema is missing the compat definition")
	}
	for _, level := range []string{"provider", "model_info"} {
		def, _ := defs[level].(map[string]any)
		props, _ := def["properties"].(map[string]any)
		if props == nil {
			t.Fatalf("schema %s definition has no properties", level)
		}
		if _, ok := props["compat"]; !ok {
			t.Errorf("schema %s does not accept compat", level)
		}
	}
}

// A compat key that the request path honours has to be declared in the
// schema as well. The provider and model_info definitions set
// additionalProperties:false, so a key that is missing from the schema is
// rejected at load time.
func TestCompatSchemaAcceptsTheAppliedFields(t *testing.T) {
	schemaDir, err := filepath.Abs(filepath.Join("..", "..", "..", "schema", "json"))
	if err != nil {
		t.Fatalf("resolve schema dir: %v", err)
	}
	t.Setenv("SCHEMA_DIR", schemaDir)

	if _, err := config.NewLoader("config.yaml").LoadComponent(
		"testdata/applied_compat_fields.yaml"); err != nil {
		t.Fatalf("the loader rejected a declared compat key: %v", err)
	}
}

// The agent schema sets additionalProperties:false, so reasoning_effort has to
// be declared there or a real agent config setting it fails to load. Its enum
// must stay in step with the vocabulary AgentSpec.Validate checks.
func TestAgentSchemaDeclaresReasoningEffortLevels(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "schema", "json", "agent.schema.json"))
	if err != nil {
		t.Fatalf("read agent schema: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse agent schema: %v", err)
	}
	properties, _ := doc["properties"].(map[string]any)
	spec, _ := properties["spec"].(map[string]any)
	specProperties, _ := spec["properties"].(map[string]any)
	effort, ok := specProperties["reasoning_effort"].(map[string]any)
	if !ok {
		t.Fatal("agent schema is missing spec.reasoning_effort")
	}
	enumRaw, _ := effort["enum"].([]any)
	got := make(map[string]bool, len(enumRaw))
	for _, value := range enumRaw {
		level, ok := value.(string)
		if !ok {
			t.Fatalf("reasoning_effort enum contains non-string %#v", value)
		}
		got[level] = true
	}
	want := map[string]bool{"": true}
	for _, level := range models.ReasoningEffortLevels {
		want[level] = true
	}
	if len(got) != len(want) {
		t.Fatalf("reasoning_effort enum = %v, want %v", enumRaw, models.ReasoningEffortLevels)
	}
	for level := range want {
		if !got[level] {
			t.Errorf("reasoning_effort enum is missing %q", level)
		}
	}
}

// The recommended MiniMax Token Plan configuration has to load through the
// real schema/loader and resolve as documented: provider-level openai format
// keeps sampling parameters, while the DeepSeek-Flash model-level override
// uses the deepseek switch.
func TestMiniMaxRecommendedConfigLoads(t *testing.T) {
	schemaDir, err := filepath.Abs(filepath.Join("..", "..", "..", "schema", "json"))
	if err != nil {
		t.Fatalf("resolve schema dir: %v", err)
	}
	t.Setenv("SCHEMA_DIR", schemaDir)

	loaded, err := config.NewLoader("config.yaml").LoadComponent("testdata/minimax_recommended.yaml")
	if err != nil {
		t.Fatalf("loader rejected the MiniMax recommended config: %v", err)
	}
	var spec models.ModelsSpec
	if err := loaded.Spec.Decode(&spec); err != nil {
		t.Fatalf("decode models spec: %v", err)
	}
	comp, err := models.NewModelsComponent(spec.DefaultModel, spec.DefaultEmbedding, spec.Providers)
	if err != nil {
		t.Fatalf("NewModelsComponent: %v", err)
	}
	if err := comp.Validate(); err != nil {
		t.Fatalf("MiniMax recommended config does not validate: %v", err)
	}

	provider, ok := spec.Providers["minimax"]
	if !ok || provider.Compat == nil {
		t.Fatal("minimax provider with compat block is missing")
	}
	var deepSeek *models.ModelInfo
	for i := range provider.Models {
		if provider.Models[i].Name == "DeepSeek-Flash" {
			deepSeek = &provider.Models[i]
			break
		}
	}
	if deepSeek == nil || deepSeek.Compat == nil {
		t.Fatal("DeepSeek-Flash model-level compat override is missing")
	}

	miniMaxResolved := models.ResolveCompat(provider.Compat, nil)
	if miniMaxResolved.ThinkingFormat != models.ThinkingFormatOpenAI {
		t.Errorf("MiniMax-M3.1-Flash thinking_format = %q, want openai", miniMaxResolved.ThinkingFormat)
	}
	if miniMaxResolved.DropsSamplingParamsWithReasoning() {
		t.Error("MiniMax-M3.1-Flash should keep sampling parameters with reasoning")
	}
	if miniMaxResolved.MaxTokensField != "max_tokens" {
		t.Errorf("MiniMax-M3.1-Flash max_tokens_field = %q, want max_tokens", miniMaxResolved.MaxTokensField)
	}

	deepSeekResolved := models.ResolveCompat(provider.Compat, deepSeek.Compat)
	if deepSeekResolved.ThinkingFormat != models.ThinkingFormatDeepSeek {
		t.Errorf("DeepSeek-Flash thinking_format = %q, want deepseek", deepSeekResolved.ThinkingFormat)
	}
	if deepSeekResolved.EnableThinking != models.EnableThinkingAlways {
		t.Errorf("DeepSeek-Flash enable_thinking = %q, want always", deepSeekResolved.EnableThinking)
	}
	if deepSeekResolved.MaxTokensField != "max_completion_tokens" {
		t.Errorf("DeepSeek-Flash max_tokens_field = %q, want max_completion_tokens", deepSeekResolved.MaxTokensField)
	}
	if deepSeekResolved.DropsSamplingParamsWithReasoning() {
		t.Error("DeepSeek-Flash should inherit keep_sampling_params_with_reasoning and keep sampling parameters")
	}
}
