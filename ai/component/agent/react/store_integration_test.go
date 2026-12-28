// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements.  See the NOTICE file distributed with
// this work for additional information regarding copyright ownership.
// The ASF licenses this file to You under the Apache License, Version 2.0
// (the "License"); you may not use this file except in compliance with
// the License.  You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package react

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dubbo-admin-ai/component/agent"
	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/schema"
	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
	memorystore "dubbo-admin-ai/store/memory"
	"dubbo-admin-ai/testutils"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
)

type trackingContextStore struct {
	conversationstore.Store
	calls atomic.Int32
	fail  error
}

type failingMessageStore struct {
	conversationstore.Store
	addCalls int
	failOn   int
}

type persistentFinalAnswerFailureStore struct {
	conversationstore.Store
	addCalls int
}

func (s *persistentFinalAnswerFailureStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	s.addCalls++
	if s.addCalls == 2 {
		return errors.New("injected persistent history write failure")
	}
	return s.Store.AddHistoryToTurn(ctx, access, sessionID, turnID, messages...)
}

func (s *persistentFinalAnswerFailureStore) CompleteInteraction(context.Context, security.AccessContext, string, string, uint64, string) error {
	return errors.New("injected completion failure")
}

func (s *persistentFinalAnswerFailureStore) AbortTurnForTurn(context.Context, security.AccessContext, string, uint64) error {
	return errors.New("injected abort failure")
}

func (s *persistentFinalAnswerFailureStore) FailInteraction(context.Context, security.AccessContext, string, string, uint64) error {
	return errors.New("injected cleanup failure")
}

func (s *failingMessageStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	s.addCalls++
	if s.addCalls == s.failOn {
		return errors.New("injected history write failure")
	}
	return s.Store.AddHistoryToTurn(ctx, access, sessionID, turnID, messages...)
}

func (s *trackingContextStore) ContextWindowForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, completedLimit int) ([]*ai.Message, error) {
	s.calls.Add(1)
	if s.fail != nil {
		return nil, s.fail
	}
	return s.Store.ContextWindowForTurn(ctx, access, sessionID, turnID, completedLimit)
}

func TestInteractPersistsAndFinalizesTurn(t *testing.T) {
	store := memorystore.NewMemoryStore(2)
	now := time.Now()
	access := testutils.TestAccess()
	if err := store.Create(context.Background(), access, testutils.TestSession("store-agent-session", now)); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("persisted answer")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	ctx := testutils.ContextWithTestAccess(context.Background())
	channels := ra.Interact(ctx, &schema.UserInput{Content: "hello"}, "store-agent-session")
	for {
		select {
		case <-channels.UserRespChan:
		case <-channels.Done():
			goto done
		}
	}

done:
	messages, err := store.AllMemory(context.Background(), access, "store-agent-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("persisted message count = %d, want user and model messages", len(messages))
	}
}

func TestNewInteractionBuildsStableContextSnapshot(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	store := memorystore.NewMemoryStore(10)
	createAgentSession(t, store, "snapshot-session")

	completed, err := store.BeginTurn(ctx, access, "snapshot-session")
	if err != nil {
		t.Fatalf("BeginTurn(completed) error = %v", err)
	}
	if err := store.AddHistoryToTurn(ctx, access, "snapshot-session", completed,
		ai.NewUserTextMessage("first question"), ai.NewModelTextMessage("first answer")); err != nil {
		t.Fatalf("AddHistoryToTurn(completed) error = %v", err)
	}
	if err := store.NextTurnForTurn(ctx, access, "snapshot-session", completed); err != nil {
		t.Fatalf("NextTurnForTurn(completed) error = %v", err)
	}

	ra := &ReActAgent{messageStore: store, contextWindowTurns: 5}
	_, state, err := ra.newInteraction(ctx, &schema.UserInput{Content: "follow-up"}, "snapshot-session")
	if err != nil {
		t.Fatalf("newInteraction() error = %v", err)
	}
	defer func() { _ = store.AbortTurnForTurn(context.Background(), access, "snapshot-session", state.turnID) }()

	if got, want := messageTextList(state.messages), []string{"first question", "first answer", "follow-up"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("context snapshot = %v, want %v", got, want)
	}
	if err := store.NextTurnForTurn(ctx, access, "snapshot-session", state.turnID); err != nil {
		t.Fatalf("NextTurnForTurn(snapshot) error = %v", err)
	}

	other, err := store.BeginTurn(ctx, access, "snapshot-session")
	if err != nil {
		t.Fatalf("BeginTurn(other) error = %v", err)
	}
	if err := store.AddHistoryToTurn(ctx, access, "snapshot-session", other, ai.NewUserTextMessage("later turn")); err != nil {
		t.Fatalf("AddHistoryToTurn(other) error = %v", err)
	}
	if err := store.NextTurnForTurn(ctx, access, "snapshot-session", other); err != nil {
		t.Fatalf("NextTurnForTurn(other) error = %v", err)
	}
	if got := messageTextList(state.messages); strings.Contains(strings.Join(got, " "), "later turn") {
		t.Fatalf("interaction snapshot changed after another turn completed: %v", got)
	}
}

