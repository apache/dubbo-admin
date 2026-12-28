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
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"dubbo-admin-ai/component/agent"
	compcontext "dubbo-admin-ai/component/context"
	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/memory/summary"
	rt "dubbo-admin-ai/runtime"
	"dubbo-admin-ai/schema"
	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

// ReActAgent is a ReAct-strategy agent: each interaction runs a single
// reason-and-act loop, bounded by maxIterations, until the model answers without
// requesting tools (or the budget is exhausted and the tool-less answer prompt
// forces a reply). A single agent is safe for concurrent interactions — all
// per-interaction state lives in the Channels/history reached through Interact,
// not on the agent.
type ReActAgent struct {
	memoryStore      conversationstore.ExplicitMemoryStore
	summaryService   *summary.Service
	summaryStore     conversationstore.SummaryStore
	summaryCompiler  *compcontext.Compiler
	compiler         *compcontext.Compiler
	compilationStore conversationstore.CompilationStore
	compilerSpec     AgentSpec
	templateRef      string
	templateWarnings *templateWarningSet
	compiledTools    []compcontext.Tool
	registry         *genkit.Genkit
	memoryCtx        context.Context
	messageStore     conversationstore.MessageStore

	actPrompt    ai.Prompt // reasons with tools available (native function calling)
	answerPrompt ai.Prompt // tool-less; forces a final answer when the budget is exhausted
	toolTimeouts toolTimeoutResolver
	hookManager  *hooks.Manager
	model        string

	maxIterations      int
	contextWindowTurns int
	callTimeout        time.Duration
	bufferSize         int
	lifecycleMu        sync.Mutex
	stopping           bool
	active             map[string]context.CancelFunc
	activeWG           sync.WaitGroup
}

var interactionSequence atomic.Uint64

var ErrAgentStopping = errors.New("agent is stopping")

// persistenceTimeout bounds each individual persistence write. It is a var
// rather than a const so tests can shrink the budget and exercise interactions
// that outlive it without sleeping 30s; production never mutates it.
var persistenceTimeout = 30 * time.Second

const maxTemplateWarnings = 4096

// templateWarningSet logs a pinned-identity mismatch once per Session/ref while
// bounding memory for long-running processes.
type templateWarningSet struct {
	mu    sync.Mutex
	seen  map[string]struct{}
	order []string
}

