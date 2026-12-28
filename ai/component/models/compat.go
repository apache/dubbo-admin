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
	"fmt"
	"strings"

	"github.com/openai/openai-go"
	"github.com/openai/openai-go/packages/param"
)

// ThinkingFormat selects how thinking/reasoning parameters are spelled on the
// wire. Endpoints that advertise themselves as OpenAI-compatible still diverge
// here: the same switch is named "enable_thinking" on Qwen and "thinking" on
// DeepSeek-V3.1, and "reasoning_effort" on OpenAI proper.
type ThinkingFormat string

const (
	// ThinkingFormatOpenAI sends reasoning_effort. The fallback when unset.
	ThinkingFormatOpenAI ThinkingFormat = "openai"
	// ThinkingFormatQwen sends a top-level enable_thinking boolean.
	ThinkingFormatQwen ThinkingFormat = "qwen"
	// ThinkingFormatQwenChatTemplate sends
	// chat_template_kwargs:{enable_thinking,preserve_thinking}.
	ThinkingFormatQwenChatTemplate ThinkingFormat = "qwen-chat-template"
	// ThinkingFormatDeepSeek sends thinking:{type:"enabled"|"disabled"}.
	// Not every deepseek-compatible endpoint accepts "disabled": MiniMax's
	// MiniMax-M3.1-Flash requires adaptive thinking and rejects disabled with
	// HTTP 400. Use ThinkingFormatOpenAI with reasoning_effort for such an
	// endpoint, or set EnableThinking to WhenRequested/Never to avoid sending
	// the off switch. See docs/ai-provider-compat.md.
	ThinkingFormatDeepSeek ThinkingFormat = "deepseek"
	// ThinkingFormatChatTemplate sends chat_template_kwargs. Used by vLLM,
	// which keys the flag per model family (enable_thinking vs thinking).
	ThinkingFormatChatTemplate ThinkingFormat = "chat-template"
	// ThinkingFormatOpenRouter sends reasoning:{effort}; OpenRouter
	// normalizes reasoning across the providers behind it.
	ThinkingFormatOpenRouter ThinkingFormat = "openrouter"
	// ThinkingFormatString sends a top-level thinking string.
	ThinkingFormatString ThinkingFormat = "string-thinking"
)

// EnableThinkingMode controls when the boolean thinking switch travels.
type EnableThinkingMode string

const (
	// EnableThinkingAlways sends the switch on every request, whatever the
	// turn asked for. The default.
	//
	// Some endpoints reason by default and only an explicit false suppresses
	// it, so the switch has to travel even when no reasoning was requested.
	EnableThinkingAlways EnableThinkingMode = "always"
	// EnableThinkingWhenRequested sends the switch only when the turn asked
	// for reasoning, and leaves the endpoint's own default alone otherwise.
	EnableThinkingWhenRequested EnableThinkingMode = "when_requested"
	// EnableThinkingNever never sends the switch, so the endpoint decides on
	// its own whether to reason.
	EnableThinkingNever EnableThinkingMode = "never"
)

// SendBackThinkingMode controls how thinking content is replayed on later
// turns of a multi-turn tool-calling conversation.
type SendBackThinkingMode string

const (
	// SendBackAuto replays in whichever field the content was received in, and
	// falls back to XML tags when no field matched. The default.
	SendBackAuto SendBackThinkingMode = "auto"
	// SendBackField forces replay through Compat.ThinkingField.
	SendBackField SendBackThinkingMode = "field"
	// SendBackTags replays wrapped in Compat.ThinkingTags.
	SendBackTags SendBackThinkingMode = "tags"
	// SendBackNever drops thinking content entirely.
	SendBackNever SendBackThinkingMode = "never"
)

// ThinkingFields is the probe order for reading thinking content out of a
// response, most specific first.
//
// This array is the whole reason the probe order exists — see
// docs/ai-provider-compat.md#thinking-field-probe-order. vLLM renamed
// `reasoning_content` to `reasoning` and kept the old name only as an input
// alias, so a client that reads `reasoning_content` from a response silently
// gets an empty string — no error, no log line. Probing an ordered list and
// taking the first non-empty value is immune to that rename and to the
// endpoints that return both spellings with identical content.
var ThinkingFields = []string{"reasoning", "reasoning_content", "reasoning_text"}

// DefaultThinkingTags are the XML delimiters used when thinking content is
// embedded in the text stream rather than carried in a dedicated field.
var DefaultThinkingTags = [2]string{"<think>", "</think>"}