func TestRunAppendsToolOutputToContextSnapshotWithoutReloading(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	baseStore := memorystore.NewMemoryStore(10)
	createAgentSession(t, baseStore, "tool-snapshot-session")
	store := &trackingContextStore{Store: baseStore}

	g := genkit.Init(ctx)
	genkit.DefineTool(g, "snapshot_tool", "returns snapshot evidence", func(ctx *ai.ToolContext, input map[string]any) (map[string]any, error) {
		return map[string]any{"tool_name": "snapshot_tool", "summary": "evidence"}, nil
	})
	script := &scriptPrompt{resps: []*ai.ModelResponse{
		toolReqResp("snapshot_tool", map[string]any{}),
		textResp("answer"),
	}}
	ra := &ReActAgent{
		registry:           g,
		messageStore:       store,
		actPrompt:          script,
		answerPrompt:       script,
		toolTimeouts:       newToolTimeoutResolver(defaultToolTimeoutSeconds, nil),
		maxIterations:      2,
		contextWindowTurns: 5,
	}
	var sizes []hooks.ContextSize
	ra.hookManager = hooks.NewManager(nil)
	if err := ra.hookManager.Register(hooks.Registration{
		Events: []hooks.Event{hooks.EventModelCallStart},
		Hook: func(ctx context.Context, state hooks.State) context.Context {
			size, ok := state.ContextSize()
			if !ok {
				t.Error("model call did not supply context size")
			}
			sizes = append(sizes, size)
			return ctx
		},
	}); err != nil {
		t.Fatal(err)
	}
	interactionCtx, state, err := ra.newInteraction(ctx, &schema.UserInput{Content: "use a tool"}, "tool-snapshot-session")
	if err != nil {
		t.Fatalf("newInteraction() error = %v", err)
	}
	defer func() {
		_ = baseStore.AbortTurnForTurn(context.Background(), access, "tool-snapshot-session", state.turnID)
	}()

	if _, err := ra.run(interactionCtx, nil, state, &interactionTrace{}); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if store.calls.Load() != 1 {
		t.Fatalf("context window loaded %d times, want once per interaction", store.calls.Load())
	}
	if len(script.messages) != 2 {
		t.Fatalf("captured %d model message sets, want 2", len(script.messages))
	}
	if got := messageTextList(script.messages[0]); fmt.Sprint(got) != fmt.Sprint([]string{"use a tool"}) {
		t.Fatalf("first model call messages = %v, want initial snapshot", got)
	}
	if got := messageTextList(script.messages[1]); len(got) != 2 || got[0] != "use a tool" || !strings.Contains(got[1], "snapshot_tool") {
		t.Fatalf("second model call messages = %v, want snapshot plus tool output", got)
	}
	if len(state.messages) != 2 || !strings.Contains(state.messages[1].Text(), "snapshot_tool") {
		t.Fatalf("tool output was not appended to context snapshot: %#v", state.messages)
	}
	if len(sizes) != 2 || sizes[0].Messages != 1 || sizes[1].Messages != 2 {
		t.Fatalf("model context sizes = %+v, want one then two messages", sizes)
	}
	if sizes[0].JSONBytes <= 0 || sizes[1].JSONBytes <= sizes[0].JSONBytes || sizes[1].EstimatedTokens <= sizes[0].EstimatedTokens {
		t.Fatalf("tool output did not increase context measurements: %+v", sizes)
	}
}

func TestRunRechecksSessionAccessBeforeNextModelCall(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	baseStore := memorystore.NewMemoryStore(10)
	const sessionID = "revoked-snapshot-session"
	createAgentSession(t, baseStore, sessionID)
	store := &trackingContextStore{Store: baseStore}

	g := genkit.Init(ctx)
	genkit.DefineTool(g, "snapshot_tool", "returns snapshot evidence", func(ctx *ai.ToolContext, input map[string]any) (map[string]any, error) {
		return map[string]any{"tool_name": "snapshot_tool", "summary": "evidence"}, nil
	})
	script := &scriptPrompt{resps: []*ai.ModelResponse{
		toolReqResp("snapshot_tool", map[string]any{}),
		textResp("must not be generated"),
	}}
	manager := hooks.NewManager(nil)
	var deleted bool
	var deleteErr error
	if err := manager.Register(hooks.Registration{
		Events: []hooks.Event{hooks.EventIterationStart},
		Hook: func(ctx context.Context, event hooks.State) context.Context {
			if event.Iteration == 2 {
				// Revoke access after tool output has been persisted, so only the
				// next iteration's access check can prevent another model call.
				deleteErr = baseStore.Delete(ctx, access, sessionID)
				deleted = true
			}
			return ctx
		},
	}); err != nil {
		t.Fatal(err)
	}
	ra := &ReActAgent{
		registry:      g,
		messageStore:  store,
		hookManager:   manager,
		actPrompt:     script,
		answerPrompt:  script,
		toolTimeouts:  newToolTimeoutResolver(defaultToolTimeoutSeconds, nil),
		maxIterations: 2,
	}
	interactionCtx, state, err := ra.newInteraction(ctx, &schema.UserInput{Content: "use a tool"}, sessionID)
	if err != nil {
		t.Fatalf("newInteraction() error = %v", err)
	}
	defer func() { _ = baseStore.AbortTurnForTurn(context.Background(), access, sessionID, state.turnID) }()

	_, err = ra.run(interactionCtx, nil, state, &interactionTrace{})
	if !deleted || deleteErr != nil {
		t.Fatalf("session deletion reached = %v, error = %v", deleted, deleteErr)
	}
	if !errors.Is(err, conversationstore.ErrSessionNotFound) {
		t.Fatalf("run() error = %v, want ErrSessionNotFound", err)
	}
	if script.calls != 1 {
		t.Fatalf("model calls = %d, want 1 before session deletion", script.calls)
	}
	if len(state.messages) != 2 || !strings.Contains(state.messages[1].Text(), "snapshot_tool") {
		t.Fatalf("tool output missing from stable snapshot: %v", messageTextList(state.messages))
	}
	if store.calls.Load() != 1 {
		t.Fatalf("context window loaded %d times, want once per interaction", store.calls.Load())
	}
}

