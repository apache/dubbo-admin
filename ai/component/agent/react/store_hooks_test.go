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
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/schema"
	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
	memorystore "dubbo-admin-ai/store/memory"
	"dubbo-admin-ai/testutils"
	"github.com/firebase/genkit/go/ai"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type observedTurnStore struct {
	conversationstore.MessageStore
	turnID uint64
}

func (s *observedTurnStore) BeginTurn(ctx context.Context, access security.AccessContext, sessionID string) (uint64, error) {
	id, err := s.MessageStore.BeginTurn(ctx, access, sessionID)
	s.turnID = id
	return id, err
}

func TestStoreHooksFinalizeOrAbortBeforeInteractionEnd(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prompt   ai.Prompt
		messages int
		special  hooks.Event
	}{
		{"success", &stubPrompt{resp: textResp("answer")}, 2, ""},
		{"model error", &stubPrompt{err: errors.New("model failed")}, 0, hooks.EventInteractionError},
		{"cancel", &stubPrompt{err: context.Canceled}, 0, hooks.EventInteractionCancel},
		{"panic", &panicPrompt{}, 0, hooks.EventInteractionError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutils.ContextWithTestAccess(context.Background())
			access := testutils.TestAccess()
			store := memorystore.NewMemoryStore(2)
			now := time.Now()
			const sessionID = "hooks-store"
			if err := store.Create(ctx, access, testutils.TestSession(sessionID, now)); err != nil {
				t.Fatal(err)
			}
			observed := &observedTurnStore{MessageStore: store}
			recorder := tracetest.NewSpanRecorder()
			provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = provider.Shutdown(ctx) })
			manager := hooks.NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err := manager.Register(hooks.NewTracingRegistration(provider.Tracer("store-hooks"), hooks.CaptureNone)); err != nil {
				t.Fatal(err)
			}
			var events []hooks.Event
			var endTurnErr error
			if err := manager.Register(hooks.Registration{Events: hooks.AllEvents(), Tools: []string{hooks.AllTools}, Hook: func(ctx context.Context, state hooks.State) context.Context {
				events = append(events, state.Event)
				if state.Event == hooks.EventInteractionEnd {
					_, endTurnErr = store.IsTurnEmpty(context.Background(), access, sessionID, observed.turnID)
				}
				return ctx
			}}); err != nil {
				t.Fatal(err)
			}
			ra := &ReActAgent{messageStore: observed, hookManager: manager, model: "test/model", actPrompt: tc.prompt, answerPrompt: tc.prompt, maxIterations: 1, bufferSize: 8}
			channels := ra.Interact(ctx, &schema.UserInput{Content: "hello"}, sessionID)
			select {
			case <-channels.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("interaction did not finish")
			}
			ra.Stop()
			if !errors.Is(endTurnErr, conversationstore.ErrTurnNotFound) {
				t.Fatalf("turn still active at interaction.end: %v", endTurnErr)
			}
			if len(ra.active) != 0 {
				t.Fatal("completed interaction remains active")
			}
			messages, err := store.AllMemory(ctx, access, sessionID)
			if err != nil || len(messages) != tc.messages {
				t.Fatalf("persisted messages=%d, want=%d, err=%v", len(messages), tc.messages, err)
			}
			if events[0] != hooks.EventInteractionStart || events[len(events)-1] != hooks.EventInteractionEnd {
				t.Fatalf("unbalanced lifecycle: %v", events)
			}
			if tc.special != "" && events[len(events)-2] != tc.special {
				t.Fatalf("terminal events: %v", events)
			}
			spans := recorder.Ended()
			if len(spans) != 4 {
				t.Fatalf("ended spans=%d, want interaction/iteration/stage/model", len(spans))
			}
			for _, span := range spans {
				if span.SpanContext().TraceID().String() != channels.TraceID() {
					t.Fatal("trace ID differs from the response")
				}
			}
		})
	}
}

// The agent span is the trace root, so it has to carry the conversation and
// the final answer. Backends read the trace input and output from it, and an
// empty root renders as a trace without any message.
func TestAgentSpanCarriesConversationAndAnswer(t *testing.T) {
	ctx := context.Background()
	recorder := tracetest.NewSpanRecorder()
	provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	manager := hooks.NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := manager.Register(hooks.NewTracingRegistration(provider.Tracer("agent-span"), hooks.CaptureFull)); err != nil {
		t.Fatal(err)
	}

	ra := testAgent(nil, 1, nil)
	ra.hookManager = manager
	ra.bufferSize = 16
	ra.actPrompt = &stubPrompt{resp: textResp("服务正常")}
	ra.answerPrompt = ra.actPrompt
	channels := ra.Interact(ctx, &schema.UserInput{Content: "查一下 order-service"}, "session")
	select {
	case <-channels.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("interaction did not finish")
	}

	var agentSpan trace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == "invoke_agent "+hooks.AgentName {
			agentSpan = span
		}
	}
	if agentSpan == nil {
		t.Fatalf("no agent span among %d ended spans", len(recorder.Ended()))
	}
	attrs := map[string]string{}
	for _, attr := range agentSpan.Attributes() {
		attrs[string(attr.Key)] = attr.Value.AsString()
	}
	input, ok := attrs["gen_ai.input.messages"]
	if !ok {
		t.Fatal("agent span has no gen_ai.input.messages")
	}
	if !strings.Contains(input, "查一下 order-service") {
		t.Fatalf("agent span input does not carry the conversation: %s", input)
	}
	output, ok := attrs["gen_ai.output.messages"]
	if !ok {
		t.Fatal("agent span has no gen_ai.output.messages")
	}
	if !strings.Contains(output, "服务正常") {
		t.Fatalf("agent span output does not carry the answer: %s", output)
	}
}

