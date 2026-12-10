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
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/firebase/genkit/go/plugins/compat_oai"
	"github.com/openai/openai-go/option"
)

// TestCompletionIdentityReadsTheRawResponseFields pins the fields the
// inference span takes from the response body: the completion id, the model
// name and the reason each generation stopped, in the order of the choices.
func TestCompletionIdentityReadsTheRawResponseFields(t *testing.T) {
	id, model, finishReasons := completionIdentity([]byte(
		`{"id":"chatcmpl-123","model":"qwen3.8-flash","choices":[{"finish_reason":"tool_calls"},{"finish_reason":""}]}`))
	if id != "chatcmpl-123" || model != "qwen3.8-flash" {
		t.Fatalf("completionIdentity() = %q, %q", id, model)
	}
	if len(finishReasons) != 2 || finishReasons[0] != "tool_calls" || finishReasons[1] != "interrupted" {
		t.Fatalf("completionIdentity() finish reasons = %v, want [tool_calls interrupted]", finishReasons)
	}
	if id, model, finishReasons = completionIdentity([]byte("not json")); id != "" || model != "" || finishReasons != nil {
		t.Fatalf("completionIdentity(not json) = %q, %q, %v, want empty", id, model, finishReasons)
	}
}

// TestReasoningContentReachesTheMessage walks the whole path the reasoning
// content takes: the endpoint reports it, the adapter parses the response,
// and the message the agent receives carries it as a reasoning part.
//
// The step that matters is the adapter: it maps the body of a message onto a
// text part and leaves the reasoning field behind, so a reasoning capture
// policy would have nothing to filter without the adaptation.
func TestReasoningContentReachesTheMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "1", "object": "chat.completion", "created": 1, "model": "review-model",
			"choices": [{"index": 0, "finish_reason": "stop",
				"message": {"role": "assistant", "content": "answer", "reasoning_content": "REVIEW_REASONING_SENTINEL"}}],
			"usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		}`))
	}))
	defer server.Close()

	// The plugin the component builds, with the reasoning middleware.
	plugin := &compat_oai.OpenAICompatible{
		Provider: "review",
		Opts: []option.RequestOption{
			option.WithAPIKey("review-key"),
			option.WithBaseURL(server.URL + "/v1"),
			option.WithMiddleware(captureReasoningMiddleware),
		},
	}
	genkit.Init(context.Background(), genkit.WithPlugins(plugin))
	model := reasoningModel{inner: plugin.DefineModel("review", "review-model", ai.ModelOptions{})}

	response, err := model.Generate(context.Background(), &ai.ModelRequest{
		Messages: []*ai.Message{ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("hello"))},
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	var reasoning, text string
	for _, part := range response.Message.Content {
		if part.IsReasoning() {
			reasoning += part.Text
		}
		if part.IsText() {
			text += part.Text
		}
	}
	if reasoning != "REVIEW_REASONING_SENTINEL" {
		t.Fatalf("reasoning part = %q, want the reasoning content of the response", reasoning)
	}
	if text != "answer" {
		t.Fatalf("text part = %q, want the answer of the response", text)
	}
	custom, ok := response.Custom.(map[string]any)
	if !ok || custom["id"] != "1" || custom["model"] != "review-model" {
		t.Fatalf("response custom = %#v, want the completion id and the model name", response.Custom)
	}
	if reasons, _ := custom["finish_reasons"].([]string); len(reasons) != 1 || reasons[0] != "stop" {
		t.Fatalf("finish reasons = %v, want [stop]", custom["finish_reasons"])
	}
}

// TestToolCallFinishReasonSurvivesTheAdapter pins the reason the span reports
// for a response that carries tool calls: the adapter maps the reason of the
// endpoint onto "stop", so the span has to take the reason from the body.
func TestToolCallFinishReasonSurvivesTheAdapter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "1", "object": "chat.completion", "created": 1, "model": "review-model",
			"choices": [{"index": 0, "finish_reason": "tool_calls",
				"message": {"role": "assistant", "content": null, "tool_calls": [
					{"id": "call_1", "type": "function", "function": {"name": "lookup", "arguments": "{}"}}]}}],
			"usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		}`))
	}))
	defer server.Close()

	plugin := &compat_oai.OpenAICompatible{
		Provider: "review",
		Opts: []option.RequestOption{
			option.WithAPIKey("review-key"),
			option.WithBaseURL(server.URL + "/v1"),
			option.WithMiddleware(captureReasoningMiddleware),
		},
	}
	genkit.Init(context.Background(), genkit.WithPlugins(plugin))
	model := reasoningModel{inner: plugin.DefineModel("review", "review-model", ai.ModelOptions{
		Supports: &ai.ModelSupports{Multiturn: true, Tools: true},
	})}

	response, err := model.Generate(context.Background(), &ai.ModelRequest{
		Messages: []*ai.Message{ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("hello"))},
		Tools:    []*ai.ToolDefinition{{Name: "lookup", Description: "looks things up", InputSchema: map[string]any{"type": "object"}}},
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	custom, _ := response.Custom.(map[string]any)
	if reasons, _ := custom["finish_reasons"].([]string); len(reasons) != 1 || reasons[0] != "tool_calls" {
		t.Fatalf("finish reasons = %v, want [tool_calls]", custom["finish_reasons"])
	}
}

