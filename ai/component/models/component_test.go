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

package models

import (
	"testing"
)

func newTestComponent(t *testing.T, providers map[string]ProviderConfig) *ModelsComponent {
	t.Helper()
	component, err := NewModelsComponent("prov/model", "prov/embed", providers)
	if err != nil {
		t.Fatalf("NewModelsComponent() error: %v", err)
	}
	comp, ok := component.(*ModelsComponent)
	if !ok {
		t.Fatalf("NewModelsComponent() returned %T, want *ModelsComponent", component)
	}
	return comp
}

// A model whose registered key differs from its display name must still find
// its own compatibility settings.
//
// The agent refers to a model by the name it is registered under, so a table
// keyed by the display name made every model-level override unreachable and
// the model silently fell back to the provider-level settings.
func TestCompatFor_FindsModelLevelSettingsUnderTheRegisteredKey(t *testing.T) {
	comp := newTestComponent(t, map[string]ProviderConfig{
		"prov": {
			APIKey:  "x",
			BaseURL: "http://example.invalid",
			Compat:  &Compat{ThinkingFormat: ThinkingFormatQwen},
			Models: []ModelInfo{{
				Name:   "coder",
				Key:    "coder-plus",
				Type:   "chat",
				Compat: &Compat{ThinkingFormat: ThinkingFormatOpenAI},
			}},
		},
	})
	comp.buildCompatIndex()

	resolved := comp.CompatFor("prov/coder-plus")
	if resolved.ThinkingFormat != ThinkingFormatOpenAI {
		t.Errorf("thinking_format = %q, want the model-level openai override", resolved.ThinkingFormat)
	}

	// The display name stays usable as an alias for the same settings.
	aliased := comp.CompatFor("prov/coder")
	if aliased.ThinkingFormat != ThinkingFormatOpenAI {
		t.Errorf("alias thinking_format = %q, want the model-level openai override", aliased.ThinkingFormat)
	}
}

// A model with no compat block of its own inherits the provider settings
// under the registered key as well.
func TestCompatFor_InheritsProviderSettingsUnderTheRegisteredKey(t *testing.T) {
	comp := newTestComponent(t, map[string]ProviderConfig{
		"prov": {
			APIKey:  "x",
			BaseURL: "http://example.invalid",
			Compat:  &Compat{ThinkingFormat: ThinkingFormatQwen},
			Models: []ModelInfo{{
				Name: "coder",
				Key:  "coder-plus",
				Type: "chat",
			}},
		},
	})
	comp.buildCompatIndex()

	resolved := comp.CompatFor("prov/coder-plus")
	if resolved.ThinkingFormat != ThinkingFormatQwen {
		t.Errorf("thinking_format = %q, want the provider-level qwen", resolved.ThinkingFormat)
	}
}

// A model name that is also the key of another model must not shadow it: the
// registered name always wins over an alias.
func TestCompatFor_RegisteredNameWinsOverAnAlias(t *testing.T) {
	comp := newTestComponent(t, map[string]ProviderConfig{
		"prov": {
			APIKey:  "x",
			BaseURL: "http://example.invalid",
			Models: []ModelInfo{
				{
					Name:   "shared",
					Key:    "first-plus",
					Type:   "chat",
					Compat: &Compat{ThinkingFormat: ThinkingFormatQwen},
				},
				{
					Name:   "other",
					Key:    "shared",
					Type:   "chat",
					Compat: &Compat{ThinkingFormat: ThinkingFormatOpenAI},
				},
			},
		},
	})
	comp.buildCompatIndex()

	resolved := comp.CompatFor("prov/shared")
	if resolved.ThinkingFormat != ThinkingFormatOpenAI {
		t.Errorf("thinking_format = %q, want the registered model's openai", resolved.ThinkingFormat)
	}
}
