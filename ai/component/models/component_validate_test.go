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
	"strings"
	"testing"
)

// The cross-field rules can only be decided on the merged view of a provider
// block and a model block. A provider that asks for the chat-template format
// without naming the key, together with a model that names it, is a complete
// and legal configuration — the provider-level check used to reject it.
func TestValidate_AcceptsAKeySuppliedByTheModelLevel(t *testing.T) {
	comp := newTestComponent(t, map[string]ProviderConfig{
		"prov": {
			APIKey:  "x",
			BaseURL: "http://example.invalid",
			Compat:  &Compat{ThinkingFormat: ThinkingFormatChatTemplate},
			Models: []ModelInfo{{
				Name:   "chat",
				Key:    "chat-plus",
				Type:   "chat",
				Compat: &Compat{ChatTemplateKey: "enable_thinking"},
			}},
		},
	})

	if err := comp.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
}

// A combination that is only illegal once merged has to be rejected. Neither
// level is illegal on its own: the provider names the key of the
// chat-template format, and the model moves the format away from it, so the
// key ends up on a format that has no use for it.
func TestValidate_RejectsAnIllegalCombinationAcrossLevels(t *testing.T) {
	comp := newTestComponent(t, map[string]ProviderConfig{
		"prov": {
			APIKey:  "x",
			BaseURL: "http://example.invalid",
			Compat: &Compat{
				ThinkingFormat:  ThinkingFormatChatTemplate,
				ChatTemplateKey: "enable_thinking",
			},
			Models: []ModelInfo{{
				Name:   "chat",
				Key:    "chat-plus",
				Type:   "chat",
				Compat: &Compat{ThinkingFormat: ThinkingFormatOpenAI},
			}},
		},
	})

	err := comp.Validate()
	if err == nil {
		t.Fatal("Validate() accepted a merged configuration that pairs a chat_template_key with a format that does not use it")
	}
	if !strings.Contains(err.Error(), "chat_template_key only applies to") {
		t.Errorf("Validate() error = %v, want it to mention chat_template_key", err)
	}
}

// The qwen-chat-template format writes both the thinking switch and
// preserve_thinking into chat_template_kwargs. Naming preserve_thinking as the
// switch key would make the preserve value overwrite the switch, whether the
// collision is configured on the provider or supplied by a model that inherits
// the format.
func TestValidate_RejectsPreserveThinkingKeyCollision(t *testing.T) {
	tests := []struct {
		name     string
		provider *Compat
		model    *Compat
	}{
		{
			name: "provider configures the colliding key",
			provider: &Compat{
				ThinkingFormat:  ThinkingFormatQwenChatTemplate,
				ChatTemplateKey: "preserve_thinking",
			},
		},
		{
			name:     "model configures the colliding key and inherits the format",
			provider: &Compat{ThinkingFormat: ThinkingFormatQwenChatTemplate},
			model:    &Compat{ChatTemplateKey: "preserve_thinking"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			comp := newTestComponent(t, map[string]ProviderConfig{
				"prov": {
					APIKey:  "x",
					BaseURL: "http://example.invalid",
					Compat:  tc.provider,
					Models: []ModelInfo{{
						Name:   "chat",
						Key:    "chat-plus",
						Type:   "chat",
						Compat: tc.model,
					}},
				},
			})

			err := comp.Validate()
			if err == nil {
				t.Fatal("Validate() accepted qwen-chat-template with preserve_thinking as the switch key")
			}
			if !strings.Contains(err.Error(), `collides with "preserve_thinking"`) {
				t.Errorf("Validate() error = %v, want it to mention the preserve_thinking collision", err)
			}
		})
	}
}

// A provider with no models of its own is still validated on its own.
func TestValidate_RejectsAnIncompleteProviderWithoutModels(t *testing.T) {
	comp := newTestComponent(t, map[string]ProviderConfig{
		"prov": {
			APIKey:  "x",
			BaseURL: "http://example.invalid",
			Compat:  &Compat{ThinkingFormat: ThinkingFormatChatTemplate},
		},
	})

	err := comp.Validate()
	if err == nil {
		t.Fatal("Validate() accepted a chat-template provider without a key")
	}
	if !strings.Contains(err.Error(), "chat_template_key") {
		t.Errorf("Validate() error = %v, want it to mention chat_template_key", err)
	}
}
