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
	"strings"

	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/skill"
	"dubbo-admin-ai/component/tools"
	"dubbo-admin-ai/runtime"
	conversationstore "dubbo-admin-ai/store"

	"github.com/firebase/genkit/go/ai"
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
	// The skill component is optional. When it is present, its rules are
	// assembled per request from the live catalog; the request compiler gates
	// them on the final tool set after allowed_tools and scope filters. The
	// registry check below still warns early about missing internal tools.
	var skillRules string
	var skillRulesProvider func() string
	if skillComp, skillErr := rt.GetComponent("skill"); skillErr == nil {
		component, ok := skillComp.(*skill.Component)
		if !ok {
			return fmt.Errorf("invalid skill component type")
		}
		if rules := component.GetSkillRules(); rules != "" {
			if missing := missingSkillTools(toolRefs); len(missing) > 0 {
				rt.GetLogger().Warn("Skill component is enabled but its tools are not registered; omitting the skill rules from the act prompt",
					"missing_tools", strings.Join(missing, ", "),
					"hint", "the skill tools are internal tools; enable tools.spec.enable_internal_tools")
			} else {
				skillRules = rules
				skillRulesProvider = component.GetSkillRules
			}
		}
	}
	reactAgent, err := NewReActAgentWithStore(rt.GetGenkitRegistry(), messageStore, &a.spec, toolTimeouts, hookManager, toolRefs, skillRules)
	if err != nil {
		return fmt.Errorf("failed to create ReAct agent: %w", err)
	}
	reactAgent.skillRulesProvider = skillRulesProvider

	a.Agent = reactAgent

	rt.GetLogger().Info("Agent component initialized",
		"agent_type", a.spec.AgentType,
		"model", a.spec.Model,
		"max_iterations", a.spec.MaxIterations)

	return nil
}

// missingSkillTools returns the skill-mechanism tools that are absent from
// toolRefs. The static skill rules name all three, so they are only injected
// when all three can be called.
func missingSkillTools(toolRefs []ai.ToolRef) []string {
	available := make(map[string]struct{}, len(toolRefs))
	for _, ref := range toolRefs {
		if ref != nil {
			available[ref.Name()] = struct{}{}
		}
	}
	var missing []string
	for _, name := range skill.ToolNames() {
		if _, ok := available[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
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
