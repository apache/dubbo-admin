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
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"dubbo-admin-ai/component/agent"
	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/memory"
	toolEngine "dubbo-admin-ai/component/tools/engine"
	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/schema"
	"dubbo-admin-ai/security"
	"dubbo-admin-ai/store"

	"github.com/firebase/genkit/go/ai"
)

// fallbackAnswer is streamed when the model returns no text on the forced final
// iteration, so an interaction always ends with a user-visible reply instead of
// bare stream markers.
const fallbackAnswer = "抱歉，我暂时无法生成回答，请稍后再试。"

// answerPersistFailurePlaceholder is recorded as the assistant's reply when the
// final answer could not be persisted. Without it the next question's context
// window would end on a user turn that was never answered, and the model could
// answer that question again or contradict the answer the user already saw. It
// is history-only: the user has the real answer and must never see this.
const answerPersistFailurePlaceholder = "[answer could not be saved]"

// run drives the reason-and-act loop for one interaction. Each iteration is a
// single model call: with native function calling the model either requests
// tools (whose results are fed back as context for the next iteration) or
// answers directly — a tool-free response IS the final answer, so no separate
// "observe" reasoning step is needed to decide when to stop. The last allowed
// iteration uses the tool-less answer prompt so the loop always terminates with
// a real answer rather than an exhausted-budget silence.
//
// run streams the answer itself and returns the interaction's accumulated token
// usage; the caller emits the final usage marker and closes the channels.
func (ra *ReActAgent) run(ctx context.Context, chans *agent.Channels, state *interactionState, s *interactionTrace) (*ai.GenerationUsage, error) {
	sessionID, err := sessionIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	turnID, _ := ctx.Value(turnIDContextKey).(uint64)
	var history *memory.HistoryMemory
	if ra.messageStore == nil {
		history, _, err = historyFromCtx(ctx)
		if err != nil {
			return nil, err
		}
		if history.IsEmpty(sessionID) {
			return nil, fmt.Errorf("history is empty")
		}
	} else {
		access, accessErr := security.AccessContextFromContext(ctx)
		if accessErr != nil {
			return nil, accessErr
		}
		empty, err := ra.messageStore.IsTurnEmpty(ctx, access, sessionID, turnID)
		if err != nil {
			return nil, fmt.Errorf("failed to inspect history: %w", err)
		}
		if empty {
			return nil, fmt.Errorf("history is empty")
		}
	}

	if s == nil {
		s = &interactionTrace{}
	}
	if s.Usage == nil {
		s.Usage = &ai.GenerationUsage{}
	}
	if ra.messageStore != nil && state == nil {
		return s.Usage, fmt.Errorf("interaction context snapshot not found")
	}
	s.Session = sessionID
	s.Model = ra.model
	s.hookManager = ra.hookManager
	for i := 0; i < ra.maxIterations; i++ {
		s.Iteration = i + 1
		done, err := ra.runIteration(ctx, chans, history, state, s, i == ra.maxIterations-1)
		if err != nil || done {
			return s.Usage, err
		}
	}
	return s.Usage, nil
}

