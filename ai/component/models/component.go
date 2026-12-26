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
	"dubbo-admin-ai/providerusage"
	"dubbo-admin-ai/runtime"
	"fmt"
	"os"
	"strings"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/core/api"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/compat_oai"
	"github.com/firebase/genkit/go/plugins/pinecone"
	"github.com/openai/openai-go/option"
)

type ModelsComponent struct {
	instanceName     string
	defaultModel     string
	defaultEmbedding string
	providers        map[string]ProviderConfig
	// compatByModel holds the fully resolved compatibility settings for every
	// configured model, keyed by "<provider>/<name>" — the same spelling
	// default_model uses. Populated during Init.
	compatByModel map[string]ResolvedCompat
}

// NewModelsComponent creates a Models component instance
func NewModelsComponent(
	defaultModel string,
	defaultEmbedding string,
	providers map[string]ProviderConfig,
) (runtime.Component, error) {
	component := &ModelsComponent{
		defaultModel:     defaultModel,
		defaultEmbedding: defaultEmbedding,
		providers:        providers,
	}
	// The lookup table depends on the configuration alone, so it is built
	// here rather than waiting for the initialization: the table is what the
	// agent reads, and it has to be there before the agent starts.
	component.buildCompatIndex()
	return component, nil
}

func (m *ModelsComponent) Name() string {
	if m.instanceName != "" {
		return m.instanceName
	}
	return "models"
}

func (m *ModelsComponent) SetName(name string) {
	m.instanceName = name
}

func (m *ModelsComponent) Validate() error {
	if m.defaultModel == "" {
		return fmt.Errorf("default_model is required")
	}
	if m.defaultEmbedding == "" {
		return fmt.Errorf("default_embedding is required")
	}
	if len(m.providers) == 0 {
		return fmt.Errorf("at least one provider must be configured")
	}
	for name, provider := range m.providers {
		if provider.BaseURL == "" {
			return fmt.Errorf("provider %s base_url is required", name)
		}
		// Reject cross-field compat mistakes here rather than letting them
		// surface as an unexplained 400 in the middle of a conversation
		// (see docs/ai-provider-compat.md#startup-validation).
		if provider.Compat != nil {
			if err := provider.Compat.Validate(name); err != nil {
				return err
			}
		}
		// The rules that relate two fields are decided on the merged view, so
		// every model is checked against the provider block it inherits from.
		// A provider without models of its own is checked on its own, because
		// its own block is what its models would resolve to.
		if len(provider.Models) == 0 {
			if err := ResolveCompat(provider.Compat, nil).Validate(name); err != nil {
				return err
			}
			continue
		}
		for _, model := range provider.Models {
			modelName := fmt.Sprintf("%s/%s", name, model.Name)
			if model.Compat != nil {
				if err := model.Compat.Validate(modelName); err != nil {
					return err
				}
			}
			if err := ResolveCompat(provider.Compat, model.Compat).Validate(modelName); err != nil {
				return err
			}
		}
	}
	return nil
}

// CompatFor returns the resolved compatibility settings for a model spelled
// "<provider>/<name>", matching the default_model format. Models with no
// config entry fall back to their provider's settings, and then to the
// conservative defaults, so callers never have to handle a missing entry.
//
// The lookup is keyed by the name the model is registered under, which is the
// key rather than the display name — the two differ for several models (for
// example qwen3-coder is registered as qwen3-coder-plus) and the agent refers
// to a model by the name it is registered under. The display name is kept as
// an alias, so both spellings find the same settings.
func (m *ModelsComponent) CompatFor(modelName string) ResolvedCompat {
	if resolved, ok := m.compatByModel[modelName]; ok {
		return resolved
	}
	providerName, _, found := strings.Cut(modelName, "/")
	if !found {
		return ResolveCompat(nil, nil)
	}
	if provider, ok := m.providers[providerName]; ok {
		return ResolveCompat(provider.Compat, nil)
	}
	return ResolveCompat(nil, nil)
}

// buildCompatIndex fills the lookup table the agent uses to find the
// compatibility settings of a model.
//
// The table is keyed by the name the model is registered under, which is the
// key rather than the display name: the two differ for several models (for
// example qwen3-coder is registered as qwen3-coder-plus) and the agent refers
// to a model by the name it is registered under. Keying by the display name
// made every model-level override unreachable, because the lookup never hit.
//
// The display name is kept as an alias, so both spellings find the same
// settings.
func (m *ModelsComponent) buildCompatIndex() {
	m.compatByModel = make(map[string]ResolvedCompat, len(m.providers))
	for providerName, cfg := range m.providers {
		// The registered names come first, so that they always win over an
		// alias a different model might claim.
		for _, modelCfg := range cfg.Models {
			m.compatByModel[fmt.Sprintf("%s/%s", providerName, modelCfg.Key)] =
				ResolveCompat(cfg.Compat, modelCfg.Compat)
		}
		for _, modelCfg := range cfg.Models {
			if modelCfg.Name == "" || modelCfg.Name == modelCfg.Key {
				continue
			}
			alias := fmt.Sprintf("%s/%s", providerName, modelCfg.Name)
			if _, taken := m.compatByModel[alias]; taken {
				continue
			}
			m.compatByModel[alias] = ResolveCompat(cfg.Compat, modelCfg.Compat)
		}
	}
}

