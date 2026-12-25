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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"dubbo-admin-ai/component/hooks"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/core/api"
	"github.com/openai/openai-go/option"
)

// reasoningCaptureKey is the context key of the per-call reasoning capture.
type reasoningCaptureKey struct{}

// reasoningCapture holds the reasoning content of a single model call.
//
// An OpenAI-compatible endpoint reports the thinking content of a model in a
// non-standard field, reasoning_content. The adapter that parses the response
// does not map that field onto a reasoning part, so the field is read from the
// response body instead. The capture travels in the context of the call, so
// concurrent calls cannot see each other's reasoning.
type reasoningCapture struct {
	mu            sync.Mutex
	contents      []string
	id            string
	model         string
	finishReasons []string
}

// setIdentity records the completion id, the model name and the reason each
// generation of the response stopped.
func (c *reasoningCapture) setIdentity(id, model string, finishReasons []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id, c.model, c.finishReasons = id, model, finishReasons
}

// identity returns the completion id, the model name and the reason each
// generation of the response stopped.
func (c *reasoningCapture) identity() (string, string, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id, c.model, c.finishReasons
}

// add records the reasoning content of one response.
func (c *reasoningCapture) add(content string) {
	if content == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.contents = append(c.contents, content)
}

// content returns the reasoning content of the call.
func (c *reasoningCapture) content() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.contents, "\n")
}

// captureReasoningMiddleware reads the reasoning content out of a chat
// completion response.
//
// The middleware sees the response before the adapter parses it, which is the
// only place the reasoning content is still present: the adapter maps the
// message body onto a text part and leaves the field behind.
//
// A streaming response is left alone. Its body is consumed incrementally, so
// reading it here would turn the stream into a buffer and change how the
// caller receives the answer.
func captureReasoningMiddleware(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	// The reasoning content is only read when a capture is in flight. A
	// request without one must not be buffered: the body of a chat completion
	// would be read into memory only to be discarded.
	capture, ok := req.Context().Value(reasoningCaptureKey{}).(*reasoningCapture)
	if !ok {
		return next(req)
	}
	resp, err := next(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		return resp, nil
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		// The transport failed. Handing the half-read body back would hide
		// the real error behind a JSON parse failure downstream.
		return nil, fmt.Errorf("read the chat completion response: %w", readErr)
	}
	// The body is handed back unchanged: the adapter still has to read it.
	resp.Body = io.NopCloser(bytes.NewReader(body))
	for _, content := range reasoningContents(body) {
		capture.add(content)
	}
	capture.setIdentity(completionIdentity(body))
	return resp, nil
}

