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
	"context"
	comp "dubbo-admin-ai/component/context"
	"dubbo-admin-ai/component/hooks"
	toolEngine "dubbo-admin-ai/component/tools/engine"
	"dubbo-admin-ai/providerusage"
	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/security"
	"errors"
	"fmt"
	"github.com/firebase/genkit/go/ai"
	"github.com/google/uuid"
	"github.com/openai/openai-go"
	"strconv"
	"sync"
	"time"
)

// interactionTrace holds per-interaction hook metadata and token accounting.
// It does not drive the loop or retain model/tool payloads.
type interactionTrace struct {
	ModelCallID    string
	Compilation    *comp.CompilationReport
	Session        string
	InteractionID  string
	Iteration      int
	Stage          string
	Model          string
	hookManager    *hooks.Manager
	Usage          *ai.GenerationUsage
	FallbackUsed   bool
	FallbackReason string
	Degraded       bool
	// Conversation is the sanitized model-input view the last model call saw,
	// and Answer is the final answer streamed to the user. Both are only
	// attached to the agent span when a content-capturing hook asks for them.
	Conversation []*ai.Message
	Answer       string
	// FinalAnswer is the answer recorded for the interaction itself. It is
	// set before the delivery, so it also covers an answer whose persistence
	// failed and which therefore never reached the user.
	FinalAnswer string
	// FinalAnswerPersistenceFailed records a failed final-answer write so the
	// interaction finalizer can repair or abort the turn instead of surfacing
	// a persistence error to the user.
	FinalAnswerPersistenceFailed bool
	// Request parameters the agent configures for every model call, and the
	// tool descriptions by tool name.
	Temperature      float64
	TopP             float64
	MaxTokens        int
	ToolDescriptions map[string]string
}

// traceUsageContextKey carries the per-interaction trace usage tracker. It is
// installed before the summary model call so the root span aggregates every
// model_call.end in the trace, while the main response accounting stays
// unchanged.
type traceUsageContextKey struct{}

type traceUsageTracker struct {
	mu    sync.Mutex
	usage ai.GenerationUsage
}

func newTraceUsageTracker() *traceUsageTracker {
	return &traceUsageTracker{}
}

func withTraceUsage(ctx context.Context, tracker *traceUsageTracker) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, traceUsageContextKey{}, tracker)
}

func traceUsageFromContext(ctx context.Context) *traceUsageTracker {
	if ctx == nil {
		return nil
	}
	tracker, _ := ctx.Value(traceUsageContextKey{}).(*traceUsageTracker)
	return tracker
}

// record adds one completed model call exactly once. Only provider-observed or
// response-reported usage is accumulated.
func (t *traceUsageTracker) record(state hooks.State) {
	if t == nil || !state.UsagePresent {
		return
	}
	t.mu.Lock()
	t.usage.InputTokens += state.InputTokens
	t.usage.OutputTokens += state.OutputTokens
	t.usage.TotalTokens += state.TotalTokens
	t.mu.Unlock()
}

func (t *traceUsageTracker) snapshot() *ai.GenerationUsage {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	usage := t.usage
	if usage.Custom != nil {
		custom := make(map[string]float64, len(usage.Custom))
		for k, v := range usage.Custom {
			custom[k] = v
		}
		usage.Custom = custom
	}
	return &usage
}

func (t *traceUsageTracker) applyTo(state *hooks.State) {
	if state == nil {
		return
	}
	usage := t.snapshot()
	if usage == nil {
		return
	}
	state.InputTokens = usage.InputTokens
	state.OutputTokens = usage.OutputTokens
	state.TotalTokens = usage.TotalTokens
	state.UsagePresent = usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.TotalTokens > 0
}

func emitStageEnd(s *interactionTrace, ctx context.Context, startedAt time.Time, err error) {
	now := time.Now()
	// Emit error event if the stage failed
	if err != nil {
		emitHook(s.hookManager, ctx, hooks.State{
			Event:          hooks.EventStageError,
			InteractionID:  s.InteractionID,
			SessionID:      s.Session,
			Iteration:      s.Iteration,
			Stage:          s.Stage,
			Model:          s.Model,
			Error:          hooks.ErrorMessage(err),
			ErrorType:      hooks.ErrorType(err),
			ErrorCode:      errorCode(err),
			FallbackUsed:   s.FallbackUsed,
			FallbackReason: s.FallbackReason,
			StartedAt:      startedAt,
			EndedAt:        now,
		})
	}
	emitHook(s.hookManager, ctx, hooks.State{
		Event:          hooks.EventStageEnd,
		InteractionID:  s.InteractionID,
		SessionID:      s.Session,
		Iteration:      s.Iteration,
		Stage:          s.Stage,
		Model:          s.Model,
		Error:          hooks.ErrorMessage(err),
		ErrorType:      hooks.ErrorType(err),
		ErrorCode:      errorCode(err),
		FallbackUsed:   s.FallbackUsed,
		FallbackReason: s.FallbackReason,
		StartedAt:      startedAt,
		EndedAt:        now,
	})
}