// Compat describes the request-shaping quirks of one provider or model.
//
// # Applied and reserved fields
//
// The fields fall into two groups, and the difference matters more than the
// field names do:
//
//   - Applied fields reach the request. ApplyRequest reads them, and they
//     change the bytes on the wire.
//   - Reserved fields are parsed and validated, but nothing applies them yet.
//     They describe parts of the request that genkit's compat_oai plugin
//     builds — the message roles, the tool definitions, the tool-choice value
//     and the shape of the message list — and that plugin takes a typed
//     request whose shape this layer cannot reach.
//
// A reserved field that is configured is rejected at startup, so a
// configuration can never promise a behaviour the request does not have.
// docs/ai-provider-compat.md lists every field, which group it is in, and
// where the reserved ones would be applied.
//
// # Conventions
//
// Field naming follows capability semantics: a field states what the endpoint
// supports, and its doc comment states what happens when it is disabled.
// Tri-state booleans are *bool, and the thinking budget is *int, so that
// "unset" stays distinguishable from "explicitly false" or "explicitly zero"
// when provider-level and model-level configs merge.
//
// Defaults are conservative rather than OpenAI-like: an unset field picks the
// spelling the widest set of endpoints accepts. There is no base-URL
// sniffing, because a gateway in front of a provider defeats it.
type Compat struct {
	// ThinkingFormat selects the thinking parameter spelling. Unset behaves as
	// ThinkingFormatOpenAI. Applied.
	ThinkingFormat ThinkingFormat `yaml:"thinking_format,omitempty"`

	// ThinkingBudgetField names the top-level field that caps thinking tokens.
	// Unset sends nothing.
	//
	// This matters more for agents than for chat: thinking and the answer
	// share max_tokens, so an uncapped reasoning-heavy turn can consume the
	// whole response and emit neither an answer nor a tool call — which just
	// spins the next iteration of the loop. Accepted values are
	// "thinking_budget" (Qwen/DashScope/SGLang), "thinking_token_budget"
	// (vLLM) and "thinking_budget_tokens" (llama.cpp). Applied.
	ThinkingBudgetField string `yaml:"thinking_budget_field,omitempty"`

	// ThinkingBudget is the cap, in tokens, sent in the ThinkingBudgetField.
	// Unset (nil) sends no cap at all.
	//
	// A model block cancels a provider-level cap with an explicit 0, which is
	// why this is a *int rather than an int: zero has to stay distinguishable
	// from "unset" during the merge. An explicit 0 resolves to 0 and sends
	// nothing.
	//
	// The cap has to be a real number to be worth sending: DashScope reads -1
	// as "use the endpoint default", which is the same as sending nothing, and
	// the other two spellings have no meaning for -1 at all and may reject it.
	// Validate refuses a negative value. A cap also competes with the answer
	// for the same max_tokens pool, so leave it unset unless the endpoint
	// reasons by default and the turn budget is tight. Applied.
	ThinkingBudget *int `yaml:"thinking_budget,omitempty"`

	// ChatTemplateKey is the inner key of chat_template_kwargs that carries
	// the thinking flag. Unset means "enable_thinking" for the
	// qwen-chat-template format, and is required for the chat-template
	// format.
	//
	// vLLM keys the flag per model family — enable_thinking on the Qwen
	// templates, thinking on others — so the inner key has to be selectable
	// rather than hardcoded. Applied.
	ChatTemplateKey string `yaml:"chat_template_key,omitempty"`

	// MaxTokensField is "max_tokens" or "max_completion_tokens". Unset uses
	// "max_tokens", which the older and wider set of endpoints accepts.
	// Applied.
	MaxTokensField string `yaml:"max_tokens_field,omitempty"`

	// PreserveThinking tells the endpoint to keep the thinking content of an
	// earlier turn in the conversation. Unset behaves as true.
	//
	// It travels inside chat_template_kwargs next to the thinking flag, for
	// the templates that carry it. Setting it to false lets the endpoint drop
	// the thinking content once the turn is over, which some deployments
	// want because the content never leaves the endpoint. Applied.
	PreserveThinking *bool `yaml:"preserve_thinking,omitempty"`

	// EnableThinking controls when the boolean thinking switch travels.
	// Unset behaves as EnableThinkingAlways.
	//
	// The switch has to be sent even when no reasoning was requested, because
	// some endpoints reason by default and only an explicit false suppresses
	// it. That is a problem for a pure reasoning model, which may refuse a
	// request carrying the switch, and there was no way to turn it off.
	//
	// "always" keeps that behaviour, "when_requested" sends the switch only
	// when the turn asked for reasoning, and "never" leaves the endpoint's
	// own default alone. The setting has no effect on the formats whose
	// thinking switch is not a boolean. Applied.
	EnableThinking EnableThinkingMode `yaml:"enable_thinking,omitempty"`

	// KeepSamplingParamsWithReasoning overrides whether temperature and top_p
	// accompany a reasoning request. Unset keeps the format default: the
	// OpenAI and OpenRouter formats drop them, because those endpoints reject
	// sampling parameters alongside a reasoning effort, while the other
	// formats keep them.
	//
	// Set true for an endpoint whose wire format is one of the dropping
	// formats but which accepts both — MiniMax-M3.1-Flash is one, and its
	// recommended configuration uses thinking_format: openai — or false to
	// force dropping them. Applied.
	KeepSamplingParamsWithReasoning *bool `yaml:"keep_sampling_params_with_reasoning,omitempty"`

	// --- reserved fields ---
	//
	// The fields below are parsed and validated, but nothing applies them to
	// the request yet, because the part of the request they would change is
	// built by genkit's compat_oai plugin. Configuring one is rejected at
	// startup rather than silently ignored. docs/ai-provider-compat.md
	// explains each one and says where it would be applied.

	// ThinkingField is the response field carrying thinking content.
	//
	// Reading tries this first, then falls back to ThinkingFields.
	//
	// Sources: https://api-docs.deepseek.com/guides/thinking_mode
	//          https://docs.vllm.ai/en/latest/features/tool_calling/
	ThinkingField string `yaml:"thinking_field,omitempty"`

	// SendBackThinking controls replay of thinking content on later turns.
	// Unset behaves as SendBackAuto.
	//
	// DeepSeek-compatible endpoints need "field": with tools enabled they
	// return 400 ("reasoning_content ... must be passed back") if a
	// tool-calling assistant message omits the field.
	SendBackThinking SendBackThinkingMode `yaml:"send_back_thinking,omitempty"`

	// ThinkingTags are the XML delimiters for tags-mode replay. Unset uses
	// DefaultThinkingTags.
	ThinkingTags [2]string `yaml:"thinking_tags,omitempty"`

	// IgnoreLeadingWhitespace drops leading whitespace from streamed content.
	//
	// Works around models that emit "<think>\n</think>\n\n", or an empty text
	// part, ahead of a tool call — which an agent loop can otherwise mistake
	// for the final answer and exit on. Observed with Ollama + Qwen3.
	IgnoreLeadingWhitespace *bool `yaml:"ignore_leading_whitespace,omitempty"`

	// SupportsDeveloperRole reports whether the endpoint accepts the
	// "developer" role. Unset is false, i.e. plain "system".
	//
	// vLLM performs no role validation and hands the string straight to the
	// Jinja chat template; templates for Qwen, DeepSeek and GLM match only
	// system/user/assistant/tool, so a "developer" message leaves the prompt
	// with no error at all.
	SupportsDeveloperRole *bool `yaml:"supports_developer_role,omitempty"`

	// SupportsStrictMode reports whether tool definitions may carry
	// "strict". Unset is false, which drops the field.
	//
	// vLLM is the exception worth knowing about: with tool_choice="auto" its
	// tool-call grammar is driven entirely by "strict", so disabling it
	// weakens structured tool calls. Enable it there deliberately.
	SupportsStrictMode *bool `yaml:"supports_strict_mode,omitempty"`

	// SupportsStore reports whether the "store" field is accepted. Unset is
	// false, which drops the field. LiteLLM-style proxies commonly reject it.
	SupportsStore *bool `yaml:"supports_store,omitempty"`

	// SupportsForcedToolChoice reports whether tool_choice="required" or a
	// named tool is accepted. Unset is true.
	//
	// When false, a forced tool choice the agent resolved for itself degrades
	// to "auto" rather than failing the request; a choice the user configured
	// explicitly is a configuration error and is rejected at startup.
	//
	// Known to reject "required": the Qwen family, Moonshot, DeepSeek-R1, and
	// DeepSeek while thinking is enabled.
	// Source: https://docs.qwencloud.com/developer-guides/text-generation/function-calling
	SupportsForcedToolChoice *bool `yaml:"supports_forced_tool_choice,omitempty"`

	// SupportsForcedToolChoiceWithThinking reports whether a forced tool
	// choice is accepted while the model is thinking. Unset is true.
	//
	// DeepSeek-V4 is false and answers "Thinking mode does not support this
	// tool_choice". Requests count as thinking when the model reasons by
	// default, not only when thinking was explicitly requested.
	SupportsForcedToolChoiceWithThinking *bool `yaml:"supports_forced_tool_choice_with_thinking,omitempty"`

	// RequiresToolResultName requires tool-result messages to carry "name".
	RequiresToolResultName *bool `yaml:"requires_tool_result_name,omitempty"`

	// RequiresAssistantAfterToolResult requires a synthetic assistant message
	// between tool results and a following user message.
	RequiresAssistantAfterToolResult *bool `yaml:"requires_assistant_after_tool_result,omitempty"`

	// BackfillThinkingField injects an empty thinking field into assistant
	// messages that carry tool calls but are missing it.
	//
	// This is the workaround for the DeepSeek 400 above. The endpoint checks
	// that the field is present, not that it holds anything, so an empty
	// string passes — and unlike replaying the original text it costs no
	// context and keeps thinking content out of stored messages. Applied only
	// to tool-calling turns, which are the ones that trigger the rejection.
	BackfillThinkingField *bool `yaml:"backfill_thinking_field,omitempty"`
}