func (w *templateWarningSet) first(key string) bool {
	if w == nil {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.seen[key]; ok {
		return false
	}
	if len(w.order) >= maxTemplateWarnings {
		delete(w.seen, w.order[0])
		w.order = w.order[1:]
	}
	w.seen[key] = struct{}{}
	w.order = append(w.order, key)
	return true
}

type interactionState struct {
	matchContext  conversationstore.MatchContext
	usedMemory    []conversationstore.MemoryDependency
	summaryResult summary.Result
	turns         []conversationstore.TurnContext
	sessionTenant string
	sessionOwner  string
	recovery      conversationstore.ToolRecovery
	templateRef   string
	allowedTools  map[string]bool
	access        security.AccessContext
	turnID        uint64
	interactionID string
	prepared      bool
	messages      []*ai.Message
}

// NewReActAgent retains the old constructor signature for callers migrating to
// explicit conversation storage. Model calls now require NewReActAgentWithStore.
func NewReActAgent(g *genkit.Genkit, spec *AgentSpec, toolTimeouts toolTimeoutResolver, hookManager *hooks.Manager, toolRefs []ai.ToolRef) (*ReActAgent, error) {
	return NewReActAgentWithStore(g, nil, spec, toolTimeouts, hookManager, toolRefs)
}

// NewReActAgentWithStore shares conversation storage with memory and tools.
func NewReActAgentWithStore(g *genkit.Genkit, messageStore conversationstore.MessageStore, spec *AgentSpec, toolTimeouts toolTimeoutResolver, hookManager *hooks.Manager, toolRefs []ai.ToolRef) (*ReActAgent, error) {
	if messageStore == nil {
		return nil, fmt.Errorf("conversation store is required; use NewReActAgentWithStore")
	}
	if spec == nil {
		return nil, fmt.Errorf("agent specification required")
	}
	copySpec := *spec
	copySpec.ApplyDefaults()
	spec = &copySpec
	contextWindowTurns := spec.ContextWindowTurns
	if contextWindowTurns <= 0 {
		contextWindowTurns = defaultContextWindowTurns
	}
	ra := &ReActAgent{
		registry:           g,
		messageStore:       messageStore,
		toolTimeouts:       toolTimeouts,
		hookManager:        hookManager,
		model:              spec.Model,
		maxIterations:      spec.MaxIterations,
		contextWindowTurns: contextWindowTurns,
		callTimeout:        time.Duration(spec.Timeout) * time.Second,
		bufferSize:         max(spec.ChannelBufferSize, 1),
		templateWarnings:   &templateWarningSet{seen: map[string]struct{}{}},
	}

	var ok bool
	ra.compilationStore, ok = messageStore.(conversationstore.CompilationStore)
	if !ok {
		return nil, fmt.Errorf("conversation store does not support context compilation")
	}
	if err := ra.initCompiler(spec, toolRefs); err != nil {
		return nil, err
	}
	if err := ra.initSummary(spec); err != nil {
		return nil, err
	}
	if err := ra.initMemory(spec); err != nil {
		return nil, err
	}
	return ra, nil
}

// Interact runs one interaction asynchronously and returns immediately with the
// Channels the caller streams from. The loop, final answer emission, and channel
// close all happen on a background goroutine; the caller owns draining Channels.
func (ra *ReActAgent) Interact(parent context.Context, input *schema.UserInput, sessionID string) *agent.Channels {
	chans := agent.NewChannels(max(ra.bufferSize, 1))
	interactionID := fmt.Sprintf("interaction-%d", interactionSequence.Add(1))
	if prepared, ok := conversationstore.PreparedInteractionFromContext(parent); ok {
		interactionID = prepared.InteractionID
	}
	interactionCtx, ok := ra.beginInteraction(parent, interactionID)
	if !ok {
		ra.failPreparedInteraction(parent, sessionID)
		chans.ErrorChan <- ErrAgentStopping
		chans.Close()
		return chans
	}
	interactionStartedAt := time.Now()
	interactionCtx = context.WithValue(interactionCtx, interactionTraceIDContextKey, interactionID)
	interactionCtx = emitHook(ra.hookManager, interactionCtx, hooks.State{
		Event:         hooks.EventInteractionStart,
		InteractionID: interactionID,
		SessionID:     sessionID,
		Iteration:     0,
		StartedAt:     interactionStartedAt,
	})
	chans.SetTraceID(hooks.TraceIDFromContext(interactionCtx))
	go func() {
		defer ra.finishInteraction(interactionID)
		_, hasPreparedInteraction := conversationstore.PreparedInteractionFromContext(interactionCtx)
		preparedNeedsCleanup := hasPreparedInteraction
		defer func() {
			if preparedNeedsCleanup {
				ra.failPreparedInteraction(interactionCtx, sessionID)
			}
		}()
		var (
			interactionState *interactionTrace
			interactionErr   error
		)
		defer func() {
			endedAt := time.Now()
			if recovered := recover(); recovered != nil {
				rt.GetLogger().Error("agent interaction panicked", "panic_type", fmt.Sprintf("%T", recovered))
				interactionErr = errors.New("agent interaction panicked")
				chans.ErrorChan <- interactionErr
			}

			// Emit specialized events before the final interaction.end
			if interactionErr != nil {
				errorEvent := hooks.EventInteractionError
				if errors.Is(interactionErr, context.Canceled) {
					errorEvent = hooks.EventInteractionCancel
				}
				errorState := hooks.State{
					Event:         errorEvent,
					InteractionID: interactionID,
					SessionID:     sessionID,
					Error:         hooks.ErrorMessage(interactionErr),
					ErrorType:     hooks.ErrorType(interactionErr),
					StartedAt:     interactionStartedAt,
					EndedAt:       endedAt,
				}
				if interactionState != nil && interactionState.Usage != nil {
					errorState.InputTokens = interactionState.Usage.InputTokens
					errorState.OutputTokens = interactionState.Usage.OutputTokens
					errorState.TotalTokens = interactionState.Usage.TotalTokens
				}
				emitHook(ra.hookManager, interactionCtx, errorState)
			} else if interactionState != nil && (interactionState.FallbackUsed || interactionState.Degraded) {
				// Emit degrade event if fallback was used or any tool degraded
				degradeState := hooks.State{
					Event:          hooks.EventInteractionDegrade,
					InteractionID:  interactionID,
					SessionID:      sessionID,
					FallbackUsed:   interactionState.FallbackUsed,
					FallbackReason: interactionState.FallbackReason,
					Degraded:       interactionState.Degraded,
					StartedAt:      interactionStartedAt,
					EndedAt:        endedAt,
				}
				if interactionState.Usage != nil {
					degradeState.InputTokens = interactionState.Usage.InputTokens
					degradeState.OutputTokens = interactionState.Usage.OutputTokens
					degradeState.TotalTokens = interactionState.Usage.TotalTokens
				}
				emitHook(ra.hookManager, interactionCtx, degradeState)
			}

			endState := hooks.State{
				Event:         hooks.EventInteractionEnd,
				InteractionID: interactionID,
				SessionID:     sessionID,
				Error:         hooks.ErrorMessage(interactionErr),
				ErrorType:     hooks.ErrorType(interactionErr),
				StartedAt:     interactionStartedAt,
				EndedAt:       endedAt,
			}
			if interactionState != nil && interactionState.Usage != nil {
				endState.InputTokens = interactionState.Usage.InputTokens
				endState.OutputTokens = interactionState.Usage.OutputTokens
				endState.TotalTokens = interactionState.Usage.TotalTokens
			}
			emitHook(ra.hookManager, interactionCtx, endState)
			chans.Close()
		}()

		ctx, state, err := ra.newInteraction(interactionCtx, input, sessionID)
		if err != nil {
			interactionErr = err
			chans.ErrorChan <- err
			return
		}
		completed := false
		defer func() {
			if ra.messageStore != nil && !completed {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(interactionCtx), persistenceTimeout)
				var abortErr error
				if state.prepared {
					abortErr = ra.messageStore.FailInteraction(cleanupCtx, state.access, sessionID, state.interactionID, state.turnID)
				} else {
					abortErr = ra.messageStore.AbortTurnForTurn(cleanupCtx, state.access, sessionID, state.turnID)
				}
				if abortErr != nil && !errors.Is(abortErr, conversationstore.ErrTurnNotFound) {
					rt.GetLogger().Error("Failed to abort AI interaction turn", "session_id", sessionID, "turn_id", state.turnID, "error_type", hooks.ErrorType(abortErr))
				}
				cancel()
			}
		}()
		preparedNeedsCleanup = false

		interactionState = &interactionTrace{
			InteractionID: interactionID, Session: sessionID,
			Model: ra.model, hookManager: ra.hookManager, Usage: &ai.GenerationUsage{},
		}
		usage, err := ra.run(ctx, chans, state, interactionState)
		if err != nil {
			interactionErr = err
			chans.ErrorChan <- err
			return
		}
		if ra.messageStore != nil {
			persistCtx, persistCancel := persistenceContext(ctx)
			var completeErr error
			switch {
			case interactionState.FinalAnswerPersistenceFailed && !state.prepared:
				// A legacy Turn has no Interaction.Result fallback. Abort its partial
				// history so the next request cannot inherit consecutive user messages.
				completeErr = ra.messageStore.AbortTurnForTurn(persistCtx, state.access, sessionID, state.turnID)
			case state.prepared:
				if interactionState.FinalAnswerPersistenceFailed {
					persistCtx = conversationstore.WithFinalAnswerRepair(persistCtx)
				}
				completeErr = ra.messageStore.CompleteInteraction(persistCtx, state.access, sessionID, state.interactionID, state.turnID, interactionState.FinalAnswer)
			default:
				completeErr = ra.messageStore.NextTurnForTurn(persistCtx, state.access, sessionID, state.turnID)
			}
			persistCancel()
			if completeErr != nil {
				if errors.Is(completeErr, conversationstore.ErrTurnLimitReached) {
					// The session is full, and that is the user's to act on:
					// they have to start a new session. This is the one close
					// failure that still has to reach them.
					interactionErr = fmt.Errorf("failed to complete turn: %w", completeErr)
					chans.ErrorChan <- interactionErr
					return
				}
				// The answer was already produced and queued on UserRespChan, so
				// this failure is bookkeeping, not a lost answer. It is not
				// reported on ErrorChan: the SSE consumer selects over both
				// channels and Go picks a ready case at random, so the error
				// could pre-empt the queued answer and the user would see the
				// failure instead of the reply they already got.
				//
				// The turn is aborted by the deferred cleanup, and that is
				// deliberate. A session allows one active turn at a time -
				// BeginTurn returns ErrSessionBusy while one is open - so a turn
				// that is never closed would lock the session for good and
				// every later question in it would fail. Aborting gives up this
				// turn's history (the gorm store deletes its messages), but the
				// session stays usable and the answer still reaches the user.
				//
				// The degradation is flagged so hooks and usage auditing can tell
				// this interaction apart from one whose history was kept.
				interactionState.Degraded = true
				if interactionState.DegradationReason == "" {
					interactionState.DegradationReason = schema.DegradationReasonPersistenceUnavailable
				}
				if interactionState.FallbackReason == "" {
					interactionState.FallbackReason = schema.DegradationReasonPersistenceUnavailable
				}
				if interactionState.FinalAnswerPersistenceFailed {
					rt.GetLogger().Error("Failed to finalize turn after final answer persistence failure",
						"session_id", sessionID, "turn_id", state.turnID, "error_type", hooks.ErrorType(completeErr))
				} else {
					rt.GetLogger().Error("react: failed to close turn, aborting the turn to keep the session usable",
						"session_id", sessionID, "turn_id", state.turnID, "error_type", hooks.ErrorType(completeErr))
				}
			} else {
				completed = true
			}
		} else if history, ok := ctx.Value(memory.ChatHistoryKey).(*memory.HistoryMemory); ok {
			history.NextTurn(sessionID)
		}
		if usage == nil {
			usage = &ai.GenerationUsage{}
		}
		final := &schema.Observation{UsageInfo: usage}
		if interactionState.Degraded {
			final.Degraded = true
		}
		if interactionState.FinalAnswerPersistenceFailed || interactionState.DegradationReason != "" {
			final.Degraded = true
			final.DegradationReason = interactionState.DegradationReason
			if final.DegradationReason == "" {
				final.DegradationReason = schema.DegradationReasonPersistenceUnavailable
			}
		}
		chans.Send(schema.StreamFinal(final))

	}()
	return chans
}