type modelCallAfterExecute func(*ai.ModelResponse, error)

func executeModelCall(
	ctx context.Context,
	s *interactionTrace,
	prompt ai.Prompt,
	input any,
	afterExecute modelCallAfterExecute,
	opts ...ai.PromptExecuteOption,
) (resp *ai.ModelResponse, err error) {
	startedAt := time.Now()
	callID := uuid.NewString()
	s.ModelCallID = callID
	startState := hooks.State{
		Event:         hooks.EventModelCallStart,
		InteractionID: s.InteractionID,
		SessionID:     s.Session,
		Iteration:     s.Iteration,
		Stage:         s.Stage,
		Model:         s.Model,
		CallID:        callID,
		StartedAt:     startedAt,
	}
	startState.Temperature, startState.TopP, startState.MaxTokens = s.Temperature, s.TopP, s.MaxTokens
	if s.Compilation != nil {
		startState.TemplateRef = s.Compilation.TemplateRef
	}
	if messages, ok := input.([]*ai.Message); ok && s.hookManager.HasHooks() {
		// The compiler puts the rendered system template before the selected context.
		if s.Compilation != nil && len(messages) > 0 && messages[0].Role == ai.RoleSystem {
			messages = messages[1:]
		}
		startState = startState.WithContextSize(func() hooks.ContextSize {
			return measureContextSize(messages)
		})
	}
	startState = withHookInput(s.hookManager, hooks.EventModelCallStart, "", startState, func() any {
		return genAIInputMessages(input)
	})
	ctx = emitHook(s.hookManager, ctx, startState)
	ctx = providerusage.WithObservation(ctx)
	defer func() {
		if recovered := recover(); recovered != nil {
			runtime.GetLogger().Error("model call panicked", "panic_type", fmt.Sprintf("%T", recovered))
			err = errors.New("model call panicked")
			emitModelCallEnd(ctx, s, callID, startedAt, resp, err)
			panic(recovered)
		}
		emitModelCallEnd(ctx, s, callID, startedAt, resp, err)
	}()
	resp, err = prompt.Execute(ctx, opts...)
	if err == nil && resp == nil {
		err = errors.New("model returned a nil response")
	}
	if afterExecute != nil {
		afterExecute(resp, err)
	}
	return resp, err
}