func TestNewInteractionAbortsTurnWhenContextLoadFails(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	baseStore := memorystore.NewMemoryStore(10)
	createAgentSession(t, baseStore, "failed-context-session")
	store := &trackingContextStore{Store: baseStore, fail: errors.New("context unavailable")}
	ra := &ReActAgent{messageStore: store, contextWindowTurns: 5}

	if _, _, err := ra.newInteraction(ctx, &schema.UserInput{Content: "hello"}, "failed-context-session"); err == nil || !strings.Contains(err.Error(), "failed to load conversation context") {
		t.Fatalf("newInteraction() error = %v, want context load failure", err)
	}
	messages, err := baseStore.AllMemory(ctx, access, "failed-context-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("failed context load left turn messages behind: %#v", messages)
	}
}

func TestPreparedInteractionCanRetryAfterContextLoadFails(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	baseStore := memorystore.NewMemoryStore(10)
	const sessionID = "prepared-context-failure"
	createAgentSession(t, baseStore, sessionID)
	prepared, err := baseStore.PrepareInteraction(ctx, access, sessionID, "request", "hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	store := &trackingContextStore{Store: baseStore, fail: errors.New("context unavailable")}
	ra := &ReActAgent{messageStore: store, contextWindowTurns: 5}
	parent := conversationstore.WithPreparedInteraction(ctx, prepared)
	if _, _, err := ra.newInteraction(parent, &schema.UserInput{Content: "hello"}, sessionID); err == nil || !strings.Contains(err.Error(), "failed to load conversation context") {
		t.Fatalf("newInteraction() error = %v, want context load failure", err)
	}
	assertNoStoredMessages(t, baseStore, sessionID)
	retried, err := baseStore.PrepareInteraction(ctx, access, sessionID, "request", "hash", time.Minute)
	if err != nil {
		t.Fatalf("PrepareInteraction(retry) error = %v", err)
	}
	if retried.InteractionID != prepared.InteractionID || retried.TurnID == prepared.TurnID {
		t.Fatalf("retried interaction = %#v, original = %#v", retried, prepared)
	}
	if err := baseStore.FailInteraction(ctx, access, sessionID, retried.InteractionID, retried.TurnID); err != nil {
		t.Fatal(err)
	}
}

func TestInteractAbortsTurnWhenModelCallFails(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	store := memorystore.NewMemoryStore(10)
	createAgentSession(t, store, "model-failure-session")
	script := &scriptPrompt{errs: []error{errors.New("model unavailable")}}
	ra := &ReActAgent{
		registry:           genkit.Init(ctx),
		messageStore:       store,
		actPrompt:          script,
		answerPrompt:       script,
		maxIterations:      1,
		contextWindowTurns: 5,
	}
	consumeInteraction(t, ra.Interact(ctx, &schema.UserInput{Content: "hello"}, "model-failure-session"))
	assertNoStoredMessages(t, store, "model-failure-session")
}

func TestInteractAbortsTurnWhenToolHistoryWriteFails(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	baseStore := memorystore.NewMemoryStore(10)
	createAgentSession(t, baseStore, "tool-write-failure-session")
	store := &failingMessageStore{Store: baseStore, failOn: 2}
	g := genkit.Init(ctx)
	genkit.DefineTool(g, "failing_history_tool", "tool used to test persistence failure", func(ctx *ai.ToolContext, input map[string]any) (map[string]any, error) {
		return map[string]any{"summary": "tool result"}, nil
	})
	script := &scriptPrompt{resps: []*ai.ModelResponse{
		toolReqResp("failing_history_tool", map[string]any{}),
	}}
	ra := &ReActAgent{
		registry:           g,
		messageStore:       store,
		actPrompt:          script,
		answerPrompt:       script,
		maxIterations:      2,
		contextWindowTurns: 5,
		toolTimeouts:       newToolTimeoutResolver(defaultToolTimeoutSeconds, nil),
	}
	consumeInteraction(t, ra.Interact(ctx, &schema.UserInput{Content: "hello"}, "tool-write-failure-session"))
	assertNoStoredMessages(t, baseStore, "tool-write-failure-session")
}

func createAgentSession(t *testing.T, store conversationstore.Store, sessionID string) {
	t.Helper()
	now := time.Now()
	if err := store.Create(context.Background(), testutils.TestAccess(), testutils.TestSession(sessionID, now)); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
}

func messageTextList(messages []*ai.Message) []string {
	result := make([]string, 0, len(messages))
	for _, message := range messages {
		result = append(result, message.Text())
	}
	return result
}

func consumeInteraction(t *testing.T, channels *agent.Channels) {
	t.Helper()
	for {
		select {
		case err := <-channels.ErrorChan:
			if err != nil {
				continue
			}
		case <-channels.UserRespChan:
		case <-channels.Done():
			return
		}
	}
}

func assertNoStoredMessages(t *testing.T, store conversationstore.Store, sessionID string) {
	t.Helper()
	messages, err := store.AllMemory(context.Background(), testutils.TestAccess(), sessionID)
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("failed interaction left messages behind: %#v", messages)
	}
}

// setPersistenceTimeout shrinks the per-write budget for one test and restores
// it afterwards. Tests in this package run sequentially (none calls
// t.Parallel), so mutating the package-level budget is safe here.
func setPersistenceTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()
	previous := persistenceTimeout
	persistenceTimeout = timeout
	t.Cleanup(func() { persistenceTimeout = previous })
}

