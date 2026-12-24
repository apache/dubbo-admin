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
func collectInteraction(t *testing.T, channels *agent.Channels) (string, error) {
	t.Helper()
	var text strings.Builder
	var interactionErr error
	timeout := time.After(10 * time.Second)
	for {
		select {
		case feedback := <-channels.UserRespChan:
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
					text.WriteString(feedback.Text())
				case err := <-channels.ErrorChan:
					if err != nil && interactionErr == nil {
						interactionErr = err
					}
				default:
					return text.String(), interactionErr
				}
			}
		case <-timeout:
			t.Fatal("interaction did not finish")
			return text.String(), interactionErr
		}
	}
}

func TestInteractionLongerThanPersistenceBudgetStillPersists(t *testing.T) {
	// The interaction outlives its write budget; each write must still receive
	// a fresh budget instead of inheriting one created at interaction start.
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
	text, err := collectInteraction(t, channels)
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
	_, err := collectInteraction(t, channels)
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

// A storage failure must not hide the answer from the user. The answer was
// produced, so it is streamed, the interaction does not fail, and the turn
// still closes so the next question keeps the rest of the conversation.
func TestFinalAnswerIsDeliveredWhenPersistenceFails(t *testing.T) {
	base := memorystore.NewMemoryStore(2)
	createAgentSession(t, base, "answer-failure-session")
	// The user message is the first write and the final answer the second.
	store := &failingMessageStore{Store: base, failOn: 2}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer that must reach the user")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "answer-failure-session")
	text, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("the failed answer write failed the interaction: %v", err)
	}
	if !strings.Contains(text, "answer that must reach the user") {
		t.Fatalf("streamed text = %q, want the final answer", text)
	}
	// The turn must still close, otherwise the next question in this session
	// starts without the history of this one.
	messages, err := base.AllMemory(context.Background(), testutils.TestAccess(), "answer-failure-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if !strings.Contains(strings.Join(messageTextList(messages), "\n"), "hello") {
		t.Fatalf("the conversation was dropped: %v", messageTextList(messages))
	}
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
	text, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("the failed turn close failed the interaction: %v", err)
	}
	if !strings.Contains(text, "answer that must reach the user") {
		t.Fatalf("streamed text = %q, want the final answer", text)
	}

	// The session has to stay usable. If the failed turn were left open, this
	// second question would come back with ErrSessionBusy.
	second := &scriptPrompt{resps: []*ai.ModelResponse{textResp("second answer")}}
	ra.actPrompt = second
	ra.answerPrompt = second
	channels = ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "second question"}, "turn-close-failure-session")
	text, err = collectInteraction(t, channels)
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
	_, err := collectInteraction(t, channels)
	if err == nil {
		t.Fatal("the full session did not reach the user")
	}
	if !errors.Is(err, conversationstore.ErrTurnLimitReached) {
		t.Fatalf("failure = %v, want a turn limit error", err)
	}
}

// A failed answer write must not leave a user turn that nothing answers: the
// next question's context window would read it as an open question, and the
// model could answer it again or contradict the answer the user already saw. A
// short placeholder stands in for the answer - in history only.
func TestFailedAnswerWriteLeavesPlaceholderInHistory(t *testing.T) {
	base := memorystore.NewMemoryStore(2)
	createAgentSession(t, base, "answer-placeholder-session")
	// The user message is the first write and the final answer the second; the
	// placeholder that follows is the third and succeeds.
	store := &failingMessageStore{Store: base, failOn: 2}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer that could not be saved")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "answer-placeholder-session")
	text, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("the failed answer write failed the interaction: %v", err)
	}
	if !strings.Contains(text, "answer that could not be saved") {
		t.Fatalf("streamed text = %q, want the final answer", text)
	}
	if strings.Contains(text, answerPersistFailurePlaceholder) {
		t.Fatalf("streamed text = %q, the placeholder must never reach the user", text)
	}

	messages, err := base.AllMemory(context.Background(), testutils.TestAccess(), "answer-placeholder-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if got, want := messageTextList(messages), []string{"hello", answerPersistFailurePlaceholder}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("persisted history = %v, want %v", got, want)
	}
	if messages[1].Role != ai.RoleModel {
		t.Fatalf("placeholder role = %q, want an assistant message", messages[1].Role)
	}
}

// gatedPlaceholderStore fails the final answer write (the second history
// write) and holds the placeholder write (the third) open until the test
// releases it. It also records whether the turn was closed before the
// placeholder landed.
type gatedPlaceholderStore struct {
	conversationstore.Store
	addCalls                int
	placeholderEntered      chan struct{}
	placeholderDone         chan struct{}
	releasePlaceholder      chan struct{}
	turnClosed              chan struct{}
	closedBeforePlaceholder atomic.Bool
}