// runIteration makes one model call and executes its tools or streams its answer.
func (ra *ReActAgent) runIteration(ctx context.Context, chans *agent.Channels, history *memory.HistoryMemory, state *interactionState, s *interactionTrace, forceAnswer bool) (done bool, err error) {
	if ra.compiler != nil && ra.compilerSpec.ContextCompilerMode == "minimal" {
		forceAnswer = true
	}
	iterationStartedAt := time.Now()
	iterationCtx := emitHook(s.hookManager, ctx, hooks.State{
		Event: hooks.EventIterationStart, InteractionID: s.InteractionID,
		SessionID: s.Session, Iteration: s.Iteration, StartedAt: iterationStartedAt,
	})
	defer func() {
		if recovered := recover(); recovered != nil {
			runtime.GetLogger().Error("iteration panicked", "iteration", s.Iteration, "panic_type", fmt.Sprintf("%T", recovered))
			err = errors.New("iteration panicked")
			emitIterationEnd(s, iterationCtx, iterationStartedAt, err)
			panic(recovered)
		}
		emitIterationEnd(s, iterationCtx, iterationStartedAt, err)
	}()

	prompt := ra.actPrompt
	s.Stage = "reasonAct"
	if forceAnswer {
		prompt = ra.answerPrompt
		s.Stage = "answer"
	}
	stageStartedAt := time.Now()
	ctx = emitHook(s.hookManager, iterationCtx, hooks.State{
		Event: hooks.EventStageStart, InteractionID: s.InteractionID,
		SessionID: s.Session, Iteration: s.Iteration, Stage: s.Stage,
		Model: s.Model, StartedAt: stageStartedAt,
	})
	defer func() {
		if recovered := recover(); recovered != nil {
			runtime.GetLogger().Error("stage panicked", "stage", s.Stage, "panic_type", fmt.Sprintf("%T", recovered))
			err = errors.New("stage panicked")
			emitStageEnd(s, ctx, stageStartedAt, err)
			panic(recovered)
		}
		emitStageEnd(s, ctx, stageStartedAt, err)
	}()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var messages []*ai.Message
	turnID, _ := ctx.Value(turnIDContextKey).(uint64)
	if ra.messageStore != nil {
		access, accessErr := security.AccessContextFromContext(ctx)
		if accessErr != nil {
			return false, accessErr
		}
		// Revalidate session access and active-turn existence before each model call.
		// The emptiness result is intentionally ignored; keep using the stable snapshot.
		if _, err := ra.messageStore.IsTurnEmpty(ctx, access, s.Session, turnID); err != nil {
			return false, err
		}
		messages = state.messages
	} else {
		messages = history.WindowMemory(s.Session)
	}
	modelMessages, err := modelInputView(messages)
	if err != nil {
		return false, err
	}
	var executeOptions []ai.PromptExecuteOption
	if ra.compiler != nil {
		compiled, compileErr := ra.compile(ctx, state, s, forceAnswer)
		if compileErr != nil {
			return false, compileErr
		}
		if ra.memoryStore != nil {
			validationErr := ra.memoryStore.ValidateMemoryDependencies(ctx, state.access, s.Session, compiled.Dependencies)
			if errors.Is(validationErr, store.ErrMemoryDependency) {
				resetInvalidMemory(state)
				compiled, compileErr = ra.compile(ctx, state, s, forceAnswer)
				if compileErr == nil {
					validationErr = ra.memoryStore.ValidateMemoryDependencies(ctx, state.access, s.Session, compiled.Dependencies)
				}
			}
			if compileErr != nil {
				return false, compileErr
			}
			if validationErr != nil {
				return false, validationErr
			}
		}
		adapter := compiledPrompt{registry: ra.registry, request: compiled}
		view, renderErr := adapter.Render(ctx, nil)
		if renderErr != nil {
			return false, renderErr
		}
		modelMessages = view.Messages
		prompt = adapter
		s.Degraded = s.Degraded || compiled.Report.Degraded
		s.Compilation = &compiled.Report
		runtime.GetLogger().Debug("react: compiled context", "report", compiled.Report)
		if _, err := ra.messageStore.IsTurnEmpty(ctx, state.access, s.Session, state.turnID); err != nil {
			return false, err
		}
		if ra.memoryStore != nil {
			state.usedMemory = store.MergeMemoryDependencies(state.usedMemory, compiled.Dependencies)
			if len(state.usedMemory) > 0 {
				if err := ra.memoryStore.RecordTurnMemoryDependencies(ctx, state.access, s.Session, state.turnID, state.usedMemory); err != nil {
					return false, err
				}
			}
		}
	} else {
		executeOptions = []ai.PromptExecuteOption{ai.WithMessages(modelMessages...)}
	}
	// Model and tool deadlines are independent; cancellation still propagates.
	resp, err := func() (*ai.ModelResponse, error) {
		lctx, cancel := withTimeout(ctx, ra.callTimeout)
		defer cancel()
		return executeModelCall(lctx, s, prompt, modelMessages, func(resp *ai.ModelResponse, err error) {
			if err == nil && forceAnswer && resp.Text() == "" {
				s.FallbackUsed = true
				s.FallbackReason = hooks.FallbackReasonEmptyResponse
			}
		}, executeOptions...)
	}()
	if err != nil {
		return false, fmt.Errorf("failed to execute react prompt: %w", err)
	}
	schema.AccumulateUsage(s.Usage, resp.Usage)
	if !forceAnswer {
		if reqs := resp.ToolRequests(); len(reqs) > 0 {
			runtime.GetLogger().Debug("react: model requested tools", "count", len(reqs))
			agent.EmitProgress(chans, "🔍 分析问题并调用工具中...\n")
			if ra.compiler != nil {
				if err := ra.execCanonicalTools(ctx, state, s, reqs); err != nil {
					return false, err
				}
				return false, nil
			}
			message, err := ra.execTools(ctx, history, s, reqs)
			if err != nil {
				return false, err
			}
			// Legacy HistoryMemory callers may run without interaction state.
			if state != nil {
				state.messages = append(state.messages, message)
			}
			return false, nil
		}
	}
	answer := resp.Text()
	if answer == "" {
		if !forceAnswer {
			runtime.GetLogger().Warn("react: empty model response, retrying", "iteration", s.Iteration)
			return false, nil
		}
		runtime.GetLogger().Warn("react: empty forced answer, using fallback")
		answer = fallbackAnswer
	}
	s.FinalAnswer = answer
	if err := ra.finish(ctx, chans, history, s, turnID, answer); err != nil {
		return false, err
	}
	return true, nil
}