func emitModelCallEnd(ctx context.Context, s *interactionTrace, callID string, startedAt time.Time, output any, err error) {
	now := time.Now()
	// Emit error event if the call failed
	if err != nil {
		errorState := hooks.State{
			Event:          hooks.EventModelCallError,
			InteractionID:  s.InteractionID,
			SessionID:      s.Session,
			Iteration:      s.Iteration,
			Stage:          s.Stage,
			Model:          s.Model,
			CallID:         callID,
			Error:          hooks.ErrorMessage(err),
			ErrorType:      hooks.ErrorType(err),
			ErrorCode:      errorCode(err),
			FallbackUsed:   s.FallbackUsed,
			FallbackReason: s.FallbackReason,
			StartedAt:      startedAt,
			EndedAt:        now,
		}
		emitHook(s.hookManager, ctx, errorState)
	}

	endState := hooks.State{
		Event:          hooks.EventModelCallEnd,
		InteractionID:  s.InteractionID,
		SessionID:      s.Session,
		Iteration:      s.Iteration,
		Stage:          s.Stage,
		Model:          s.Model,
		CallID:         callID,
		Error:          hooks.ErrorMessage(err),
		ErrorType:      hooks.ErrorType(err),
		ErrorCode:      errorCode(err),
		FallbackUsed:   s.FallbackUsed,
		FallbackReason: s.FallbackReason,
		StartedAt:      startedAt,
		EndedAt:        now,
	}
	endState.Temperature, endState.TopP, endState.MaxTokens = s.Temperature, s.TopP, s.MaxTokens
	if response, ok := output.(*ai.ModelResponse); ok && response != nil {
		endState.FinishReasons = finishReasons(response)
		endState.ResponseID, endState.ResponseModel = responseIdentity(response)
	}
	if s.Compilation != nil {
		endState.EstimatedInputTokens = s.Compilation.InputTokens
		endState.TemplateRef = s.Compilation.TemplateRef
		endState.CompilerVersion = s.Compilation.CompilerVersion
		endState.EstimatorVersion = s.Compilation.EstimatorVersion
	}
	endState = withHookOutput(s.hookManager, hooks.EventModelCallEnd, "", endState, func() any {
		return genAIOutputMessages(output)
	})
	if response, ok := output.(*ai.ModelResponse); ok && response != nil && response.Usage != nil {
		endState.InputTokens = response.Usage.InputTokens
		endState.OutputTokens = response.Usage.OutputTokens
		endState.TotalTokens = response.Usage.TotalTokens
		endState.UsagePresent = true
	}
	if tokens, observed := providerusage.FromContext(ctx); observed {
		endState.UsagePresent = tokens != nil
		endState.InputTokens, endState.OutputTokens, endState.TotalTokens = 0, 0, 0
		if tokens != nil {
			endState.InputTokens, endState.OutputTokens, endState.TotalTokens = tokens.Input, tokens.Output, tokens.Total
		}
	}
	traceUsageFromContext(ctx).record(endState)
	emitHook(s.hookManager, ctx, endState)
}

func rawFinishReasons(response *ai.ModelResponse) []string {
	if custom, ok := response.Custom.(map[string]any); ok {
		if raw, _ := custom["finish_reasons"].([]string); len(raw) > 0 {
			return raw
		}
	}
	return nil
}

// finishReasons returns the reason each generation stopped, in the shape the
// semantic conventions ask for: one entry per generation received, in the
// order of the choices. The reasons the endpoint reported win over the single
// value the adapter maps them onto, which reports "stop" for a response that
// carries tool calls.
func finishReasons(response *ai.ModelResponse) []string {
	if raw := rawFinishReasons(response); len(raw) > 0 {
		return raw
	}
	if response.FinishReason == "" {
		return nil
	}
	return []string{string(response.FinishReason)}
}

// responseFinishReason returns the finish reason of the provider choice that
// corresponds to the response message. The provider-reported choice wins over
// the adapter's normalized value, matching gen_ai.response.finish_reasons.
func responseFinishReason(response *ai.ModelResponse) string {
	if response == nil {
		return ""
	}
	if raw := rawFinishReasons(response); len(raw) > 0 {
		return raw[0]
	}
	return string(response.FinishReason)
}

// responseIdentity returns the completion id and the model name the endpoint
// reported. The OpenAI-compatible adapter does not map them onto the response,
// so the reasoning middleware reads them from the raw body and parks them on
// Custom.
func responseIdentity(response *ai.ModelResponse) (string, string) {
	custom, ok := response.Custom.(map[string]any)
	if !ok {
		return "", ""
	}
	id, _ := custom["id"].(string)
	model, _ := custom["model"].(string)
	return id, model
}

// errorCode returns the low-cardinality error identifier the semantic
// conventions ask for in error.type: the error code the provider returned for
// a failed model call, or the well-known value of a deadline or a
// cancellation. An empty result leaves the classification to the error type.
func errorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	var apiErr *openai.Error
	if !errors.As(err, &apiErr) {
		return ""
	}
	if apiErr.Code != "" {
		return apiErr.Code
	}
	if apiErr.StatusCode != 0 {
		return strconv.Itoa(apiErr.StatusCode)
	}
	return ""
}