func (s *gatedPlaceholderStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	s.addCalls++
	switch s.addCalls {
	case 2:
		return errors.New("injected history write failure")
	case 3:
		close(s.placeholderEntered)
		defer close(s.placeholderDone)
		select {
		case <-s.releasePlaceholder:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.Store.AddHistoryToTurn(ctx, access, sessionID, turnID, messages...)
}

func (s *gatedPlaceholderStore) NextTurnForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) error {
	select {
	case <-s.placeholderDone:
	default:
		s.closedBeforePlaceholder.Store(true)
	}
	err := s.Store.NextTurnForTurn(ctx, access, sessionID, turnID)
	close(s.turnClosed)
	return err
}

// The answer has already been generated when its write fails, so the fallback
// placeholder write must not delay it by another full persistence timeout. The
// answer is streamed before the placeholder write, which still completes before
// the turn is closed.
func TestFinalAnswerIsDeliveredBeforePlaceholderWriteCompletes(t *testing.T) {
	const sessionID = "placeholder-delay-session"
	const answer = "answer delivered without waiting for the placeholder"
	base := memorystore.NewMemoryStore(4)
	createAgentSession(t, base, sessionID)
	store := &gatedPlaceholderStore{
		Store:              base,
		placeholderEntered: make(chan struct{}),
		placeholderDone:    make(chan struct{}),
		releasePlaceholder: make(chan struct{}),
		turnClosed:         make(chan struct{}),
	}
	released := false
	releaseGate := func() {
		if released {
			return
		}
		released = true
		close(store.releasePlaceholder)
	}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp(answer)}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, sessionID)
	t.Cleanup(func() {
		releaseGate()
		select {
		case <-channels.Done():
		case <-time.After(5 * time.Second):
		}
	})

	select {
	case <-store.placeholderEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("the placeholder write never started")
	}
	// The placeholder write is now held open; the generated answer must
	// already have reached the consumer.
	select {
	case feedback := <-channels.UserRespChan:
		if feedback == nil || !strings.Contains(feedback.Text(), answer) {
			t.Fatalf("first feedback = %#v, want the final answer", feedback)
		}
	case err := <-channels.ErrorChan:
		t.Fatalf("interaction failed: %v", err)
	case <-time.After(time.Second):
		t.Fatal("final answer was delayed by the blocked placeholder write")
	}
	// Cleanup stays ordered: the turn must not close while its placeholder
	// write is still in flight.
	select {
	case <-store.turnClosed:
		t.Fatal("turn was closed while the placeholder write was still blocked")
	case <-channels.Done():
		t.Fatal("interaction finished while the placeholder write was still blocked")
	default:
	}

	releaseGate()
	if _, err := collectInteraction(t, channels); err != nil {
		t.Fatalf("interaction failed: %v", err)
	}
	if store.closedBeforePlaceholder.Load() {
		t.Fatal("turn closed before the placeholder was persisted")
	}
	select {
	case <-store.turnClosed:
	default:
		t.Fatal("the turn was never closed")
	}
	messages, err := base.AllMemory(context.Background(), testutils.TestAccess(), sessionID)
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if got, want := messageTextList(messages), []string{"hello", answerPersistFailurePlaceholder}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("persisted history = %v, want %v", got, want)
	}
	// The degraded turn was closed rather than left active, so the session
	// remains usable for the next question.
	next, err := base.BeginTurn(context.Background(), testutils.TestAccess(), sessionID)
	if err != nil {
		t.Fatalf("BeginTurn() after degraded turn error = %v, want the session usable", err)
	}
	if err := base.AbortTurnForTurn(context.Background(), testutils.TestAccess(), sessionID, next); err != nil {
		t.Fatalf("AbortTurnForTurn() error = %v", err)
	}
}

// failingWritesAfterFirstStore fails every history write after the first one,
// so the answer and the placeholder that stands in for it both fail.
type failingWritesAfterFirstStore struct {
	conversationstore.Store
	addCalls int
}

func (s *failingWritesAfterFirstStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	s.addCalls++
	if s.addCalls > 1 {
		return errors.New("injected history write failure")
	}
	return s.Store.AddHistoryToTurn(ctx, access, sessionID, turnID, messages...)
}

// The placeholder is a best effort. When it fails too, the interaction still
// succeeds and the answer still reaches the user - the placeholder must not
// become a new way to lose the reply.
func TestFailedPlaceholderWriteStillDeliversTheAnswer(t *testing.T) {
	base := memorystore.NewMemoryStore(2)
	createAgentSession(t, base, "placeholder-failure-session")
	store := &failingWritesAfterFirstStore{Store: base}

	script := &scriptPrompt{resps: []*ai.ModelResponse{textResp("answer that must reach the user")}}
	ra := &ReActAgent{
		registry:      genkit.Init(context.Background()),
		messageStore:  store,
		actPrompt:     script,
		answerPrompt:  script,
		maxIterations: 1,
		bufferSize:    8,
	}

	channels := ra.Interact(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "hello"}, "placeholder-failure-session")
	text, err := collectInteraction(t, channels)
	if err != nil {
		t.Fatalf("the failed placeholder write failed the interaction: %v", err)
	}
	if !strings.Contains(text, "answer that must reach the user") {
		t.Fatalf("streamed text = %q, want the final answer", text)
	}
	if strings.Contains(text, answerPersistFailurePlaceholder) {
		t.Fatalf("streamed text = %q, the placeholder must never reach the user", text)
	}
	// The turn still closes, so the session stays usable; only this turn's
	// answer is missing from history.
	messages, err := base.AllMemory(context.Background(), testutils.TestAccess(), "placeholder-failure-session")
	if err != nil {
		t.Fatalf("AllMemory() error = %v", err)
	}
	if got := messageTextList(messages); fmt.Sprint(got) != fmt.Sprint([]string{"hello"}) {
		t.Fatalf("persisted history = %v, want only the user message", got)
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
	_, err := collectInteraction(t, channels)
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
	if _, err := collectInteraction(t, channels); err != nil {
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
	if _, err := collectInteraction(t, channels); err != nil {
		t.Fatalf("the failed turn close failed the interaction: %v", err)
	}
	if got := degradeEvents.Load(); got != 1 {
		t.Fatalf("degrade events = %d, want 1", got)
	}
	if !degraded.Load() {
		t.Fatal("the degrade event did not report Degraded")
	}
}