// collectInteraction drains an interaction until it finishes, returning the
// streamed text and the first non-nil error. Channels stay open after Done so
// the post-done drain cannot miss a buffered event.
func collectInteraction(t *testing.T, channels *agent.Channels) (string, *schema.Observation, error) {
	t.Helper()
	var text strings.Builder
	var final *schema.Observation
	var interactionErr error
	timeout := time.After(10 * time.Second)
	for {
		select {
		case feedback := <-channels.UserRespChan:
			if feedback.IsFinal() {
				final, _ = feedback.Final().(*schema.Observation)
			}
			text.WriteString(feedback.Text())
		case err := <-channels.ErrorChan:
			if err != nil && interactionErr == nil {
				interactionErr = err
			}
		case <-channels.Done():
			// Both channels can still hold buffered events after Done, and the
			// error may have been queued just before the close. Draining only
			// the response channel would drop it, which would hide the very
			// failure a test is looking for.
			for {
				select {
				case feedback := <-channels.UserRespChan:
					if feedback.IsFinal() {
						final, _ = feedback.Final().(*schema.Observation)
					}
					text.WriteString(feedback.Text())
				case err := <-channels.ErrorChan:
					if err != nil && interactionErr == nil {
						interactionErr = err
					}
				default:
					return text.String(), final, interactionErr
				}
			}
		case <-timeout:
			t.Fatal("interaction did not finish")
			return text.String(), final, interactionErr
		}
	}
}

func TestInteractKeepsAnswerVisibleWhenFinalAnswerWriteFails(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	baseStore := memorystore.NewMemoryStore(10)
	createAgentSession(t, baseStore, "final-answer-failure-session")
	// Call 1 persists the user message; call 2 is the final answer.
	store := &failingMessageStore{Store: baseStore, failOn: 2}
	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer survives storage failure"), textResp("next answer")}}
	ra := &ReActAgent{
		registry:           genkit.Init(ctx),
		messageStore:       store,
		actPrompt:          script,
		answerPrompt:       script,
		maxIterations:      1,
		contextWindowTurns: 5,
	}

	channels := ra.Interact(ctx, &schema.UserInput{Content: "hello"}, "final-answer-failure-session")
	text, final, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("interaction surfaced the degraded persistence failure: %v", err)
	}
	if !strings.Contains(text, "answer survives storage failure") || final == nil || final.DegradationReason != schema.DegradationReasonPersistenceUnavailable {
		t.Fatalf("streamed text = %q, final = %+v", text, final)
	}

	messages, err := baseStore.AllMemory(context.Background(), testutils.TestAccess(), "final-answer-failure-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("partial Turn was retained after the final answer write failed: %#v", messages)
	}

	channels = ra.Interact(ctx, &schema.UserInput{Content: "next question"}, "final-answer-failure-session")
	text, final, err = collectInteraction(t, channels)
	if err != nil || !strings.Contains(text, "next answer") || final == nil || final.Degraded {
		t.Fatalf("next interaction = %q, %+v, %v", text, final, err)
	}
	messages, err = baseStore.AllMemory(context.Background(), testutils.TestAccess(), "final-answer-failure-session")
	if err != nil || len(messages) != 2 || messages[0].Role != ai.RoleUser || messages[1].Role != ai.RoleModel {
		t.Fatalf("next Turn history = %#v, %v", messages, err)
	}
}

func TestInteractKeepsAnswerVisibleWhenFinalizationAlsoFails(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		name := "legacy"
		if prepared {
			name = "prepared"
		}
		t.Run(name, func(t *testing.T) {
			ctx := testutils.ContextWithTestAccess(context.Background())
			baseStore := memorystore.NewMemoryStore(10)
			sessionID := "persistent-final-answer-failure-" + name
			createAgentSession(t, baseStore, sessionID)
			store := &persistentFinalAnswerFailureStore{Store: baseStore}
			script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer survives persistent storage failure")}}
			ra := &ReActAgent{
				registry:           genkit.Init(ctx),
				messageStore:       store,
				actPrompt:          script,
				answerPrompt:       script,
				maxIterations:      1,
				contextWindowTurns: 5,
			}
			if prepared {
				preparedInteraction, err := baseStore.PrepareInteraction(ctx, testutils.TestAccess(), sessionID, "request", "hash", time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				ctx = conversationstore.WithPreparedInteraction(ctx, preparedInteraction)
			}

			text, final, err := collectInteraction(t, ra.Interact(ctx, &schema.UserInput{Content: "hello"}, sessionID))
			if err != nil {
				t.Fatalf("persistent finalization failure surfaced as an interaction error: %v", err)
			}
			if !strings.Contains(text, "answer survives persistent storage failure") || final == nil || !final.Degraded || final.DegradationReason != schema.DegradationReasonPersistenceUnavailable {
				t.Fatalf("streamed text = %q, final = %+v", text, final)
			}
		})
	}
}