func (ra *ReActAgent) executeToolCall(ctx context.Context, s *interactionTrace, req *ai.ToolRequest) (output toolEngine.ToolOutput, callErr error) {
	startedAt := time.Now()
	startState := hooks.State{
		Event:           hooks.EventToolCallStart,
		InteractionID:   s.InteractionID,
		SessionID:       s.Session,
		Iteration:       s.Iteration,
		Stage:           s.Stage,
		Model:           s.Model,
		ToolName:        req.Name,
		ToolCallID:      req.Ref,
		ToolDescription: s.ToolDescriptions[req.Name],
		ToolType:        "function",
		StartedAt:       startedAt,
	}
	startState = withHookInput(s.hookManager, hooks.EventToolCallStart, req.Name, startState, func() any {
		return req.Input
	})
	ctx = emitHook(s.hookManager, ctx, startState)
	defer func() {
		if recovered := recover(); recovered != nil {
			runtime.GetLogger().Error("tool call panicked", "tool", security.DefaultSanitizer().SanitizeText(req.Name).Value, "panic_type", fmt.Sprintf("%T", recovered))
			callErr = errors.New("tool call panicked")
			emitToolCallEnd(ctx, s, req, startedAt, output, callErr)
			panic(recovered)
		}
		emitToolCallEnd(ctx, s, req, startedAt, output, callErr)
	}()

	output, callErr = toolEngine.Call(ctx, ra.registry, req.Name, req.Input)
	if callErr != nil {
		// Degrade instead of aborting: record the failure as a tool output so the
		// next iteration can still compose an answer from the remaining context.
		runtime.GetLogger().Warn("tool call failed, continuing with degraded context",
			"tool", security.DefaultSanitizer().SanitizeText(req.Name).Value, "error_type", hooks.ErrorType(callErr))
		output = toolEngine.ToolOutput{
			ToolName: req.Name,
			Summary:  fmt.Sprintf("tool %q failed (%s)", req.Name, hooks.ErrorType(callErr)),
		}
	}
	return output, callErr
}

func emitToolCallEnd(ctx context.Context, s *interactionTrace, req *ai.ToolRequest, startedAt time.Time, output toolEngine.ToolOutput, err error) {
	now := time.Now()
	// Emit error event if the call failed (degraded)
	if err != nil {
		errorState := hooks.State{
			Event:           hooks.EventToolCallError,
			InteractionID:   s.InteractionID,
			SessionID:       s.Session,
			Iteration:       s.Iteration,
			Stage:           s.Stage,
			Model:           s.Model,
			ToolName:        req.Name,
			ToolCallID:      req.Ref,
			ToolDescription: s.ToolDescriptions[req.Name],
			ToolType:        "function",
			Error:           hooks.ErrorMessage(err),
			ErrorType:       hooks.ErrorType(err),
			ErrorCode:       errorCode(err),
			Degraded:        true,
			StartedAt:       startedAt,
			EndedAt:         now,
		}
		emitHook(s.hookManager, ctx, errorState)
	}

	endState := hooks.State{
		Event:           hooks.EventToolCallEnd,
		InteractionID:   s.InteractionID,
		SessionID:       s.Session,
		Iteration:       s.Iteration,
		Stage:           s.Stage,
		Model:           s.Model,
		ToolName:        req.Name,
		ToolCallID:      req.Ref,
		ToolDescription: s.ToolDescriptions[req.Name],
		ToolType:        "function",
		Error:           hooks.ErrorMessage(err),
		ErrorType:       hooks.ErrorType(err),
		ErrorCode:       errorCode(err),
		Degraded:        err != nil,
		StartedAt:       startedAt,
		EndedAt:         now,
	}
	if err == nil {
		endState = withHookOutput(s.hookManager, hooks.EventToolCallEnd, req.Name, endState, func() any {
			return output
		})
	}
	emitHook(s.hookManager, ctx, endState)
}

func emitIterationEnd(s *interactionTrace, ctx context.Context, startedAt time.Time, err error) {
	emitHook(s.hookManager, ctx, hooks.State{
		Event:         hooks.EventIterationEnd,
		InteractionID: s.InteractionID,
		SessionID:     s.Session,
		Iteration:     s.Iteration,
		Error:         hooks.ErrorMessage(err),
		ErrorType:     hooks.ErrorType(err),
		ErrorCode:     errorCode(err),
		StartedAt:     startedAt,
		EndedAt:       time.Now(),
	})
}

func emitHook(manager *hooks.Manager, ctx context.Context, state hooks.State) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if manager == nil {
		return ctx
	}
	return manager.Emit(ctx, state)
}

func withHookInput(manager *hooks.Manager, event hooks.Event, toolName string, state hooks.State, provider func() any) hooks.State {
	if manager == nil || !manager.NeedsContent(event, toolName) {
		return state
	}
	return state.WithInputContent(provider)
}

func withHookOutput(manager *hooks.Manager, event hooks.Event, toolName string, state hooks.State, provider func() any) hooks.State {
	if manager == nil || !manager.NeedsContent(event, toolName) {
		return state
	}
	return state.WithOutputContent(provider)
}