// ReasoningEffortLevels are the abstract effort levels a config may request.
//
// The level is an abstract name, not an endpoint's own vocabulary. The formats
// that carry a level forward it as-is — the OpenAI format sends
// reasoning_effort, the OpenRouter format sends reasoning.effort — and the
// formats whose switch is a plain boolean drop it, so the endpoint picks its
// own budget.
//
// Which of these levels a given endpoint accepts is a property of that
// endpoint, and nothing here checks it: a level the endpoint does not know is
// rejected by the endpoint, in the same way an unsupported value of any other
// kind is. See docs/ai-provider-compat.md#the-effort-level-is-not-always-carried.
var ReasoningEffortLevels = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// ValidThinkingFormats lists the accepted thinking_format values, used to
// produce a usable error message instead of a silent no-op.
var ValidThinkingFormats = []ThinkingFormat{
	ThinkingFormatOpenAI,
	ThinkingFormatQwen,
	ThinkingFormatQwenChatTemplate,
	ThinkingFormatDeepSeek,
	ThinkingFormatChatTemplate,
	ThinkingFormatOpenRouter,
	ThinkingFormatString,
}

// ValidThinkingBudgetFields lists the accepted thinking budget field names.
var ValidThinkingBudgetFields = []string{
	"thinking_budget",
	"thinking_token_budget",
	"thinking_budget_tokens",
}