func TestPreparedInteractionRepairsFinalAnswerBeforeNextTurn(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	baseStore := memorystore.NewMemoryStore(10)
	createAgentSession(t, baseStore, "prepared-answer-repair-session")
	store := &failingMessageStore{Store: baseStore, failOn: 2}
	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("repaired answer"), textResp("next answer")}}
	ra := &ReActAgent{registry: genkit.Init(ctx), messageStore: store, actPrompt: script, answerPrompt: script, maxIterations: 1, contextWindowTurns: 5}
	prepared, err := baseStore.PrepareInteraction(ctx, testutils.TestAccess(), "prepared-answer-repair-session", "first", "first", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	channels := ra.Interact(conversationstore.WithPreparedInteraction(ctx, prepared), &schema.UserInput{Content: "hello"}, "prepared-answer-repair-session")
	text, final, err := collectInteraction(t, channels)
	if err != nil || text != "repaired answer" || final == nil || !final.Degraded {
		t.Fatalf("repaired interaction = %q, %+v, %v", text, final, err)
	}
	messages, err := baseStore.AllMemory(context.Background(), testutils.TestAccess(), "prepared-answer-repair-session")
	if err != nil || len(messages) != 2 || messages[0].Role != ai.RoleUser || messages[1].Role != ai.RoleModel || messages[1].Text() != "repaired answer" {
		t.Fatalf("repaired history = %#v, %v", messages, err)
	}

	next, err := baseStore.PrepareInteraction(ctx, testutils.TestAccess(), "prepared-answer-repair-session", "second", "second", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	channels = ra.Interact(conversationstore.WithPreparedInteraction(ctx, next), &schema.UserInput{Content: "next question"}, "prepared-answer-repair-session")
	_, _, err = collectInteraction(t, channels)
	if err != nil {
		t.Fatal(err)
	}
	if len(script.messages) != 2 || len(script.messages[1]) != 3 {
		t.Fatalf("next model input = %#v", script.messages)
	}
	for i, role := range []ai.Role{ai.RoleUser, ai.RoleModel, ai.RoleUser} {
		if script.messages[1][i].Role != role {
			t.Fatalf("next model roles = %#v", script.messages[1])
		}
	}
}

func TestInteractionLongerThanPersistenceBudgetStillPersists(t *testing.T) {
	// The interaction outlives its write budget; each write must still receive
	// a fresh budget instead of inheriting the expired interaction lease.
	setPersistenceTimeout(t, 50*time.Millisecond)

	ctx := testutils.ContextWithTestAccess(context.Background())
	store := memorystore.NewMemoryStore(10)
	createAgentSession(t, store, "long-interaction-session")

	g := genkit.Init(ctx)
	genkit.DefineTool(g, "slow_persistence_tool", "tool slower than the persistence budget",
		func(toolCtx *ai.ToolContext, input map[string]any) (map[string]any, error) {
			select {
			case <-time.After(150 * time.Millisecond):
				return map[string]any{"summary": "slow tool result"}, nil
			case <-toolCtx.Done():
				return nil, toolCtx.Err()
			}
		})
	script := &scriptPrompt{resps: []*ai.ModelResponse{
		toolReqResp("slow_persistence_tool", map[string]any{}),
		textResp("final answer after slow tool"),
	}}
	ra := &ReActAgent{
		registry:           g,
		messageStore:       store,
		actPrompt:          script,
		answerPrompt:       script,
		maxIterations:      2,
		contextWindowTurns: 5,
		toolTimeouts:       newToolTimeoutResolver(defaultToolTimeoutSeconds, nil),
	}

	channels := ra.Interact(ctx, &schema.UserInput{Content: "hello"}, "long-interaction-session")
	text, _, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("interaction failed after outliving the write budget: %v", err)
	}
	if !strings.Contains(text, "final answer after slow tool") {
		t.Fatalf("streamed text = %q, want the final answer", text)
	}

	messages, err := store.AllMemory(context.Background(), testutils.TestAccess(), "long-interaction-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if len(messages) != 3 {
		t.Fatalf("persisted message count = %d, want user, tool result, and final answer", len(messages))
	}
	joined := strings.Join(messageTextList(messages), "\n")
	for _, want := range []string{"slow tool result", "final answer after slow tool"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("persisted history = %q, want to contain %q", joined, want)
		}
	}
}

// stallingMessageStore stalls on every history write, so the write budget is
// the only thing that can end the call.
type stallingMessageStore struct {
	conversationstore.Store
	stall time.Duration
}

func (s *stallingMessageStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	select {
	case <-time.After(s.stall):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// failingTurnCloseStore fails only the turn close. The turn content itself is
// written normally, so a test can tell a failed close apart from a lost turn.
type failingTurnCloseStore struct {
	conversationstore.Store
	err error
}

func (s *failingTurnCloseStore) NextTurnForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) error {
	return s.err
}

// completionFailureStore fails only CompleteInteraction, so the final answer
// write succeeds and the failure is observed strictly during turn close.
type completionFailureStore struct {
	conversationstore.Store
	fail atomic.Bool
}

func (s *completionFailureStore) CompleteInteraction(ctx context.Context, access security.AccessContext, sessionID, interactionID string, turnID uint64, result string) error {
	if s.fail.Load() {
		return errors.New("injected completion failure")
	}
	return s.Store.CompleteInteraction(ctx, access, sessionID, interactionID, turnID, result)
}

// stopAwareStore blocks one initialization storage call until its context is
// canceled, modeling a stalled store during Agent shutdown.
type stopAwareStore struct {
	conversationstore.Store
	block   string
	entered chan struct{}
}

func (s *stopAwareStore) markEntered() {
	select {
	case s.entered <- struct{}{}:
	default:
	}
}

func (s *stopAwareStore) BeginTurn(ctx context.Context, access security.AccessContext, sessionID string) (uint64, error) {
	if s.block == "begin" {
		s.markEntered()
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return s.Store.BeginTurn(ctx, access, sessionID)
}

func (s *stopAwareStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	if s.block == "user" {
		s.markEntered()
		<-ctx.Done()
		return ctx.Err()
	}
	return s.Store.AddHistoryToTurn(ctx, access, sessionID, turnID, messages...)
}

func (s *stopAwareStore) ContextWindowForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, completedLimit int) ([]*ai.Message, error) {
	if s.block == "window" {
		s.markEntered()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.Store.ContextWindowForTurn(ctx, access, sessionID, turnID, completedLimit)
}

// The user message is a write too, so it must get its own budget. A store
// that stalls must not hold the interaction for as long as the caller is
// willing to wait.
func TestUserMessageWriteHasItsOwnBudget(t *testing.T) {
	setPersistenceTimeout(t, 20*time.Millisecond)

	base := memorystore.NewMemoryStore(4)
	createAgentSession(t, base, "user-write-budget-session")
	store := &stallingMessageStore{Store: base, stall: 5 * time.Second}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	started := time.Now()
	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "user-write-budget-session")
	_, _, err := collectInteraction(t, channels)
	if err == nil {
		t.Fatal("the stalled user message write did not fail the interaction")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("failure = %v, want a context deadline error", err)
	}
	// The write has to give up on its own budget instead of waiting for the
	// stalled store to return.
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("the interaction took %v, want it bounded by the write budget", elapsed)
	}
	// Nothing was recorded: the write never completed.
	assertNoStoredMessages(t, base, "user-write-budget-session")
}

