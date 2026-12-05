package reacttest

import (
	"strings"
	"testing"

	compReact "dubbo-admin-ai/component/agent/react"
)

func validAgentSpec() *compReact.AgentSpec {
	return &compReact.AgentSpec{
		AgentType:          compReact.AgentTypeReAct,
		Model:              "qwen-max",
		PromptBasePath:     "./prompts",
		PromptFile:         "agentReasonAct.txt",
		MaxIterations:      5,
		ChannelBufferSize:  2,
		ContextWindowTurns: 10,
		Temperature:        0.7,
		TopP:               0.9,
		MaxTokens:          1000,
		Timeout:            30,
	}
}

func TestAgentSpec_Validate(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*compReact.AgentSpec)
		errContain string
	}{
		{name: "prompt_required", mutate: func(c *compReact.AgentSpec) { c.PromptFile = "" }, errContain: "prompt_file is required"},
		{name: "context_window_turns_negative", mutate: func(c *compReact.AgentSpec) { c.ContextWindowTurns = -1 }, errContain: "context_window_turns must not be negative"},
		{name: "collection_budget_negative", mutate: func(c *compReact.AgentSpec) { c.MaxCollectBytes = -1 }, errContain: "context budgets must not be negative"},
		{name: "temperature_out_of_range", mutate: func(c *compReact.AgentSpec) { c.Temperature = 3 }, errContain: "temperature must be in"},
		{name: "top_p_out_of_range", mutate: func(c *compReact.AgentSpec) { c.TopP = 2 }, errContain: "top_p must be in"},
		{name: "max_tokens_required", mutate: func(c *compReact.AgentSpec) { c.MaxTokens = 0 }, errContain: "max_tokens must be greater than 0"},
		{name: "timeout_required", mutate: func(c *compReact.AgentSpec) { c.Timeout = 0 }, errContain: "timeout must be greater than 0"},
		{name: "summary_inherited_budget", mutate: func(c *compReact.AgentSpec) {
			c.ConversationSummary.Enabled = true
			c.ContextTokens = 4096
			c.SafetyMargin = 100
			c.ConversationSummary.OutputTokens = 4000
		}, errContain: "invalid conversation_summary: context_tokens must exceed output reserve and safety margin"},
		{name: "summary_override_budget", mutate: func(c *compReact.AgentSpec) {
			c.ConversationSummary.Enabled = true
			c.ContextTokens = 8192
			c.SafetyMargin = 100
			c.ConversationSummary.ContextTokens = 2048
			c.ConversationSummary.OutputTokens = 2000
		}, errContain: "invalid conversation_summary: context_tokens must exceed output reserve and safety margin"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validAgentSpec()
			tt.mutate(cfg)
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), tt.errContain) {
				t.Fatalf("expected error containing %q, got %v", tt.errContain, err)
			}
		})
	}
}

func TestAgentSpec_ApplyDefaults_ContextWindowTurns(t *testing.T) {
	cfg := validAgentSpec()
	cfg.ContextWindowTurns = 0
	cfg.ApplyDefaults()

	if cfg.ContextWindowTurns != 10 {
		t.Fatalf("context_window_turns = %d, want 10", cfg.ContextWindowTurns)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("defaulted config should validate, got %v", err)
	}
}

func TestAgentSpecCollectionBudgetIsIndependentOfRequestBudget(t *testing.T) {
	cfg := validAgentSpec()
	cfg.MaxContextBytes = 16 << 10
	cfg.ApplyDefaults()
	if cfg.MaxCollectBytes != 8<<20 || cfg.MaxContextBytes != 16<<10 {
		t.Fatal("collection limit followed the final request budget")
	}
	cfg.MaxCollectBytes = 256 << 10
	cfg.ApplyDefaults()
	if cfg.MaxCollectBytes != 256<<10 {
		t.Fatal("explicit collection limit was overwritten")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentSpec_Validate_AllowsZeroTemperatureAndTopP(t *testing.T) {
	cfg := validAgentSpec()
	cfg.Temperature = 0
	cfg.TopP = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("temperature=0 and top_p=0 must be valid, got %v", err)
	}
}

func TestAgentSpecSummaryBudgetAcceptsPositiveReserve(t *testing.T) {
	cfg := validAgentSpec()
	cfg.ConversationSummary.Enabled = true
	cfg.ContextTokens = 4096
	cfg.SafetyMargin = 100
	cfg.ConversationSummary.OutputTokens = 2048
	if err := cfg.Validate(); err != nil {
		t.Fatalf("inherited summary budget rejected: %v", err)
	}
	cfg.ConversationSummary.ContextTokens = 2149
	if err := cfg.Validate(); err != nil {
		t.Fatalf("override summary budget rejected: %v", err)
	}
}