// reservedCompatFields lists the Compat fields that are parsed and validated
// but not applied to the request.
//
// Each entry carries the reason the field is reserved, because the operator
// has to be able to tell "not implemented yet" apart from "wrong value" — and
// because a reserved field that is configured has to be refused rather than
// silently ignored. docs/ai-provider-compat.md lists the same fields with the
// place each of them would be applied.
var reservedCompatFields = []struct {
	name       string
	configured func(*Compat) bool
	reason     string
}{
	{
		name:       "thinking_field",
		configured: func(c *Compat) bool { return c.ThinkingField != "" },
		reason: "reading thinking content back out of a response is not wired up: " +
			"genkit's compat_oai plugin maps only the content and the tool calls, " +
			"so the reasoning field of a response never reaches this layer",
	},
	{
		name:       "send_back_thinking",
		configured: func(c *Compat) bool { return c.SendBackThinking != "" },
		reason: "replaying thinking content on later turns needs the message list, " +
			"and the message list is built by genkit's compat_oai plugin",
	},
	{
		name:       "thinking_tags",
		configured: func(c *Compat) bool { return c.ThinkingTags != ([2]string{}) },
		reason:     "the tags delimiters belong to the thinking replay, which is not wired up yet",
	},
	{
		name:       "ignore_leading_whitespace",
		configured: func(c *Compat) bool { return c.IgnoreLeadingWhitespace != nil },
		reason: "the whitespace is dropped while the response is streamed, and the " +
			"response is streamed by genkit's compat_oai plugin",
	},
	{
		name:       "supports_developer_role",
		configured: func(c *Compat) bool { return c.SupportsDeveloperRole != nil },
		reason: "the message roles are chosen by genkit's prompt options, " +
			"not by this layer",
	},
	{
		name:       "supports_strict_mode",
		configured: func(c *Compat) bool { return c.SupportsStrictMode != nil },
		reason: "the tool definitions are built by genkit's tool options, " +
			"so the \"strict\" flag on them is out of reach here",
	},
	{
		name:       "supports_store",
		configured: func(c *Compat) bool { return c.SupportsStore != nil },
		reason: "the request is assembled by genkit's compat_oai plugin, " +
			"which does not expose the \"store\" field",
	},
	{
		name:       "supports_forced_tool_choice",
		configured: func(c *Compat) bool { return c.SupportsForcedToolChoice != nil },
		reason: "the agent never forces a tool choice — it lets the endpoint pick — " +
			"and the tool-choice value belongs to genkit's plugin",
	},
	{
		name:       "supports_forced_tool_choice_with_thinking",
		configured: func(c *Compat) bool { return c.SupportsForcedToolChoiceWithThinking != nil },
		reason: "the agent never forces a tool choice — it lets the endpoint pick — " +
			"and the tool-choice value belongs to genkit's plugin",
	},
	{
		name:       "requires_tool_result_name",
		configured: func(c *Compat) bool { return c.RequiresToolResultName != nil },
		reason:     "the message list is built by genkit's compat_oai plugin",
	},
	{
		name:       "requires_assistant_after_tool_result",
		configured: func(c *Compat) bool { return c.RequiresAssistantAfterToolResult != nil },
		reason:     "the message list is built by genkit's compat_oai plugin",
	},
	{
		name:       "backfill_thinking_field",
		configured: func(c *Compat) bool { return c.BackfillThinkingField != nil },
		reason:     "the message list is built by genkit's compat_oai plugin",
	},
}

// Validate checks the fields of this block on their own: the value enums, the
// sign of the budget, and the reserved fields. Every message names the
// offending provider and states how to fix it, so a misconfiguration fails at
// startup rather than surfacing as a confusing 400 mid-conversation.
//
// The rules that depend on how a provider block and a model block combine are
// not decided here. A block is a partial description: a model may supply the
// key a provider leaves out, and a model may turn on a capability the
// provider leaves off. Those rules live in ResolvedCompat.Validate, which
// sees the merged view.
//
// The reserved fields are checked last, so a mistake that has a more specific
// explanation is reported with that explanation rather than with the generic
// "not implemented yet".
func (c *Compat) Validate(providerName string) error {
	if c.ThinkingFormat != "" && !containsThinkingFormat(ValidThinkingFormats, c.ThinkingFormat) {
		return fmt.Errorf(
			"provider %q: unknown thinking_format %q; valid values are %v",
			providerName, c.ThinkingFormat, ValidThinkingFormats)
	}

	switch c.SendBackThinking {
	case "", SendBackAuto, SendBackField, SendBackTags, SendBackNever:
	default:
		return fmt.Errorf(
			"provider %q: unknown send_back_thinking %q; valid values are auto, field, tags, never",
			providerName, c.SendBackThinking)
	}

	switch c.MaxTokensField {
	case "", "max_tokens", "max_completion_tokens":
	default:
		return fmt.Errorf(
			"provider %q: max_tokens_field must be \"max_tokens\" or \"max_completion_tokens\", got %q",
			providerName, c.MaxTokensField)
	}

	switch c.EnableThinking {
	case "", EnableThinkingAlways, EnableThinkingWhenRequested, EnableThinkingNever:
	default:
		return fmt.Errorf(
			"provider %q: unknown enable_thinking %q; valid values are always, when_requested, never",
			providerName, c.EnableThinking)
	}

	if c.ThinkingBudgetField != "" && !containsString(ValidThinkingBudgetFields, c.ThinkingBudgetField) {
		return fmt.Errorf(
			"provider %q: unknown thinking_budget_field %q; valid values are %v "+
				"(thinking_budget=Qwen/DashScope/SGLang, thinking_token_budget=vLLM, "+
				"thinking_budget_tokens=llama.cpp)",
			providerName, c.ThinkingBudgetField, ValidThinkingBudgetFields)
	}

	if c.ThinkingBudget != nil && *c.ThinkingBudget < 0 {
		return fmt.Errorf(
			"provider %q: thinking_budget must not be negative, got %d; "+
				"0 means no cap, a positive value is the cap in tokens",
			providerName, *c.ThinkingBudget)
	}

	return c.validateReserved(providerName)
}