// TestReasoningContentIsAbsentWithoutTheField keeps the adaptation from
// inventing reasoning content: a response that does not report it produces no
// reasoning part.
func TestReasoningContentIsAbsentWithoutTheField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "1", "object": "chat.completion", "created": 1, "model": "review-model",
			"choices": [{"index": 0, "finish_reason": "stop",
				"message": {"role": "assistant", "content": "answer"}}],
			"usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		}`))
	}))
	defer server.Close()

	plugin := &compat_oai.OpenAICompatible{
		Provider: "review",
		Opts: []option.RequestOption{
			option.WithAPIKey("review-key"),
			option.WithBaseURL(server.URL + "/v1"),
			option.WithMiddleware(captureReasoningMiddleware),
		},
	}
	genkit.Init(context.Background(), genkit.WithPlugins(plugin))
	model := reasoningModel{inner: plugin.DefineModel("review", "review-model", ai.ModelOptions{})}

	response, err := model.Generate(context.Background(), &ai.ModelRequest{
		Messages: []*ai.Message{ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("hello"))},
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	for _, part := range response.Message.Content {
		if part.IsReasoning() {
			t.Fatalf("response carries a reasoning part without reasoning content: %q", part.Text)
		}
	}
}

// TestReasoningCaptureKeepsConcurrentCallsApart makes sure the capture of one
// call cannot reach the response of another one.
func TestReasoningCaptureKeepsConcurrentCallsApart(t *testing.T) {
	var reply string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "1", "object": "chat.completion", "created": 1, "model": "review-model",
			"choices": [{"index": 0, "finish_reason": "stop",
				"message": {"role": "assistant", "content": "answer", "reasoning_content": "` + reply + `"}}],
			"usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		}`))
	}))
	defer server.Close()

	plugin := &compat_oai.OpenAICompatible{
		Provider: "review",
		Opts: []option.RequestOption{
			option.WithAPIKey("review-key"),
			option.WithBaseURL(server.URL + "/v1"),
			option.WithMiddleware(captureReasoningMiddleware),
		},
	}
	genkit.Init(context.Background(), genkit.WithPlugins(plugin))
	model := reasoningModel{inner: plugin.DefineModel("review", "review-model", ai.ModelOptions{})}

	reply = "FIRST"
	first, err := model.Generate(context.Background(), &ai.ModelRequest{
		Messages: []*ai.Message{ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("hello"))},
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	reply = "SECOND"
	second, err := model.Generate(context.Background(), &ai.ModelRequest{
		Messages: []*ai.Message{ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("hello"))},
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	if got := reasoningOf(first); got != "FIRST" {
		t.Fatalf("first call reasoning = %q, want %q", got, "FIRST")
	}
	if got := reasoningOf(second); got != "SECOND" {
		t.Fatalf("second call reasoning = %q, want %q", got, "SECOND")
	}
}

// TestTheRegisteredModelCarriesTheReasoning walks the path the agent takes:
// the wrapper is registered, the agent looks the model up by name, and the
// response of that lookup carries the reasoning content.
//
// A wrapper that forwards its Register method to the model it wraps puts the
// wrapped model into the registry. A lookup then resolves the wrapped model,
// the wrapper never runs, and the reasoning content of a response is never
// captured, so a reasoning capture policy has nothing to filter. A test of
// the wrapper alone cannot see this, so the test registers the wrapper and
// looks it up again.
func TestTheRegisteredModelCarriesTheReasoning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "1", "object": "chat.completion", "created": 1, "model": "review-model",
			"choices": [{"index": 0, "finish_reason": "stop",
				"message": {"role": "assistant", "content": "answer", "reasoning_content": "REGISTERED_REASONING_SENTINEL"}}],
			"usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
		}`))
	}))
	defer server.Close()

	plugin := &compat_oai.OpenAICompatible{
		Provider: "review",
		Opts: []option.RequestOption{
			option.WithAPIKey("review-key"),
			option.WithBaseURL(server.URL + "/v1"),
			option.WithMiddleware(captureReasoningMiddleware),
		},
	}
	g := genkit.Init(context.Background(), genkit.WithPlugins(plugin))

	// The capabilities of the model the component registers, so that the
	// registered model behaves like the one the agent uses.
	supports := compat_oai.BasicText
	opts := ai.ModelOptions{Label: "review-model", Supports: &supports}
	genkit.RegisterAction(g, reasoningModel{
		inner: plugin.DefineModel("review", "review-model", opts),
		opts:  opts,
	})

	model := genkit.LookupModel(g, "review/review-model")
	if model == nil {
		t.Fatal("the registered model is not found under its name")
	}
	response, err := model.Generate(context.Background(), &ai.ModelRequest{
		Messages: []*ai.Message{ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("hello"))},
	}, nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if got := reasoningOf(response); got != "REGISTERED_REASONING_SENTINEL" {
		t.Fatalf("reasoning of the registered model = %q, want the reasoning content of the response", got)
	}
}

// reasoningOf returns the reasoning content of a response.
func reasoningOf(response *ai.ModelResponse) string {
	var reasoning strings.Builder
	for _, part := range response.Message.Content {
		if part.IsReasoning() {
			reasoning.WriteString(part.Text)
		}
	}
	return reasoning.String()
}