// A failed turn close must not lock the session. A session allows one active
// turn at a time - BeginTurn returns ErrSessionBusy while one is open - so a
// turn that is never closed would make every later question in that session
// fail. The turn is therefore aborted, which costs this turn's history, but
// the answer still reaches the user and the next question still works.
func TestTurnCloseFailureDoesNotLockTheSession(t *testing.T) {
	base := memorystore.NewMemoryStore(4)
	createAgentSession(t, base, "turn-close-failure-session")
	store := &failingTurnCloseStore{Store: base, err: errors.New("injected turn close failure")}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer that must reach the user")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "turn-close-failure-session")
	text, final, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("the failed turn close failed the interaction: %v", err)
	}
	if strings.Count(text, "answer that must reach the user") != 1 {
		t.Fatalf("streamed text = %q, want the final answer once", text)
	}
	if final == nil || !final.Degraded || final.DegradationReason != schema.DegradationReasonPersistenceUnavailable {
		t.Fatalf("final observation = %+v, want PERSISTENCE_UNAVAILABLE degradation", final)
	}

	// The session has to stay usable. If the failed turn were left open, this
	// second question would come back with ErrSessionBusy.
	second := &scriptPrompt{resps: []*ai.ModelResponse{textResp("second answer")}}
	ra.actPrompt = second
	ra.answerPrompt = second
	channels = ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "second question"}, "turn-close-failure-session")
	text, _, err = collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("the second question failed after a failed turn close: %v", err)
	}
	if !strings.Contains(text, "second answer") {
		t.Fatalf("streamed text = %q, want the second answer", text)
	}
}

// The session being full is the one close failure the user has to act on - they
// have to start a new session - so it still reaches them.
func TestTurnLimitReachedStillReachesTheUser(t *testing.T) {
	base := memorystore.NewMemoryStore(4)
	createAgentSession(t, base, "turn-limit-session")
	store := &failingTurnCloseStore{Store: base, err: conversationstore.ErrTurnLimitReached}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "turn-limit-session")
	_, _, err := collectInteraction(t, channels)
	if err == nil {
		t.Fatal("the full session did not reach the user")
	}
	if !errors.Is(err, conversationstore.ErrTurnLimitReached) {
		t.Fatalf("failure = %v, want a turn limit error", err)
	}
}

// stallingBeginTurnStore stalls only on BeginTurn, so the turn-open budget is
// the only thing that can end the call.
type stallingBeginTurnStore struct {
	conversationstore.Store
	stall time.Duration
}

func (s *stallingBeginTurnStore) BeginTurn(ctx context.Context, access security.AccessContext, sessionID string) (uint64, error) {
	select {
	case <-time.After(s.stall):
		return s.Store.BeginTurn(ctx, access, sessionID)
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Opening the turn is a store call too, so it must get its own budget. The
// handler calls Interact with a context the request cannot cancel, so without
// a budget a stalled store hangs the interaction for good.
func TestBeginTurnHasItsOwnBudget(t *testing.T) {
	setPersistenceTimeout(t, 20*time.Millisecond)

	base := memorystore.NewMemoryStore(4)
	createAgentSession(t, base, "begin-turn-budget-session")
	store := &stallingBeginTurnStore{Store: base, stall: 5 * time.Second}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	started := time.Now()
	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "begin-turn-budget-session")
	_, _, err := collectInteraction(t, channels)
	if err == nil {
		t.Fatal("the stalled BeginTurn did not fail the interaction")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("failure = %v, want a context deadline error", err)
	}
	// BeginTurn has to give up on its own budget instead of waiting for the
	// stalled store to return.
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("the interaction took %v, want it bounded by the write budget", elapsed)
	}
	assertNoStoredMessages(t, base, "begin-turn-budget-session")
}