// validateReserved refuses a configuration that sets a field the request path
// does not apply. Silently ignoring it would be the worst outcome: the
// operator would read a configuration that promises a behaviour the endpoint
// never sees.
func (c *Compat) validateReserved(providerName string) error {
	var offending []string
	for _, field := range reservedCompatFields {
		if field.configured(c) {
			offending = append(offending,
				fmt.Sprintf("%s (%s)", field.name, field.reason))
		}
	}
	if len(offending) == 0 {
		return nil
	}
	return fmt.Errorf(
		"provider %q: %d compat field(s) are configured but not applied to the request: %s; "+
			"remove them until the capability is wired. "+
			"See docs/ai-provider-compat.md for the capabilities that are applied today",
		providerName, len(offending), strings.Join(offending, "; "))
}

// Resolved fills in every default so consumers never re-derive the behaviour of
// an unset field. Tri-state fields collapse to plain values here: unset and
// explicit-false mean the same thing once merging is done, and an unset
// thinking budget becomes 0, which means "no cap".
//
// The reserved fields are resolved as well, even though nothing reads them yet.
// Resolving them the same way keeps the merge rules one-to-one with the
// config, so wiring a capability up later is a matter of reading the field
// rather than of changing how it is merged.
func (c *Compat) Resolved() ResolvedCompat {
	return ResolvedCompat{
		ThinkingFormat:                       c.effectiveThinkingFormat(),
		MaxTokensField:                       c.effectiveMaxTokensField(),
		ThinkingBudgetField:                  c.ThinkingBudgetField,
		ThinkingBudget:                       intValue(c.ThinkingBudget),
		ChatTemplateKey:                      c.effectiveChatTemplateKey(),
		PreserveThinking:                     boolValueOr(c.PreserveThinking, true),
		PreserveThinkingConfigured:           c.PreserveThinking != nil,
		EnableThinking:                       c.effectiveEnableThinking(),
		EnableThinkingConfigured:             c.EnableThinking != "",
		KeepSamplingParamsWithReasoning:      c.effectiveKeepSamplingParamsWithReasoning(),
		ThinkingField:                        c.ThinkingField,
		SendBackThinking:                     c.effectiveSendBackThinking(),
		ThinkingTags:                         c.effectiveThinkingTags(),
		IgnoreLeadingWhitespace:              boolValue(c.IgnoreLeadingWhitespace),
		SupportsDeveloperRole:                boolValue(c.SupportsDeveloperRole),
		SupportsStrictMode:                   boolValue(c.SupportsStrictMode),
		SupportsStore:                        boolValue(c.SupportsStore),
		SupportsForcedToolChoice:             boolValueOr(c.SupportsForcedToolChoice, true),
		SupportsForcedToolChoiceWithThinking: boolValueOr(c.SupportsForcedToolChoiceWithThinking, true),
		RequiresToolResultName:               boolValue(c.RequiresToolResultName),
		RequiresAssistantAfterToolResult:     boolValue(c.RequiresAssistantAfterToolResult),
		BackfillThinkingField:                boolValue(c.BackfillThinkingField),
	}
}

// ResolvedCompat is a Compat with every default filled in, so that consumers
// never have to re-derive the "unset" behaviour of a field.
//
// The field names mirror the Compat ones, because the merge rules are
// one-to-one with the config. Only the applied fields change the request;
// the reserved ones are resolved but not yet read by anything.
type ResolvedCompat struct {
	ThinkingFormat      ThinkingFormat
	MaxTokensField      string
	ThinkingBudgetField string
	ThinkingBudget      int // 0 = no cap: unset or explicitly cancelled
	ChatTemplateKey     string
	PreserveThinking    bool
	// PreserveThinkingConfigured reports whether preserve_thinking was set at
	// either level rather than falling back to its default. It is kept so the
	// qwen-chat-template format can still honour an explicit value when the
	// thinking switch itself is omitted.
	PreserveThinkingConfigured bool
	EnableThinking             EnableThinkingMode
	// EnableThinkingConfigured reports whether enable_thinking was set at
	// either level rather than falling back to the default.
	EnableThinkingConfigured             bool
	KeepSamplingParamsWithReasoning      bool
	ThinkingField                        string
	SendBackThinking                     SendBackThinkingMode
	ThinkingTags                         [2]string
	IgnoreLeadingWhitespace              bool
	SupportsDeveloperRole                bool
	SupportsStrictMode                   bool
	SupportsStore                        bool
	SupportsForcedToolChoice             bool
	SupportsForcedToolChoiceWithThinking bool
	RequiresToolResultName               bool
	RequiresAssistantAfterToolResult     bool
	BackfillThinkingField                bool
}

// CarriesReasoningEffort reports whether the endpoint receives the level of
// the reasoning effort, rather than only a switch to turn reasoning on.
//
// The formats whose switch is a boolean — qwen, qwen-chat-template,
// chat-template, deepseek — receive "thinking on" and nothing more, so the
// level is dropped on the way out. The endpoint then picks its own budget,
// which is worth knowing before reading a request log.
func (r ResolvedCompat) CarriesReasoningEffort() bool {
	switch r.ThinkingFormat {
	case ThinkingFormatOpenAI, ThinkingFormatOpenRouter, ThinkingFormatString:
		return true
	default:
		return false
	}
}

// sendsThinkingSwitch reports whether the boolean thinking switch belongs in
// the request.
//
// The switch is what turns reasoning on and off for the formats that spell
// it as a boolean. It also suppresses the reasoning an endpoint does by
// default, which is why it travels even when the turn asked for no
// reasoning — unless the operator says otherwise.
func (r ResolvedCompat) sendsThinkingSwitch(requested bool) bool {
	switch r.EnableThinking {
	case EnableThinkingNever:
		return false
	case EnableThinkingWhenRequested:
		return requested
	default:
		return true
	}
}