func (m *ModelsComponent) Init(rt *runtime.Runtime) error {
	var plugins []api.Plugin

	// Resolve compatibility settings up front so the agent can look them up by
	// model name without re-reading the config on every model call.
	m.buildCompatIndex()

	for providerName, cfg := range m.providers {
		if cfg.APIKey == "" {
			continue
		}
		plugin := createModelPlugin(providerName, cfg)

		if plugin != nil {
			plugins = append(plugins, plugin)
		}
	}

	// TODO: Because genkit.Init can only be called once, if the user has configured the other plugins, it must be added here. Consider refactoring to be more flexible in the future.
	if key := os.Getenv("PINECONE_API_KEY"); key != "" {
		plugins = append(plugins, &pinecone.Pinecone{APIKey: key})
	}

	ctx := rt.GetContext()
	genkitRegistry := genkit.Init(ctx,
		genkit.WithPlugins(plugins...),
		genkit.WithDefaultModel(m.defaultModel),
	)

	registry := rt.GetGenkitRegistry()
	if registry == nil {
		rt.SetGenkitRegistry(genkitRegistry)
		registry = genkitRegistry
	} else {
		rt.GetLogger().Warn("Genkit registry already set, skipping initialization")
	}

	totalModels := 0
	totalEmbedders := 0
	registeredModels := make([]map[string]any, 0)
	registeredEmbedders := make([]map[string]any, 0)

	for _, plugin := range plugins {
		if oaiCompat, ok := plugin.(*compat_oai.OpenAICompatible); ok {
			providerName := oaiCompat.Provider
			providerCfg, exists := m.providers[providerName]
			if !exists {
				continue
			}
			// Register all models
			for _, modelCfg := range providerCfg.Models {
				registerModel(registry, oaiCompat, providerName, modelCfg)
				totalModels++
				registeredModels = append(registeredModels, map[string]any{
					"provider": providerName,
					"name":     modelCfg.Name,
					"key":      modelCfg.Key,
					"type":     modelCfg.Type,
				})
			}
			// Register all embedding models
			for _, embedderCfg := range providerCfg.Embedders {
				registerEmbedder(registry, oaiCompat, providerName, embedderCfg)
				totalEmbedders++
				registeredEmbedders = append(registeredEmbedders, map[string]any{
					"provider":   providerName,
					"name":       embedderCfg.Name,
					"key":        embedderCfg.Key,
					"type":       embedderCfg.Type,
					"dimensions": embedderCfg.Dimensions,
				})
			}
		}
	}

	rt.GetLogger().Info("Models component initialized",
		"default_model", m.defaultModel,
		"default_embedding", m.defaultEmbedding,
		"providers", len(m.providers),
		"total_models", totalModels,
		"total_embedders", totalEmbedders)

	rt.GetLogger().Debug("Models registration detail",
		"default_model", m.defaultModel,
		"default_embedding", m.defaultEmbedding,
		"models", registeredModels,
		"embedders", registeredEmbedders)

	return nil
}

func hasPineconePlugin(plugins []api.Plugin) bool {
	for _, plugin := range plugins {
		if _, ok := plugin.(*pinecone.Pinecone); ok {
			return true
		}
	}
	return false
}

func filterNilPlugins(plugins []api.Plugin) []api.Plugin {
	out := make([]api.Plugin, 0, len(plugins))
	for _, plugin := range plugins {
		if plugin == nil {
			continue
		}
		out = append(out, plugin)
	}
	return out
}

func (m *ModelsComponent) Start() error {
	return nil
}

func (m *ModelsComponent) Stop() error {
	return nil
}

func registerModel(g *genkit.Genkit, oaiCompat *compat_oai.OpenAICompatible, providerName string, cfg ModelInfo) {
	var supports *ai.ModelSupports
	switch cfg.Type {
	case "chat":
		supports = &compat_oai.BasicText
	case "multimodal":
		supports = &compat_oai.Multimodal
	case "code":
		supports = &compat_oai.BasicText
	default:
		supports = &compat_oai.BasicText
	}

	model := oaiCompat.DefineModel(providerName, cfg.Key, ai.ModelOptions{
		Label:    cfg.Name,
		Supports: supports,
		Versions: []string{cfg.Key},
	})
	genkit.RegisterAction(g, model)
}

func registerEmbedder(g *genkit.Genkit, oaiCompat *compat_oai.OpenAICompatible, providerName string, cfg EmbedderInfo) {
	var inputTypes []string
	embedderType := cfg.Type
	if embedderType == "" {
		embedderType = "text"
	}

	switch embedderType {
	case "text":
		inputTypes = []string{"text"}
	case "image":
		inputTypes = []string{"image", "text"}
	case "audio":
		inputTypes = []string{"audio"}
	case "multimodal":
		inputTypes = []string{"text", "image", "audio"}
	default:
		inputTypes = []string{"text"}
	}

	embedder := oaiCompat.DefineEmbedder(providerName, cfg.Key, &ai.EmbedderOptions{
		Label:      cfg.Name,
		Supports:   &ai.EmbedderSupports{Input: inputTypes},
		Dimensions: cfg.Dimensions,
	})
	genkit.RegisterAction(g, embedder)
}

// createModelPlugin creates a single provider plugin
func createModelPlugin(providerName string, cfg ProviderConfig) api.Plugin {
	// Gemini requires special handling (not currently supported)
	if providerName == "gemini" {
		return nil
	}

	// Check API Key
	if cfg.APIKey == "" {
		return nil
	}

	// Use OpenAICompatible directly
	return &compat_oai.OpenAICompatible{
		Provider: providerName,
		Opts: []option.RequestOption{
			option.WithMiddleware(providerusage.Middleware),
			option.WithAPIKey(cfg.APIKey),
			option.WithBaseURL(cfg.BaseURL),
		},
	}
}
