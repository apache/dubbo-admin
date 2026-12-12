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
	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/providerusage"
	"dubbo-admin-ai/runtime"
	"fmt"
	"os"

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
	// reasoningPolicy is the capture_reasoning policy resolved from the hooks
	// component at initialization. The model wrapper only adds a reasoning
	// part to a response when the policy keeps it.
	reasoningPolicy string
}

// NewModelsComponent creates a Models component instance
func NewModelsComponent(
	defaultModel string,
	defaultEmbedding string,
	providers map[string]ProviderConfig,
) (runtime.Component, error) {
	return &ModelsComponent{
		defaultModel:     defaultModel,
		defaultEmbedding: defaultEmbedding,
		providers:        providers,
	}, nil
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
	}
	return nil
}

func (m *ModelsComponent) Init(rt *runtime.Runtime) error {
	// Resolve the reasoning policy before any model is registered: the wrapper
	// that is put into the registry carries the decision for every call.
	m.reasoningPolicy = resolveReasoningPolicy(rt)
	var plugins []api.Plugin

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
				registerModel(registry, oaiCompat, providerName, modelCfg, m.reasoningPolicy)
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
		"capture_reasoning", m.reasoningPolicy,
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

// reasoningCaptureProvider is implemented by the hooks component, which owns
// the capture_reasoning policy. The models component resolves the policy
// through the runtime instead of being wired directly to a hooks instance, so
// a runtime without the component fails closed to CaptureNone.
type reasoningCaptureProvider interface {
	ReasoningPolicy() string
}

// resolveReasoningPolicy reads the reasoning capture policy from the hooks
// component explicitly, through the runtime registry. There is no
// package-level switch: the policy is a configuration of the hooks component
// and the models component asks that component for it.
//
// The hooks component initializes before the models component (see
// registerFactorys in main.go), so its manager already holds the tracing
// registration. A runtime without a hooks component - or a hooks component
// with tracing disabled - yields CaptureNone: unless a tracing policy asks to
// keep reasoning, the part is never injected into a model response.
//
// When several hooks instances are registered, the widest policy wins, which
// is the same rule Manager.ReasoningPolicy applies inside one instance.
func resolveReasoningPolicy(rt *runtime.Runtime) string {
	components, err := rt.GetComponentByType("hooks")
	if err != nil {
		return hooks.CaptureNone
	}
	policy := hooks.CaptureNone
	for _, component := range components {
		provider, ok := component.(reasoningCaptureProvider)
		if !ok {
			continue
		}
		switch provider.ReasoningPolicy() {
		case hooks.CaptureFull:
			return hooks.CaptureFull
		case hooks.CaptureTruncated:
			policy = hooks.CaptureTruncated
		}
	}
	return policy
}

func registerModel(g *genkit.Genkit, oaiCompat *compat_oai.OpenAICompatible, providerName string, cfg ModelInfo, reasoningPolicy string) {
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

	opts := ai.ModelOptions{
		Label:    cfg.Name,
		Supports: supports,
		Versions: []string{cfg.Key},
	}
	model := oaiCompat.DefineModel(providerName, cfg.Key, opts)
	// The wrapper adds the reasoning content of a response to the message, so
	// that the capture policy has a reasoning part to act on. The policy is
	// bound here: with capture_reasoning none the wrapper never injects the
	// part, so consumers other than the tracing exporter cannot see it. The
	// wrapper carries the options of the model it wraps, so that the
	// registered model keeps the capabilities the adapter declared for it.
	genkit.RegisterAction(g, reasoningModel{inner: model, opts: opts, captureReasoning: reasoningPolicy})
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
			// The reasoning content of a response is read from the response
			// body, because the adapter does not map it onto a reasoning part.
			option.WithMiddleware(captureReasoningMiddleware),
		},
	}
}