// DropsSamplingParamsWithReasoning reports whether the sampling parameters
// should be removed alongside a reasoning request.
//
// By default the OpenAI family rejects a temperature together with a reasoning
// effort, and OpenRouter normalizes reasoning in the same way, so the two are
// dropped for those formats; the Qwen and chat-template families accept both —
// Qwen3 even recommends values for them — so dropping them there would
// silently discard a setting the operator chose. keep_sampling_params_with_reasoning
// overrides that default, for endpoints whose wire format normally drops them
// but which accept both, such as MiniMax-M3.1-Flash under thinking_format:
// openai.
func (r ResolvedCompat) DropsSamplingParamsWithReasoning() bool {
	// A zero-value ResolvedCompat carries no format; keep the historical
	// conservative behaviour of keeping the sampling parameters.
	if r.ThinkingFormat == "" {
		return false
	}
	return !r.KeepSamplingParamsWithReasoning
}

// Validate checks the rules that can only be decided on the merged view of a
// provider block and a model block.
//
// A block on its own is a partial description, so the rules that relate two
// fields are meaningless until the two levels have been merged: a provider
// that asks for the chat-template format without naming the key is complete
// once a model names it, and a provider that names a key becomes illegal once
// a model moves the format away from the one the key belongs to.
func (r ResolvedCompat) Validate(providerName string) error {
	if r.ThinkingBudget > 0 && r.ThinkingBudgetField == "" {
		return fmt.Errorf(
			"provider %q: thinking_budget=%d needs thinking_budget_field to say which key "+
				"carries the cap; valid values are %v "+
				"(thinking_budget=Qwen/DashScope/SGLang, thinking_token_budget=vLLM, "+
				"thinking_budget_tokens=llama.cpp)",
			providerName, r.ThinkingBudget, ValidThinkingBudgetFields)
	}

	if r.ChatTemplateKey != "" && !isChatTemplateFormat(r.ThinkingFormat) {
		return fmt.Errorf(
			"provider %q: chat_template_key only applies to thinking_format %q or %q, got %q",
			providerName, ThinkingFormatQwenChatTemplate, ThinkingFormatChatTemplate, r.ThinkingFormat)
	}

	if r.ThinkingFormat == ThinkingFormatChatTemplate && r.ChatTemplateKey == "" {
		return fmt.Errorf(
			"provider %q: thinking_format %q needs chat_template_key; "+
				"vLLM keys the thinking flag per model family (enable_thinking on the Qwen "+
				"templates, thinking on others), so the inner key has to be chosen. "+
				"Set providers.%s.compat.chat_template_key",
			providerName, ThinkingFormatChatTemplate, providerName)
	}

	if r.ThinkingFormat == ThinkingFormatQwenChatTemplate && r.ChatTemplateKey == "preserve_thinking" {
		return fmt.Errorf(
			"provider %q: chat_template_key %q collides with \"preserve_thinking\", "+
				"which thinking_format %q always writes into chat_template_kwargs; "+
				"the preserve_thinking value would overwrite the thinking switch. "+
				"Choose a different chat_template_key (the default is enable_thinking)",
			providerName, r.ChatTemplateKey, r.ThinkingFormat)
	}

	if r.ThinkingFormat == ThinkingFormatQwen || r.ThinkingFormat == ThinkingFormatQwenChatTemplate {
		if r.SupportsStrictMode {
			return fmt.Errorf(
				"provider %q: thinking_format %q cannot be combined with supports_strict_mode=true; "+
					"the Qwen family rejects tool definitions carrying \"strict\"",
				providerName, r.ThinkingFormat)
		}
	}

	return nil
}

// ResolveCompat merges a provider-level Compat with a model-level one. The
// model config overrides the provider config field by field; fields the model
// leaves unset keep the provider value (two levels only — see
// docs/ai-provider-compat.md#two-level-merge).
// Either argument may be nil.
func ResolveCompat(provider, model *Compat) ResolvedCompat {
	base := &Compat{}
	if provider != nil {
		*base = *provider
	}
	if model != nil {
		mergeCompat(base, model)
	}
	return base.Resolved()
}

