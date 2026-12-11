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

	"dubbo-admin-ai/component/memory/summary"
	"dubbo-admin-ai/component/models"
)

// AgentTypeReAct is the agent_type discriminator for the ReAct strategy.
const AgentTypeReAct = "react"

// defaultToolTimeoutSeconds is the tool execution timeout used for any tool
// without an explicit tool_timeouts override. It is intentionally not
// configurable — override individual tools via tool_timeouts instead.
const defaultToolTimeoutSeconds = 30

const defaultContextWindowTurns = 10

// AgentSpec is the YAML-decoded configuration for a ReAct agent component.
//
// A ReAct agent runs a single reason-and-act loop: one model call per iteration
// reasons about the request and either calls tools (whose results feed the next
// iteration) or answers directly. The model settings below configure that one
// call, so the config is flat — there is no multi-stage pipeline to describe.
type AgentSpec struct {
	ExplicitMemory       MemoryConfig      `yaml:"explicit_memory"`
	ConversationSummary  summary.Config    `yaml:"conversation_summary"`
	ContextCompilerMode  string            `yaml:"context_compiler_mode"`
	ContextTokens        int               `yaml:"context_tokens"`
	SafetyMargin         int               `yaml:"context_safety_margin"`
	MaxContextBytes      int               `yaml:"max_context_bytes"`
	MaxCollectBytes      int               `yaml:"max_collect_bytes"`
	TemplateID           string            `yaml:"template_id"`
	TemplateVersion      string            `yaml:"template_version"`
	TemplateVariables    map[string]string `yaml:"template_variables,omitempty"`
	TemplateArchiveFiles []string          `yaml:"template_archive_files,omitempty"`
	AllowedTools         []string          `yaml:"allowed_tools,omitempty"`
	ToolRequiredScopes   map[string]string `yaml:"tool_required_scopes,omitempty"`
	AgentType            string            `yaml:"agent_type"`
	Model                string            `yaml:"model"`
	PromptBasePath       string            `yaml:"prompt_base_path"`
	PromptFile           string            `yaml:"prompt_file"`
	// MaxIterations bounds the reason-act loop. The last iteration always forces a
	// tool-less answer, so the effective number of tool rounds is
	// MaxIterations - 1; a value of 1 means "answer directly, never call tools".
	MaxIterations      int            `yaml:"max_iterations"`
	ChannelBufferSize  int            `yaml:"channel_buffer_size"`
	ContextWindowTurns int            `yaml:"context_window_turns"`
	ToolTimeouts       map[string]int `yaml:"tool_timeouts,omitempty"` // per-tool timeout overrides (seconds), keyed by tool name; defaults to defaultToolTimeoutSeconds
	Temperature        float64        `yaml:"temperature"`
	TopP               float64        `yaml:"top_p,omitempty"` // 0 means "unset" — the provider default is used
	MaxTokens          int            `yaml:"max_tokens"`
	Timeout            int            `yaml:"timeout"` // per model-call timeout (seconds)

	// ReasoningEffort requests extended thinking. Empty means off. The value
	// is an abstract level, not an endpoint's own vocabulary: each provider
	// spells it differently (reasoning_effort, thinking.type, enable_thinking,
	// reasoning.effort) and the endpoint's spelling is chosen by the model's
	// compat block, not here.
	//
	// Only the spelling of the level is checked at startup. Which levels an
	// endpoint accepts is a property of that endpoint, so check it before
	// setting the value — and check that the endpoint accepts it
	// non-streamed, because some only support it in streaming mode.
	//
	// Note that the level only survives on the formats that carry one: a
	// provider whose switch is a plain boolean receives "thinking on" and
	// nothing more.
	ReasoningEffort string `yaml:"reasoning_effort,omitempty"`
}