// The root span and the model-call span have to report the same input: the
// sanitized view the model actually receives. Recording the canonical
// conversation on the root span leaked the raw values the model-input view
// redacts, and the trace root disagreed with the model call it summarizes.
func TestAgentSpanInputMatchesSanitizedModelInput(t *testing.T) {
	const (
		sessionID  = "sanitized-root-span"
		userSecret = "user-secret-value"
		toolSecret = "tool-secret-value"
	)
	ctx := context.Background()
	recorder := tracetest.NewSpanRecorder()
	provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	manager := hooks.NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := manager.Register(hooks.NewTracingRegistration(provider.Tracer("agent-span-input"), hooks.CaptureFull)); err != nil {
		t.Fatal(err)
	}

	ra := testAgent(nil, 1, nil)
	ra.hookManager = manager
	ra.model = "test/model"
	ra.bufferSize = 16
	ra.actPrompt = &stubPrompt{resp: textResp("ok")}
	ra.answerPrompt = ra.actPrompt
	// A tool output already in the conversation exercises the structured
	// redaction path, in addition to the free-text redaction of the user
	// message below.
	ra.GetMemory().AddHistory(sessionID, ai.NewMessage(ai.RoleModel, nil,
		ai.NewTextPart(`{"tool_name":"lookup","result":{"password":"`+toolSecret+`"}}`)))

	channels := ra.Interact(ctx, &schema.UserInput{Content: "查一下 order-service token=" + userSecret}, sessionID)
	select {
	case <-channels.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("interaction did not finish")
	}

	var agentInput, modelInput string
	for _, span := range recorder.Ended() {
		for _, attr := range span.Attributes() {
			if string(attr.Key) != "gen_ai.input.messages" {
				continue
			}
			switch span.Name() {
			case "invoke_agent " + hooks.AgentName:
				agentInput = attr.Value.AsString()
			case "chat model":
				modelInput = attr.Value.AsString()
			}
		}
	}
	if modelInput == "" {
		t.Fatal("model call span has no gen_ai.input.messages")
	}
	if agentInput != modelInput {
		t.Fatalf("agent span input differs from the model input:\nagent: %s\nmodel: %s", agentInput, modelInput)
	}
	for _, secret := range []string{userSecret, toolSecret} {
		if strings.Contains(agentInput, secret) {
			t.Fatalf("agent span input leaked %q: %s", secret, agentInput)
		}
	}
	if !strings.Contains(agentInput, "[REDACTED]") {
		t.Fatalf("agent span input carries no redaction marker: %s", agentInput)
	}
}

// The agent span is the trace root, so it has to carry the answer the user
// actually received — and nothing else. When the persistence of the final
// answer fails the interaction ends in an error and the user never receives
// the answer, so the root span must not claim one: a trace that shows a
// complete answer for an interaction that failed to deliver it misleads
// exactly the investigation it is supposed to support.
func TestAgentSpanOmitsAnAnswerThatWasNeverDelivered(t *testing.T) {
	ctx := testutils.ContextWithTestAccess(context.Background())
	baseStore := memorystore.NewMemoryStore(2)
	now := time.Now()
	const sessionID = "answer-not-delivered"
	if err := baseStore.Create(ctx, testutils.TestAccess(), testutils.TestSession(sessionID, now)); err != nil {
		t.Fatal(err)
	}
	// The first write records the user message, the second one the final
	// answer.
	store := &failingMessageStore{Store: baseStore, failOn: 2}
	recorder := tracetest.NewSpanRecorder()
	provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	manager := hooks.NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := manager.Register(hooks.NewTracingRegistration(provider.Tracer("answer-span"), hooks.CaptureFull)); err != nil {
		t.Fatal(err)
	}
	prompt := &stubPrompt{resp: textResp("服务正常")}
	ra := &ReActAgent{
		messageStore:  store,
		hookManager:   manager,
		model:         "test/model",
		actPrompt:     prompt,
		answerPrompt:  prompt,
		maxIterations: 1,
		bufferSize:    16,
	}
	channels := ra.Interact(ctx, &schema.UserInput{Content: "查一下 order-service"}, sessionID)
	select {
	case <-channels.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("interaction did not finish")
	}
	ra.Stop()

	// The user received nothing, because the answer was never persisted.
	select {
	case feedback := <-channels.UserRespChan:
		t.Fatalf("user channel carries %v, want no answer", feedback)
	default:
	}
	var gotErr error
	select {
	case gotErr = <-channels.ErrorChan:
	default:
		t.Fatal("no error on the error channel")
	}
	if !strings.Contains(gotErr.Error(), "failed to persist final answer") {
		t.Fatalf("error = %v, want the persistence failure", gotErr)
	}

	var agentSpan trace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == "invoke_agent "+hooks.AgentName {
			agentSpan = span
		}
	}
	if agentSpan == nil {
		t.Fatalf("no agent span among %d ended spans", len(recorder.Ended()))
	}
	for _, attr := range agentSpan.Attributes() {
		if string(attr.Key) != "gen_ai.output.messages" {
			continue
		}
		if strings.Contains(attr.Value.AsString(), "服务正常") {
			t.Fatalf("agent span claims an answer the user never received: %s", attr.Value.AsString())
		}
	}
}