// mergeCompat overwrites only the fields the override actually sets. A nil
// *bool or *int is "unset" and leaves the existing value alone; a non-nil one
// replaces it, including when it points at false or zero.
func mergeCompat(base, override *Compat) {
	if override.ThinkingFormat != "" {
		base.ThinkingFormat = override.ThinkingFormat
	}
	if override.ThinkingField != "" {
		base.ThinkingField = override.ThinkingField
	}
	if override.SendBackThinking != "" {
		base.SendBackThinking = override.SendBackThinking
	}
	if override.ThinkingBudgetField != "" {
		base.ThinkingBudgetField = override.ThinkingBudgetField
	}
	if override.ThinkingBudget != nil {
		base.ThinkingBudget = override.ThinkingBudget
	}
	if override.ChatTemplateKey != "" {
		base.ChatTemplateKey = override.ChatTemplateKey
	}
	if override.ThinkingTags != ([2]string{}) {
		base.ThinkingTags = override.ThinkingTags
	}
	if override.MaxTokensField != "" {
		base.MaxTokensField = override.MaxTokensField
	}
	if override.PreserveThinking != nil {
		base.PreserveThinking = override.PreserveThinking
	}
	if override.EnableThinking != "" {
		base.EnableThinking = override.EnableThinking
	}
	if override.KeepSamplingParamsWithReasoning != nil {
		base.KeepSamplingParamsWithReasoning = override.KeepSamplingParamsWithReasoning
	}
	if override.SupportsDeveloperRole != nil {
		base.SupportsDeveloperRole = override.SupportsDeveloperRole
	}
	if override.SupportsForcedToolChoice != nil {
		base.SupportsForcedToolChoice = override.SupportsForcedToolChoice
	}
	if override.SupportsForcedToolChoiceWithThinking != nil {
		base.SupportsForcedToolChoiceWithThinking = override.SupportsForcedToolChoiceWithThinking
	}
	if override.IgnoreLeadingWhitespace != nil {
		base.IgnoreLeadingWhitespace = override.IgnoreLeadingWhitespace
	}
	if override.SupportsStrictMode != nil {
		base.SupportsStrictMode = override.SupportsStrictMode
	}
	if override.SupportsStore != nil {
		base.SupportsStore = override.SupportsStore
	}
	if override.RequiresToolResultName != nil {
		base.RequiresToolResultName = override.RequiresToolResultName
	}
	if override.RequiresAssistantAfterToolResult != nil {
		base.RequiresAssistantAfterToolResult = override.RequiresAssistantAfterToolResult
	}
	if override.BackfillThinkingField != nil {
		base.BackfillThinkingField = override.BackfillThinkingField
	}
}

func (c *Compat) effectiveThinkingFormat() ThinkingFormat {
	if c.ThinkingFormat == "" {
		return ThinkingFormatOpenAI
	}
	return c.ThinkingFormat
}

func (c *Compat) effectiveMaxTokensField() string {
	if c.MaxTokensField == "" {
		return "max_tokens"
	}
	return c.MaxTokensField
}

func (c *Compat) effectiveSendBackThinking() SendBackThinkingMode {
	if c.SendBackThinking == "" {
		return SendBackAuto
	}
	return c.SendBackThinking
}

func (c *Compat) effectiveThinkingTags() [2]string {
	if c.ThinkingTags == ([2]string{}) {
		return DefaultThinkingTags
	}
	return c.ThinkingTags
}

// effectiveEnableThinking returns the configured thinking switch behaviour. An
// unset value defaults to EnableThinkingAlways, so boolean-switch formats send
// the switch on every request, including false when no reasoning was requested.
func (c *Compat) effectiveEnableThinking() EnableThinkingMode {
	if c.EnableThinking == "" {
		return EnableThinkingAlways
	}
	return c.EnableThinking
}

// effectiveKeepSamplingParamsWithReasoning resolves the sampling-parameter
// override. Unset keeps the format default: OpenAI and OpenRouter reject a
// temperature alongside a reasoning effort, while the other formats accept
// both.
func (c *Compat) effectiveKeepSamplingParamsWithReasoning() bool {
	if c.KeepSamplingParamsWithReasoning != nil {
		return *c.KeepSamplingParamsWithReasoning
	}
	switch c.effectiveThinkingFormat() {
	case ThinkingFormatOpenAI, ThinkingFormatOpenRouter:
		return false
	default:
		return true
	}
}

// effectiveChatTemplateKey picks the inner key of chat_template_kwargs that
// carries the thinking flag. The Qwen templates use enable_thinking, so that
// is the default there. The generic chat-template format has no safe default
// — vLLM serves model families that disagree on the name — so Validate
// insists the operator picks one.
func (c *Compat) effectiveChatTemplateKey() string {
	if c.ChatTemplateKey != "" {
		return c.ChatTemplateKey
	}
	if c.ThinkingFormat == ThinkingFormatQwenChatTemplate {
		return "enable_thinking"
	}
	return ""
}

// isChatTemplateFormat reports whether the format carries the thinking flag
// inside chat_template_kwargs.
func isChatTemplateFormat(format ThinkingFormat) bool {
	return format == ThinkingFormatQwenChatTemplate || format == ThinkingFormatChatTemplate
}

// SupportsForced reports whether a forced tool choice may be sent for this
// request. thinking states whether the model is reasoning, which includes
// models that reason by default.
//
// The two capability bits are separate because endpoints differ in which
// restriction applies: some reject "required" outright, others only while
// thinking (see docs/ai-provider-compat.md#separate-capability-bits).
func (r ResolvedCompat) SupportsForced(thinking bool) bool {
	if !r.SupportsForcedToolChoice {
		return false
	}
	if thinking && !r.SupportsForcedToolChoiceWithThinking {
		return false
	}
	return true
}