// execTools runs every requested tool under its own timeout and records the
// results into history as a model message so the next iteration can read them.
// A failed tool degrades (its error is recorded as the tool's output) rather
// than aborting the interaction, so the model can still answer from whatever
// other tools returned.
func (ra *ReActAgent) execTools(ctx context.Context, history *memory.HistoryMemory, s *interactionTrace, reqs []*ai.ToolRequest) (*ai.Message, error) {
	var parts []*ai.Part
	for _, req := range reqs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		output, err := func() (toolOutput toolEngine.ToolOutput, callErr error) {
			tctx, cancel := withTimeout(ctx, ra.toolTimeouts.For(req.Name))
			defer cancel()
			return ra.executeToolCall(tctx, s, req)
		}()
		if err != nil {
			s.Degraded = true
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		outputJSON, err := json.Marshal(output)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal output: %w", err)
		}
		parts = append(parts, ai.NewJSONPart(string(outputJSON)))
	}
	runtime.GetLogger().Debug("react: recorded tool results", "count", len(parts))
	// Compatibility representation for older in-process callers only. The
	// production Compiler path uses canonical batches and native SDK pairing.
	message := ai.NewMessage(ai.RoleModel, nil, parts...)
	if ra.messageStore != nil {
		turnID, _ := ctx.Value(turnIDContextKey).(uint64)
		access, err := security.AccessContextFromContext(ctx)
		if err != nil {
			return nil, err
		}
		persistCtx, cancel := persistenceContext(ctx)
		defer cancel()
		if err := ra.messageStore.AddHistoryToTurn(persistCtx, access, s.Session, turnID, message); err != nil {
			return nil, fmt.Errorf("failed to record tool output: %w", err)
		}
	} else {
		history.AddHistory(s.Session, message)
	}
	return message, nil
}

// finish records the answer into history and streams it to the user, closing the
// content block exactly once.