// A persistence degradation has to be visible to hooks and metrics: without
// Degraded, a trace or usage audit cannot tell this interaction apart from one
// whose history was kept.
func TestFailedAnswerWriteEmitsDegradeEvent(t *testing.T) {
	base := memorystore.NewMemoryStore(2)
	createAgentSession(t, base, "answer-degrade-session")
	store := &failingMessageStore{Store: base, failOn: 2}

	manager := hooks.NewManager(nil)
	var degradeEvents atomic.Int32
	var degraded atomic.Bool
	if err := manager.Register(hooks.Registration{
		Events: []hooks.Event{hooks.EventInteractionDegrade},
		Hook: func(ctx context.Context, event hooks.State) context.Context {
			degradeEvents.Add(1)
			degraded.Store(event.Degraded)
			return ctx
		},
	}); err != nil {
		t.Fatal(err)
	}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer that could not be saved")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		hookManager:   manager,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "answer-degrade-session")
	if _, _, err := collectInteraction(t, channels); err != nil {
		t.Fatalf("the failed answer write failed the interaction: %v", err)
	}
	if got := degradeEvents.Load(); got != 1 {
		t.Fatalf("degrade events = %d, want 1", got)
	}
	if !degraded.Load() {
		t.Fatal("the degrade event did not report Degraded")
	}
}

// The same holds for the other degradation: a turn that could not be closed is
// aborted, so its history is gone even though the interaction looks successful.
func TestFailedTurnCloseEmitsDegradeEvent(t *testing.T) {
	base := memorystore.NewMemoryStore(4)
	createAgentSession(t, base, "turn-close-degrade-session")
	store := &failingTurnCloseStore{Store: base, err: errors.New("injected turn close failure")}

	manager := hooks.NewManager(nil)
	var degradeEvents atomic.Int32
	var degraded atomic.Bool
	if err := manager.Register(hooks.Registration{
		Events: []hooks.Event{hooks.EventInteractionDegrade},
		Hook: func(ctx context.Context, event hooks.State) context.Context {
			degradeEvents.Add(1)
			degraded.Store(event.Degraded)
			return ctx
		},
	}); err != nil {
		t.Fatal(err)
	}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer that must reach the user")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		hookManager:   manager,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "turn-close-degrade-session")
	if _, _, err := collectInteraction(t, channels); err != nil {
		t.Fatalf("the failed turn close failed the interaction: %v", err)
	}
	if got := degradeEvents.Load(); got != 1 {
		t.Fatalf("degrade events = %d, want 1", got)
	}
	if !degraded.Load() {
		t.Fatal("the degrade event did not report Degraded")
	}
}

// When CompleteInteraction fails after the answer was already streamed, the
// final observation must warn the client that the turn was not saved. The
// answer is emitted once, the session is released, and a same-key retry
// reclaims the failed Interaction as a fresh attempt without duplicating
// history; a replay after success returns the saved result without a new call.
func TestPreparedInteractionCompletionFailureWarnsAndRetriesCleanly(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	baseStore := memorystore.NewMemoryStore(10)
	const sessionID = "prepared-completion-failure-session"
	createAgentSession(t, baseStore, sessionID)
	store := &completionFailureStore{Store: baseStore}
	store.fail.Store(true)

	const (
		firstAnswer  = "answer that reached the user once"
		retryAnswer  = "retry answer after failure"
		followAnswer = "follow-up answer after retry"
	)
	script := &scriptPrompt{resps: []*ai.ModelResponse{
		textResp(firstAnswer),
		textResp(retryAnswer),
		textResp(followAnswer),
	}}
	ra := &ReActAgent{
		registry:           genkit.Init(ctx),
		messageStore:       store,
		actPrompt:          script,
		answerPrompt:       script,
		maxIterations:      1,
		contextWindowTurns: 5,
		bufferSize:         8,
	}
	prepared, err := baseStore.PrepareInteraction(ctx, access, sessionID, "same-key", "same-hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	channels := ra.Interact(conversationstore.WithPreparedInteraction(ctx, prepared), &schema.UserInput{Content: "hello"}, sessionID)
	text, final, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("completion failure surfaced as an interaction error: %v", err)
	}
	if strings.Count(text, firstAnswer) != 1 {
		t.Fatalf("streamed text = %q, want the generated answer exactly once", text)
	}
	if final == nil || !final.Degraded || final.DegradationReason != schema.DegradationReasonPersistenceUnavailable {
		t.Fatalf("final observation = %+v, want PERSISTENCE_UNAVAILABLE", final)
	}
	assertNoStoredMessages(t, baseStore, sessionID)

	// The same key resumes the failed Interaction as a new attempt rather than
	// replaying a completed result, so the Session is free and no partial Turn
	// from the failed attempt leaks into the retry.
	retried, err := baseStore.PrepareInteraction(ctx, access, sessionID, "same-key", "same-hash", time.Minute)
	if err != nil {
		t.Fatalf("PrepareInteraction(retry) error = %v", err)
	}
	if retried.Replayed || retried.InteractionID != prepared.InteractionID || retried.TurnID == prepared.TurnID {
		t.Fatalf("retried = %+v, prepared = %+v, want a fresh attempt on the same Interaction", retried, prepared)
	}

	store.fail.Store(false)
	channels = ra.Interact(conversationstore.WithPreparedInteraction(ctx, retried), &schema.UserInput{Content: "hello"}, sessionID)
	text, final, err = collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("retry interaction failed: %v", err)
	}
	if strings.Count(text, retryAnswer) != 1 {
		t.Fatalf("retry streamed text = %q, want the retry answer once", text)
	}
	if final == nil || final.Degraded {
		t.Fatalf("retry final observation = %+v, want a clean final", final)
	}
	messages, err := baseStore.AllMemory(context.Background(), access, sessionID)
	if err != nil || len(messages) != 2 || messages[0].Text() != "hello" || messages[1].Text() != retryAnswer {
		t.Fatalf("retried history = %#v, error = %v", messages, err)
	}
	if script.calls != 2 {
		t.Fatalf("model calls = %d, want one failed attempt and one retry", script.calls)
	}

	replayed, err := baseStore.PrepareInteraction(ctx, access, sessionID, "same-key", "same-hash", time.Minute)
	if err != nil || !replayed.Replayed || replayed.InteractionID != prepared.InteractionID || replayed.Result != retryAnswer {
		t.Fatalf("PrepareInteraction(replay) = %+v, %v, want the saved retry result", replayed, err)
	}
	if script.calls != 2 {
		t.Fatalf("completed replay invoked the model: calls = %d", script.calls)
	}

	next, err := baseStore.PrepareInteraction(ctx, access, sessionID, "next-key", "next-hash", time.Minute)
	if err != nil {
		t.Fatalf("PrepareInteraction(next) error = %v", err)
	}
	channels = ra.Interact(conversationstore.WithPreparedInteraction(ctx, next), &schema.UserInput{Content: "follow-up"}, sessionID)
	text, final, err = collectInteraction(t, channels)
	if err != nil || strings.Count(text, followAnswer) != 1 || final == nil || final.Degraded {
		t.Fatalf("follow-up interaction = %q, %+v, %v", text, final, err)
	}
	messages, err = baseStore.AllMemory(context.Background(), access, sessionID)
	if err != nil || len(messages) != 4 {
		t.Fatalf("final history = %#v, error = %v, want one completed retry exchange plus the follow-up", messages, err)
	}
	if len(script.messages) != 3 || len(script.messages[2]) != 3 {
		t.Fatalf("follow-up model input = %#v, want the retried exchange in context", script.messages)
	}
	for i, want := range []string{"hello", retryAnswer, "follow-up"} {
		if got := script.messages[2][i].Text(); got != want {
			t.Fatalf("follow-up model roles[%d] = %q, want %q", i, got, want)
		}
	}
}