// ApplyRequest rewrites cfg so the request matches this endpoint's spelling of
// the common fields. maxTokens is the caller's own limit; pass 0 to leave it
// unset. reasoningEffort is the abstract effort level, or "" for no reasoning.
//
// Two mechanisms are used, because openai-go models the standard fields as real
// struct fields and everything else as extra JSON:
//
//   - MaxTokensField selects MaxTokens or MaxCompletionTokens. Both exist on
//     ChatCompletionNewParams and serialize under their own names, so no
//     hand-built JSON is needed.
//   - SetExtraFields carries non-standard top-level keys such as
//     enable_thinking and chat_template_kwargs. genkit's compat_oai accepts a
//     typed ChatCompletionNewParams, so this is the only channel that reaches
//     the wire; passing a map[string]any through ai.WithConfig instead would
//     round-trip through json.Unmarshal and drop every unknown key.
func (r ResolvedCompat) ApplyRequest(cfg *openai.ChatCompletionNewParams, maxTokens int, reasoningEffort string) {
	if cfg == nil {
		return
	}

	// Length field. A zero param.Opt is "omitted", and the struct tags carry
	// omitzero, so assigning one spelling and clearing the other leaves
	// exactly the configured key in the request body.
	switch r.MaxTokensField {
	case "max_completion_tokens":
		cfg.MaxTokens = param.Opt[int64]{}
		if maxTokens > 0 {
			cfg.MaxCompletionTokens = openai.Int(int64(maxTokens))
		}
	default:
		cfg.MaxCompletionTokens = param.Opt[int64]{}
		if maxTokens > 0 {
			cfg.MaxTokens = openai.Int(int64(maxTokens))
		}
	}

	extra := map[string]any{}

	thinking := reasoningEffort != ""
	if thinking {
		switch r.ThinkingFormat {
		case ThinkingFormatQwen:
			if r.sendsThinkingSwitch(true) {
				extra["enable_thinking"] = true
			}
		case ThinkingFormatQwenChatTemplate:
			if kwargs := r.qwenChatTemplateKwargs(true); kwargs != nil {
				extra["chat_template_kwargs"] = kwargs
			}
		case ThinkingFormatChatTemplate:
			// vLLM keys the flag per model family, so the inner key has to be
			// configurable rather than hardcoded; Validate insists that the
			// operator picks one for this format.
			if r.ChatTemplateKey != "" && r.sendsThinkingSwitch(true) {
				extra["chat_template_kwargs"] = map[string]any{
					r.ChatTemplateKey: true,
				}
			}
		case ThinkingFormatDeepSeek:
			if r.sendsThinkingSwitch(true) {
				extra["thinking"] = map[string]any{"type": "enabled"}
			}
		case ThinkingFormatOpenRouter:
			extra["reasoning"] = map[string]any{"effort": reasoningEffort}
		case ThinkingFormatString:
			extra["thinking"] = reasoningEffort
		default:
			extra["reasoning_effort"] = reasoningEffort
		}
	} else {
		switch r.ThinkingFormat {
		case ThinkingFormatQwen:
			if r.sendsThinkingSwitch(false) {
				extra["enable_thinking"] = false
			}
		case ThinkingFormatQwenChatTemplate:
			if kwargs := r.qwenChatTemplateKwargs(false); kwargs != nil {
				extra["chat_template_kwargs"] = kwargs
			}
		case ThinkingFormatChatTemplate:
			if r.ChatTemplateKey != "" && r.sendsThinkingSwitch(false) {
				extra["chat_template_kwargs"] = map[string]any{r.ChatTemplateKey: false}
			}
		case ThinkingFormatDeepSeek:
			if r.sendsThinkingSwitch(false) {
				extra["thinking"] = map[string]any{"type": "disabled"}
			}
		}
	}

	// The cap goes out whenever one is configured, whether or not reasoning was
	// requested, because some endpoints think by default. Measured on
	// qwen3.5-plus (2026-10-04): a request that never mentions thinking still
	// burned 1648 reasoning tokens, drawn from the same max_tokens pool as the
	// answer. Gating the cap on an explicit effort would leave that case
	// uncapped.
	//
	// Only a real number is sent. DashScope reads -1 as "endpoint default",
	// which caps nothing, and the other two spellings have no meaning for -1
	// at all and may reject it — a cap that is not a cap is not worth
	// sending.
	if r.ThinkingBudgetField != "" && r.ThinkingBudget > 0 {
		extra[r.ThinkingBudgetField] = r.ThinkingBudget
	}

	if len(extra) > 0 {
		cfg.SetExtraFields(extra)
	}
}

// qwenChatTemplateKwargs builds the inner map for the qwen-chat-template
// format. The thinking switch and preserve_thinking are independent: a switch
// suppressed by enable_thinking (never, or when_requested without a reasoning
// request) must not discard an explicitly configured preserve_thinking. When
// the switch is sent, preserve_thinking travels next to it as before, using its
// resolved default if it was not configured. When the switch is omitted and
// preserve_thinking was not configured either, the whole map is omitted so a
// pure reasoning endpoint that refuses chat_template_kwargs stays reachable.
func (r ResolvedCompat) qwenChatTemplateKwargs(thinking bool) map[string]any {
	kwargs := map[string]any{}
	if r.sendsThinkingSwitch(thinking) {
		kwargs[r.ChatTemplateKey] = thinking
	}
	if len(kwargs) > 0 || r.PreserveThinkingConfigured {
		kwargs["preserve_thinking"] = r.PreserveThinking
	}
	if len(kwargs) == 0 {
		return nil
	}
	return kwargs
}

// ExtractThinking pulls thinking content out of a raw response object, probing
// the configured field first and then ThinkingFields in order. It returns the
// content and the name of the field it came from, so a later turn can replay
// it through the same field.
//
// Taking the first non-empty value rather than concatenating matters because
// some endpoints return both spellings with identical content, which would
// otherwise be duplicated into the prompt.
func (r ResolvedCompat) ExtractThinking(msg map[string]any) (content, field string) {
	candidates := ThinkingFields
	if r.ThinkingField != "" {
		candidates = append([]string{r.ThinkingField}, ThinkingFields...)
	}
	for _, name := range candidates {
		if v, ok := msg[name].(string); ok && v != "" {
			return v, name
		}
	}
	return "", ""
}

func boolValue(v *bool) bool {
	return v != nil && *v
}

func boolValueOr(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

// intValue collapses a tri-state *int to its resolved value: nil means the
// field was unset, which resolves to 0 ("no cap").
func intValue(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func containsThinkingFormat(list []ThinkingFormat, want ThinkingFormat) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