// reasoningContents returns the reasoning content of a chat completion
// response body.
//
// The field is read by name because it is not part of the OpenAI chat
// completion schema: the endpoints that report it differ in where they put
// it, so both the message of a complete response and the delta of a chunk
// are inspected.
func reasoningContents(body []byte) []string {
	var completion struct {
		Choices []struct {
			Message struct {
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
			Delta struct {
				ReasoningContent string `json:"reasoning_content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &completion); err != nil {
		return nil
	}
	var contents []string
	for _, choice := range completion.Choices {
		if choice.Message.ReasoningContent != "" {
			contents = append(contents, choice.Message.ReasoningContent)
		}
		if choice.Delta.ReasoningContent != "" {
			contents = append(contents, choice.Delta.ReasoningContent)
		}
	}
	return contents
}

// completionIdentity reads the completion id, the model name and the reason
// each generation stopped from a chat completion response body. The adapter
// does not map the first two onto the response and collapses the third onto a
// single value, and the semantic conventions ask for all three on the
// inference span.
//
// The reasons keep the order of the choices, one entry per choice. A choice
// that reports no reason is an interrupted generation for which the endpoint
// reported nothing, which is the value the conventions prescribe for it.
func completionIdentity(body []byte) (string, string, []string) {
	var completion struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &completion); err != nil {
		return "", "", nil
	}
	var finishReasons []string
	if len(completion.Choices) > 0 {
		finishReasons = make([]string, len(completion.Choices))
		for i, choice := range completion.Choices {
			finishReasons[i] = choice.FinishReason
			if finishReasons[i] == "" {
				finishReasons[i] = "interrupted"
			}
		}
	}
	return completion.ID, completion.Model, finishReasons
}

// reasoningModel adds the reasoning content of a response to the parts of the
// message it returns.
//
// The reasoning content becomes a reasoning part, which is the shape the
// generative AI semantic conventions define and the shape the capture policy
// acts on. Without it a reasoning capture policy has nothing to filter, and
// the thinking content of a model never reaches a trace.
type reasoningModel struct {
	inner ai.Model
	// opts are the options of the wrapped model. The registered wrapper
	// carries them, because the capabilities the adapter declared for the
	// model belong to the model that enters the registry.
	opts ai.ModelOptions
	// captureReasoning is the capture_reasoning policy resolved from the
	// hooks component when the model is registered. The reasoning part is only
	// added when the policy keeps it. With none - the default, and the value
	// when tracing is disabled - the model response never carries the raw
	// reasoning content, because the tracing exporter's scrubber only protects
	// its own TracerProvider: other Genkit consumers (the development trace
	// store, other SpanProcessors) would see it.
	captureReasoning string
}

// keepsReasoning reports whether the resolved policy allows a reasoning part
// in the model response. An unset or unknown policy keeps the part out: the
// response must never carry reasoning content unless a tracing policy asked
// for it.
func (m reasoningModel) keepsReasoning() bool {
	switch m.captureReasoning {
	case hooks.CaptureTruncated, hooks.CaptureFull:
		return true
	default:
		return false
	}
}

// Name returns the registry name of the model.
func (m reasoningModel) Name() string {
	return m.inner.Name()
}

// Register registers the wrapper with the given registry.
//
// The wrapper itself has to be the model that enters the registry. The
// Register method of the value that is handed to genkit.RegisterAction is the
// one that is called, so a wrapper that forwards Register to the model it
// wraps registers the wrapped model instead. A lookup would then resolve the
// wrapped model, and the wrapper would never run: the reasoning content of a
// response would never be captured, and a reasoning capture policy would have
// nothing to filter.
func (m reasoningModel) Register(r api.Registry) {
	m.action().Register(r)
}

// action returns the model of the wrapper, with the reasoning adaptation
// bound to its execution function.
func (m reasoningModel) action() ai.Model {
	opts := m.opts
	return ai.NewModel(m.inner.Name(), &opts, m.generate)
}

// Generate calls the wrapped model and adds the reasoning content of the
// response to the message it returns.
func (m reasoningModel) Generate(ctx context.Context, req *ai.ModelRequest, cb ai.ModelStreamCallback) (*ai.ModelResponse, error) {
	return m.generate(ctx, req, cb)
}

// generate calls the wrapped model and adds the reasoning content of the
// response to the message it returns.
func (m reasoningModel) generate(ctx context.Context, req *ai.ModelRequest, cb ai.ModelStreamCallback) (*ai.ModelResponse, error) {
	capture := &reasoningCapture{}
	ctx = context.WithValue(ctx, reasoningCaptureKey{}, capture)
	response, err := m.inner.Generate(ctx, req, cb)
	if err != nil || response == nil || response.Message == nil {
		return response, err
	}
	// The completion id, the model name and the finish reasons the endpoint
	// reported are parked on Custom: the adapter drops the first two and maps
	// the third onto a single value that loses the provider's own reason, and
	// the inference span reports all three.
	if id, model, finishReasons := capture.identity(); id != "" || model != "" || len(finishReasons) > 0 {
		custom, _ := response.Custom.(map[string]any)
		if custom == nil {
			custom = map[string]any{}
		}
		if id != "" {
			custom["id"] = id
		}
		if model != "" {
			custom["model"] = model
		}
		if len(finishReasons) > 0 {
			custom["finish_reasons"] = finishReasons
		}
		response.Custom = custom
	}
	reasoning := capture.content()
	if reasoning == "" || !m.keepsReasoning() {
		return response, nil
	}
	response.Message.Content = append(response.Message.Content, ai.NewReasoningPart(reasoning, nil))
	return response, nil
}
