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
	"fmt"

	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/models"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/runtime"
	conversationstore "dubbo-admin-ai/store"
)

// AgentComponent is the runtime.Component wrapper around a ReActAgent: it holds
// the agent's YAML-sourced configuration and, on Init, resolves dependencies
// (tools) and constructs the underlying ReActAgent.
type AgentComponent struct {
	instanceName string
	Agent        *ReActAgent
	spec         AgentSpec
}

// NewAgentComponent builds an unstarted AgentComponent from a decoded spec. The
// ReActAgent itself is created later, in Init.
func NewAgentComponent(spec AgentSpec) (runtime.Component, error) {
	spec.ApplyDefaults()
	return &AgentComponent{spec: spec}, nil
}

// Name returns the component's instance name, or "agent" if none was set.
func (a *AgentComponent) Name() string {
	if a.instanceName != "" {
		return a.instanceName
	}
	return "agent"
}

// SetName sets the component's instance name.
func (a *AgentComponent) SetName(name string) {
	a.instanceName = name
}

// Validate checks the component's configuration without side effects.
func (a *AgentComponent) Validate() error {
	return a.spec.Validate()
}

// Init resolves the tools dependency from the runtime and constructs the
// underlying ReActAgent, wiring tool references and per-tool timeouts.
func (a *AgentComponent) Init(rt *runtime.Runtime) error {
	memoryComp, err := rt.GetComponent("memory")
	if err != nil {
		return fmt.Errorf("memory component not found: %w", err)
	}
	memoryComponent, ok := memoryComp.(*memory.MemoryComponent)
	if !ok {
		return fmt.Errorf("invalid memory component type")
	}
	conversationStore, err := memoryComponent.GetStore()
	if err != nil {
		return fmt.Errorf("failed to get conversation store: %w", err)
	}
	messageStore, ok := conversationStore.(conversationstore.MessageStore)
	if !ok {
		return fmt.Errorf("conversation store does not implement MessageStore")
	}

	toolsComp, err := rt.GetComponent("tools")
	if err != nil {
		return fmt.Errorf("tools component not found: %w", err)
	}
	tools, ok := toolsComp.(*tools.ToolsComponent)
	if !ok {
		return fmt.Errorf("invalid tools component type")
	}
	toolRefs := tools.GetToolRefs()
	toolTimeouts := newToolTimeoutResolver(defaultToolTimeoutSeconds, a.spec.ToolTimeouts)
	var hookManager *hooks.Manager
	if hooksComp, hooksErr := rt.GetComponent("hooks"); hooksErr == nil {
		component, ok := hooksComp.(*hooks.Component)
		if !ok {
			return fmt.Errorf("invalid hooks component type")
		}
		// Keep the stable Manager pointer even when no built-in hooks are active.
		// Its empty fast path is allocation-free, and later custom registrations
		// become visible to the already initialized Agent.
		hookManager = component.GetManager()
	}
	// Resolve the model's endpoint quirks so every call in the loop spells the
	// request the way that endpoint expects.
	//
	// A missing models component is an error rather than a silent fallback to
	// the conservative defaults. The quirks decide how the request is spelled,
	// and a request spelled the wrong way is refused by the endpoint in the
	// middle of a conversation, long after startup — which is exactly the
	// failure this component exists to prevent. The memory and tools
	// dependencies are required for the same reason.
	modelsComp, err := rt.GetComponent("models")
	if err != nil {
		return fmt.Errorf("models component not found: %w", err)
	}
	mc, ok := modelsComp.(*models.ModelsComponent)
	if !ok {
		return fmt.Errorf("invalid models component type")
	}
	compat := mc.CompatFor(a.spec.Model)
	if a.spec.ReasoningEffort != "" && !compat.CarriesReasoningEffort() {
		// The endpoint receives a switch to turn reasoning on and nothing
		// more, so the configured level never reaches it and the endpoint
		// picks its own budget. Saying so at startup is better than leaving
		// the operator to read the request log and wonder.
		rt.GetLogger().Warn("The reasoning effort level is not carried by this endpoint; only the thinking switch is sent",
			"model", a.spec.Model, "thinking_format", string(compat.ThinkingFormat))
	}
	if a.spec.ReasoningEffort != "" && compat.DropsSamplingParamsWithReasoning() {
		// The resolved compat drops temperature/top_p next to a reasoning
		// effort: either the format's default, or an explicit
		// keep_sampling_params_with_reasoning=false. Say so at startup rather
		// than letting the operator believe the configured values took effect.
		rt.GetLogger().Warn("Temperature and top_p are dropped alongside a reasoning effort for this model; set compat.keep_sampling_params_with_reasoning=true if the endpoint accepts both",
			"model", a.spec.Model, "thinking_format", string(compat.ThinkingFormat))
	}

	reactAgent, err := NewReActAgentWithStore(rt.GetGenkitRegistry(), messageStore, &a.spec, toolTimeouts, hookManager, toolRefs, compat)
	if err != nil {
		return fmt.Errorf("failed to create ReAct agent: %w", err)
	}
	// The main loop and a separately configured summary model can point at
	// different endpoints, so each request resolves the profile of its model.
	reactAgent.SetCompatResolver(mc.CompatFor)

	a.Agent = reactAgent

	rt.GetLogger().Info("Agent component initialized",
		"agent_type", a.spec.AgentType,
		"model", a.spec.Model,
		"max_iterations", a.spec.MaxIterations)

	return nil
}

// Start is a no-op: the agent has no background work to launch.
func (a *AgentComponent) Start() error {
	return nil
}

// Stop drains active interactions before the hooks component shuts down.
func (a *AgentComponent) Stop() error {
	if a.Agent != nil {
		a.Agent.Stop()
	}
	return nil
}