func (ra *ReActAgent) failPreparedInteraction(parent context.Context, sessionID string) {
	if ra.messageStore == nil {
		return
	}
	prepared, ok := conversationstore.PreparedInteractionFromContext(parent)
	if !ok || prepared.Replayed {
		return
	}
	access, err := security.AccessContextFromContext(parent)
	if err != nil {
		rt.GetLogger().Error("Failed to resolve access for prepared interaction cleanup", "session_id", sessionID, "interaction_id", prepared.InteractionID, "error_type", hooks.ErrorType(err))
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), persistenceTimeout)
	defer cancel()
	if err := ra.messageStore.FailInteraction(cleanupCtx, access, sessionID, prepared.InteractionID, prepared.TurnID); err != nil && !errors.Is(err, conversationstore.ErrTurnNotFound) {
		rt.GetLogger().Error("Failed to release rejected prepared interaction", "session_id", sessionID, "interaction_id", prepared.InteractionID, "error_type", hooks.ErrorType(err))
	}
}

func (ra *ReActAgent) beginInteraction(parent context.Context, interactionID string) (context.Context, bool) {
	if parent == nil {
		parent = context.Background()
	}
	ra.lifecycleMu.Lock()
	defer ra.lifecycleMu.Unlock()
	if ra.stopping {
		return nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	if ra.active == nil {
		ra.active = make(map[string]context.CancelFunc)
	}
	ra.active[interactionID] = cancel
	ra.activeWG.Add(1)
	return ctx, true
}

func (ra *ReActAgent) finishInteraction(interactionID string) {
	ra.lifecycleMu.Lock()
	cancel := ra.active[interactionID]
	delete(ra.active, interactionID)
	ra.lifecycleMu.Unlock()
	if cancel != nil {
		cancel()
	}
	ra.activeWG.Done()
}

// Stop prevents new interactions, cancels active work, and waits until all
// interaction end hooks have run. Runtime shutdown calls this before stopping
// the hooks component, so the tracer provider can flush every tail span.
func (ra *ReActAgent) Stop() {
	ra.lifecycleMu.Lock()
	ra.stopping = true
	cancels := make([]context.CancelFunc, 0, len(ra.active))
	for _, cancel := range ra.active {
		cancels = append(cancels, cancel)
	}
	ra.lifecycleMu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	ra.activeWG.Wait()
}

// newInteraction records the user input and returns a session-scoped context
// plus the interaction's turn/persistence state.
func (ra *ReActAgent) newInteraction(parent context.Context, input *schema.UserInput, sessionID string) (context.Context, *interactionState, error) {
	if parent == nil {
		parent = context.Background()
	}
	if input == nil {
		return nil, nil, errors.New("nil input")
	}
	match, matchErr := conversationstore.NormalizeMatchContext(input.MatchContext)
	if matchErr != nil {
		return nil, nil, matchErr
	}
	if ra.messageStore != nil {
		access, err := security.AccessContextFromContext(parent)
		if err != nil {
			return nil, nil, err
		}
		prepared, isPrepared := conversationstore.PreparedInteractionFromContext(parent)
		var turnID uint64
		var interactionID string
		if isPrepared {
			turnID = prepared.TurnID
			interactionID = prepared.InteractionID
		} else {
			// Opening the turn is a store call too, so it takes its own budget.
			// Without one a stalled store holds the interaction for as long as
			// the caller is willing to wait. It keeps the parent's cancellation
			// so Agent Stop() can still unblock a stalled store during shutdown.
			beginCtx, cancelBegin := context.WithTimeout(parent, persistenceTimeout)
			turnID, err = ra.messageStore.BeginTurn(beginCtx, access, sessionID)
			cancelBegin()
			if err != nil {
				return nil, nil, fmt.Errorf("failed to begin turn: %w", err)
			}
		}
		// The user message is a write too, so it takes its own budget. Without
		// one a stalled store holds the interaction for as long as the caller
		// is willing to wait. It keeps the parent's cancellation so Stop() can
		// unblock it without waiting out the persistence budget.
		writeCtx, cancelWrite := context.WithTimeout(parent, persistenceTimeout)
		writeErr := ra.messageStore.AddHistoryToTurn(writeCtx, access, sessionID, turnID, ai.NewUserMessage(ai.NewTextPart(input.Content)))
		cancelWrite()
		if writeErr != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), persistenceTimeout)
			var abortErr error
			if isPrepared {
				abortErr = ra.messageStore.FailInteraction(cleanupCtx, access, sessionID, interactionID, turnID)
			} else {
				abortErr = ra.messageStore.AbortTurnForTurn(cleanupCtx, access, sessionID, turnID)
			}
			cancel()
			if abortErr != nil && !errors.Is(abortErr, conversationstore.ErrTurnNotFound) {
				return nil, nil, fmt.Errorf("failed to record user message: %w (also failed to abort turn: %v)", writeErr, abortErr)
			}
			return nil, nil, fmt.Errorf("failed to record user message: %w", writeErr)
		}
		var messages []*ai.Message
		if ra.compiler == nil {
			// Loading the context window is a store call as well, so it takes its own
			// budget instead of inheriting the caller's. It still honors parent
			// cancellation so Stop() can interrupt shutdown promptly.
			windowCtx, cancelWindow := context.WithTimeout(parent, persistenceTimeout)
			messages, err = ra.messageStore.ContextWindowForTurn(windowCtx, access, sessionID, turnID, ra.contextWindowTurns)
			cancelWindow()
		}
		if err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), persistenceTimeout)
			var abortErr error
			if isPrepared {
				abortErr = ra.messageStore.FailInteraction(cleanupCtx, access, sessionID, interactionID, turnID)
			} else {
				abortErr = ra.messageStore.AbortTurnForTurn(cleanupCtx, access, sessionID, turnID)
			}
			cancel()
			if abortErr != nil && !errors.Is(abortErr, conversationstore.ErrTurnNotFound) {
				return nil, nil, fmt.Errorf("failed to load conversation context: %w (also failed to abort turn: %v)", err, abortErr)
			}
			return nil, nil, fmt.Errorf("failed to load conversation context: %w", err)
		}
		state := &interactionState{access: access, turnID: turnID, interactionID: interactionID, prepared: isPrepared, messages: messages}
		state.matchContext = match
		if ra.compiler != nil {
			state.templateRef, err = ra.compilationStore.PinTemplate(parent, access, sessionID, ra.templateRef)
			if err == nil && state.templateRef != ra.templateRef && ra.templateWarnings.first(sessionID+"\x00"+state.templateRef) {
				// A pinned older identity still needs its exact archive; make the
				// otherwise silent reference change observable to operators once
				// per Session/ref instead of on every interaction.
				rt.GetLogger().Warn("session pinned to a different template identity",
					"session_id", sessionID, "pinned_template_ref", state.templateRef, "current_template_ref", ra.templateRef)
			}
			if err == nil {
				limit := ra.contextWindowTurns
				if ra.compilerSpec.ContextCompilerMode == "minimal" {
					limit = 0
				}
				state.turns, err = ra.compilationStore.ContextTurns(parent, access, sessionID, turnID, limit, ra.compilerSpec.MaxCollectBytes)
				if err == nil && len(state.turns) > 0 {
					state.sessionTenant = state.turns[0].TenantID
					state.sessionOwner = state.turns[0].OwnerID
					if !access.CanAccessOwner(state.sessionTenant, state.sessionOwner) {
						err = security.ErrResourceNotAccessible
					}
				}
			}
			if err == nil {
				state.recovery, err = ra.compilationStore.RecoveryToolBatches(parent, access, sessionID, turnID, conversationstore.MaxRecoveryToolBatches, min(conversationstore.MaxToolBatchBytes, ra.compilerSpec.MaxCollectBytes))
			}
			if err == nil && ra.summaryService != nil && ra.compilerSpec.ContextCompilerMode != "minimal" {
				summaryInteractionID := interactionID
				if summaryInteractionID == "" {
					summaryInteractionID, _ = parent.Value(interactionTraceIDContextKey).(string)
				}
				if summaryInteractionID == "" {
					summaryInteractionID = fmt.Sprintf("turn:%s:%d", sessionID, turnID)
				}
				// Reject mandatory overflow before spending even an auxiliary model call.
				var preflight *compcontext.CompiledRequest
				preflight, err = ra.compile(parent, state, &interactionTrace{Session: sessionID, InteractionID: summaryInteractionID}, ra.maxIterations <= 1)
				if err == nil {
					keep := ra.contextWindowTurns
					included := 0
					omitted := false
					for _, d := range preflight.Report.Decisions {
						if d.SourceID == "history" {
							if d.Status == "omitted" || d.Status == "rejected" {
								omitted = true
							} else {
								included++
							}
						}
					}
					if omitted {
						keep = min(keep, included)
					}
					state.summaryResult, err = ra.summaryService.Advance(parent, access, sessionID, summaryInteractionID, turnID, keep)
				}
			}
			if err != nil {
				if errors.Is(err, conversationstore.ErrResourceExhausted) {
					err = fmt.Errorf("%w: bounded context snapshot", compcontext.ErrMandatoryBudget)
				}
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), persistenceTimeout)
				if isPrepared {
					_ = ra.messageStore.FailInteraction(cleanupCtx, access, sessionID, interactionID, turnID)
				} else {
					_ = ra.messageStore.AbortTurnForTurn(cleanupCtx, access, sessionID, turnID)
				}
				cancel()
				return nil, nil, err
			}
		}
		ctx := context.WithValue(parent, sessionIDContextKey, sessionID)
		ctx = context.WithValue(ctx, turnIDContextKey, turnID)
		return ctx, state, nil
	}

	// Compatibility path for callers that construct ReActAgent directly in tests.
	if ra.memoryCtx == nil {
		ra.memoryCtx = memory.NewMemoryContext(memory.ChatHistoryKey)
	}
	history, err := memory.GetHistoryMemory(ra.memoryCtx, memory.ChatHistoryKey)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get history from context: %w", err)
	}

	// Record the user's message as plain text. The session id travels via
	// context (memory.SessionIDKey), so there is no need to wrap the input in a
	// JSON envelope the model would otherwise have to read through.
	history.AddHistory(sessionID, ai.NewUserMessage(ai.NewTextPart(input.Content)))

	ctx := context.WithValue(parent, memory.ChatHistoryKey, history)
	ctx = context.WithValue(ctx, memory.SessionIDKey, sessionID)
	return ctx, &interactionState{}, nil
}

type contextKey string

const (
	interactionTraceIDContextKey contextKey = "interaction_trace_id"
	sessionIDContextKey          contextKey = "session"
	turnIDContextKey             contextKey = "turn"
)

// GetMemory returns the agent's chat history store, or nil if it cannot be
// resolved from the agent's memory context.
func (ra *ReActAgent) GetMemory() *memory.HistoryMemory {
	if ra.memoryCtx == nil {
		return nil
	}
	h, err := memory.GetHistoryMemory(ra.memoryCtx, memory.ChatHistoryKey)
	if err != nil {
		return nil
	}
	return h
}