func (ra *ReActAgent) finish(ctx context.Context, chans *agent.Channels, history *memory.HistoryMemory, s *interactionTrace, turnID uint64, answer string) error {
	if answer != "" {
		message := ai.NewMessage(ai.RoleModel, nil, ai.NewTextPart(answer))
		if ra.messageStore != nil {
			access, err := security.AccessContextFromContext(ctx)
			if err != nil {
				return err
			}
			persistCtx, cancel := persistenceContext(ctx)
			persistErr := ra.messageStore.AddHistoryToTurn(persistCtx, access, s.Session, turnID, message)
			cancel()
			if persistErr != nil {
				// The answer was produced, so hiding it from the user because the
				// store was unhealthy is the wrong trade. Returning an error here
				// discards the answer that is about to be streamed below.
				//
				// The interaction degrades instead: the answer still reaches the
				// user, the turn is closed by the caller, and the rest of the
				// conversation is kept. Only this turn's history is missing.
				// The degradation is flagged so hooks and usage auditing can tell
				// this interaction apart from a fully persisted one.
				s.Degraded = true
				runtime.GetLogger().Error("react: failed to persist final answer",
					"session_id", s.Session, "turn_id", turnID, "error_type", hooks.ErrorType(persistErr))
				// Keep the conversation structurally complete: record a short
				// placeholder as the assistant's reply so the next context window
				// does not end on an unanswered user turn. It gets its own write
				// budget, and failing again is not fatal - the answer is already
				// on its way to the user.
				placeholderCtx, cancelPlaceholder := persistenceContext(ctx)
				placeholder := ai.NewMessage(ai.RoleModel, nil, ai.NewTextPart(answerPersistFailurePlaceholder))
				placeholderErr := ra.messageStore.AddHistoryToTurn(placeholderCtx, access, s.Session, turnID, placeholder)
				cancelPlaceholder()
				if placeholderErr != nil {
					runtime.GetLogger().Error("react: failed to persist the answer placeholder",
						"session_id", s.Session, "turn_id", turnID, "error_type", hooks.ErrorType(placeholderErr))
				}
			}
		} else {
			history.AddHistory(s.Session, message)
		}
	}
	if chans == nil {
		return nil
	}
	if answer != "" {
		chans.Send(schema.NewStreamFeedback(answer + "\n"))
	}
	chans.Send(schema.StreamEnd())
	return nil
}

// historyFromCtx pulls the session-scoped history out of ctx.
func historyFromCtx(ctx context.Context) (*memory.HistoryMemory, string, error) {
	history, ok := ctx.Value(memory.ChatHistoryKey).(*memory.HistoryMemory)
	if !ok {
		return nil, "", fmt.Errorf("failed to get history from context")
	}
	sessionID, ok := ctx.Value(memory.SessionIDKey).(string)
	if !ok || sessionID == "" {
		return nil, "", fmt.Errorf("session id not found in context")
	}
	return history, sessionID, nil
}

func sessionIDFromCtx(ctx context.Context) (string, error) {
	if sessionID, ok := ctx.Value(sessionIDContextKey).(string); ok && sessionID != "" {
		return sessionID, nil
	}
	if sessionID, ok := ctx.Value(memory.SessionIDKey).(string); ok && sessionID != "" {
		return sessionID, nil
	}
	return "", fmt.Errorf("session id not found in context")
}

// persistenceContext returns a fresh bounded context for a single Store write.
// Each write gets its own budget: an interaction may legally outlive the
// 30-second write timeout in a long model/tool loop, and reusing one deadline
// created at interaction start would drop later writes (including the answer).
func persistenceContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), persistenceTimeout)
}

// withTimeout wraps ctx with a deadline when timeout > 0; otherwise it returns
// ctx unchanged with a no-op cancel so callers can defer unconditionally.
func withTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

// toolTimeoutResolver resolves a tool's execution timeout by name, falling back
// to the shared default when a tool has no explicit per-tool override.
type toolTimeoutResolver struct {
	def     time.Duration
	perTool map[string]time.Duration
}

func newToolTimeoutResolver(defSeconds int, overrideSeconds map[string]int) toolTimeoutResolver {
	perTool := make(map[string]time.Duration, len(overrideSeconds))
	for name, s := range overrideSeconds {
		perTool[name] = time.Duration(s) * time.Second
	}
	return toolTimeoutResolver{
		def:     time.Duration(defSeconds) * time.Second,
		perTool: perTool,
	}
}

func (r toolTimeoutResolver) For(name string) time.Duration {
	if d, ok := r.perTool[name]; ok {
		return d
	}
	return r.def
}