// The same warning path triggers from real quota enforcement when
// CompleteInteraction cannot reserve the answer bytes.
func TestPreparedInteractionQuotaCompletionFailureWarnsClient(t *testing.T) {
	quota := conversationstore.DefaultQuotaPolicy()
	quota.MaxSessionBytes = 1800
	baseStore := memorystore.NewMemoryStoreWithPolicy(quota)
	ctx := testutils.ContextWithTestAccess(context.Background())
	access := testutils.TestAccess()
	const sessionID = "prepared-quota-failure-session"
	createAgentSession(t, baseStore, sessionID)
	answer := strings.Repeat("a", 1200)
	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp(answer), textResp("next answer")}}
	ra := &ReActAgent{
		registry:           genkit.Init(ctx),
		messageStore:       baseStore,
		actPrompt:          script,
		answerPrompt:       script,
		maxIterations:      1,
		contextWindowTurns: 5,
		bufferSize:         8,
	}
	prepared, err := baseStore.PrepareInteraction(ctx, access, sessionID, "quota-key", "quota-hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	channels := ra.Interact(conversationstore.WithPreparedInteraction(ctx, prepared), &schema.UserInput{Content: "hello"}, sessionID)
	text, final, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("quota completion failure surfaced as an interaction error: %v", err)
	}
	if strings.Count(text, answer) != 1 {
		t.Fatalf("streamed answer length = %d, want the answer exactly once", len(text))
	}
	if final == nil || !final.Degraded || final.DegradationReason != schema.DegradationReasonPersistenceUnavailable {
		t.Fatalf("final observation = %+v, want PERSISTENCE_UNAVAILABLE", final)
	}
	next, err := baseStore.PrepareInteraction(ctx, access, sessionID, "quota-next", "quota-next-hash", time.Minute)
	if err != nil {
		t.Fatalf("session remained locked after quota failure: %v", err)
	}
	if next.Replayed {
		t.Fatal("quota failure unexpectedly completed the interaction")
	}
}

// A stalled initialization store call must not delay Agent Stop() until the
// persistence budget expires; parent cancellation has to interrupt BeginTurn,
// the user message write, and the context-window load alike.
func TestAgentStopCancelsInitializationStorageCalls(t *testing.T) {
	cases := []struct {
		name     string
		block    string
		prepared bool
	}{
		{name: "begin-turn", block: "begin"},
		{name: "user-message", block: "user", prepared: true},
		{name: "context-window", block: "window", prepared: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setPersistenceTimeout(t, time.Second)
			base := memorystore.NewMemoryStore(4)
			sessionID := "stop-cancels-" + tc.name
			createAgentSession(t, base, sessionID)
			ctx := testutils.ContextWithTestAccess(context.Background())
			access := testutils.TestAccess()
			if tc.prepared {
				prepared, err := base.PrepareInteraction(ctx, access, sessionID, "request", "hash", time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				ctx = conversationstore.WithPreparedInteraction(ctx, prepared)
			}
			store := &stopAwareStore{Store: base, block: tc.block, entered: make(chan struct{}, 1)}
			ra := &ReActAgent{messageStore: store, bufferSize: 8}

			channels := ra.Interact(ctx, &schema.UserInput{Content: "hello"}, sessionID)
			select {
			case <-store.entered:
			case <-time.After(time.Second):
				t.Fatal("initialization storage call did not start")
			}
			stopped := make(chan struct{})
			go func() {
				ra.Stop()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(500 * time.Millisecond):
				t.Fatal("Stop() waited for the persistence budget instead of canceling the store call")
			}
			_, final, err := collectInteraction(t, channels)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("interaction error = %v, want context.Canceled", err)
			}
			if final != nil {
				t.Fatalf("canceled initialization emitted final observation: %+v", final)
			}
			assertNoStoredMessages(t, base, sessionID)
		})
	}
}