// ApplyDefaults fills values that are optional when AgentSpec is constructed
// directly in Go. Schema-loaded configurations already receive these defaults.
func (c *AgentSpec) ApplyDefaults() {
	c.ExplicitMemory.Defaults()
	c.ConversationSummary.Defaults()
	if c.ContextCompilerMode == "" {
		c.ContextCompilerMode = "enabled"
	}
	if c.ContextTokens == 0 {
		c.ContextTokens = 32768
	}
	if c.SafetyMargin == 0 {
		c.SafetyMargin = 1024
	}
	if c.MaxContextBytes == 0 {
		c.MaxContextBytes = 8 << 20
	}
	if c.MaxCollectBytes == 0 {
		c.MaxCollectBytes = 8 << 20
	}
	if c.TemplateID == "" {
		c.TemplateID = "react"
	}
	if c.TemplateVersion == "" {
		c.TemplateVersion = "1"
	}
	if c.ContextWindowTurns == 0 {
		c.ContextWindowTurns = defaultContextWindowTurns
	}
}

// Validate validates the configuration.
func (c *AgentSpec) Validate() error {
	if err := c.ExplicitMemory.Validate(); err != nil {
		return err
	}
	summaryConfig := c.ConversationSummary
	summaryConfig.Defaults()
	if err := summaryConfig.Validate(); err != nil {
		return fmt.Errorf("invalid conversation_summary: %w", err)
	}
	if c.ContextCompilerMode != "" && c.ContextCompilerMode != "enabled" && c.ContextCompilerMode != "minimal" {
		return fmt.Errorf("context_compiler_mode must be enabled or minimal")
	}
	if c.ContextTokens < 0 || c.SafetyMargin < 0 || c.MaxContextBytes < 0 || c.MaxCollectBytes < 0 {
		return fmt.Errorf("context budgets must not be negative")
	}
	if c.ContextTokens > 0 && c.ContextTokens <= c.MaxTokens+c.SafetyMargin {
		return fmt.Errorf("context_tokens must exceed output reserve and safety margin")
	}
	if summaryConfig.Enabled {
		contextTokens := summaryConfig.ContextTokens
		if contextTokens == 0 {
			contextTokens = c.ContextTokens
		}
		if contextTokens > 0 && contextTokens <= summaryConfig.OutputTokens+c.SafetyMargin {
			return fmt.Errorf("invalid conversation_summary: context_tokens must exceed output reserve and safety margin")
		}
	}
	if c.AgentType == "" {
		return fmt.Errorf("agent_type is required")
	}
	if c.Model == "" {
		return fmt.Errorf("model is required")
	}
	if c.PromptBasePath == "" {
		return fmt.Errorf("prompt_base_path is required")
	}
	if c.PromptFile == "" {
		return fmt.Errorf("prompt_file is required")
	}
	if c.MaxIterations <= 0 {
		return fmt.Errorf("max_iterations must be greater than 0")
	}
	if c.ChannelBufferSize <= 0 {
		return fmt.Errorf("channel_buffer_size must be greater than 0")
	}
	if c.ContextWindowTurns < 0 {
		return fmt.Errorf("context_window_turns must not be negative")
	}
	for name, t := range c.ToolTimeouts {
		if t <= 0 {
			return fmt.Errorf("tool_timeouts[%q] must be greater than 0", name)
		}
	}
	if c.ReasoningEffort != "" {
		known := false
		for _, level := range models.ReasoningEffortLevels {
			if c.ReasoningEffort == level {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("reasoning_effort must be one of %v or empty to disable, got %q",
				models.ReasoningEffortLevels, c.ReasoningEffort)
		}
	}
	// temperature 0 is a valid (deterministic) setting, so the lower bound is
	// inclusive; only reject negatives and values above the provider ceiling.
	if c.Temperature < 0 || c.Temperature > 2.0 {
		return fmt.Errorf("temperature must be in [0, 2.0]")
	}
	// top_p is optional: 0 means "unset" (provider default). Reject only
	// negatives and values above 1.0.
	if c.TopP < 0 || c.TopP > 1.0 {
		return fmt.Errorf("top_p must be in [0, 1.0]")
	}
	if c.MaxTokens <= 0 {
		return fmt.Errorf("max_tokens must be greater than 0")
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("timeout must be greater than 0")
	}
	return nil
}
