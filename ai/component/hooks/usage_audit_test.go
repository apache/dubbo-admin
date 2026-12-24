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

package hooks

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
)

func TestUsageAuditOptionsAreCopied(t *testing.T) {
	options := &UsageAuditOptions{UsagePersistence: true}
	recorder := &usageAuditRecorder{}
	registration := NewUsageAuditRegistration(recorder, nil, options)
	if options.SchemaVersion != "" || options.PolicyVersion != "" || options.ComponentVersion != "" {
		t.Fatal("registration mutated caller options")
	}
	options.UsagePersistence = false
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	registration.Hook(ctx, State{Event: EventModelCallEnd})
	if len(recorder.usage) != 1 || recorder.usage[0].SchemaVersion != UsageAuditSchemaVersion {
		t.Fatal("caller mutation changed the registration snapshot")
	}
}

func TestUsageAuditMissingIdentityWarnsWithoutPersisting(t *testing.T) {
	var output bytes.Buffer
	recorder := &usageAuditRecorder{}
	registration := NewUsageAuditRegistration(recorder, slog.New(slog.NewTextHandler(&output, nil)))
	registration.Hook(context.Background(), State{Event: EventModelCallEnd, Input: "private prompt", Error: "private error"})
	if len(recorder.usage) != 0 || len(recorder.audit) != 0 {
		t.Fatal("missing identity must not create records")
	}
	log := output.String()
	if !strings.Contains(log, "level=WARN") || !strings.Contains(log, "no access context") || strings.Contains(log, "private") {
		t.Fatalf("unexpected warning: %s", log)
	}
}

type usageAuditRecorder struct {
	usage []conversationstore.UsageEvent
	audit []conversationstore.AuditEvent
}

func (r *usageAuditRecorder) RecordUsage(_ context.Context, event conversationstore.UsageEvent) error {
	r.usage = append(r.usage, event)
	return nil
}
func (r *usageAuditRecorder) RecordAudit(_ context.Context, event conversationstore.AuditEvent) error {
	r.audit = append(r.audit, event)
	return nil
}

func TestUsageEventSplitsProviderFromModelName(t *testing.T) {
	recorder := &usageAuditRecorder{}
	manager := NewManager(nil)
	if err := manager.Register(NewUsageAuditRegistration(recorder, nil)); err != nil {
		t.Fatal(err)
	}
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	manager.Emit(ctx, State{Event: EventModelCallEnd, InteractionID: "interaction", Model: "fixture/model", EndedAt: time.Now()})
	manager.Emit(ctx, State{Event: EventModelCallEnd, InteractionID: "interaction", Model: "plain", EndedAt: time.Now()})
	if len(recorder.usage) != 2 {
		t.Fatalf("usage records = %d", len(recorder.usage))
	}
	if got := recorder.usage[0]; got.Provider != "fixture" || got.Model != "fixture/model" {
		t.Fatalf("provider/model = %q/%q, want fixture/fixture/model", got.Provider, got.Model)
	}
	if got := recorder.usage[1]; got.Provider != "" || got.Model != "plain" {
		t.Fatalf("provider/model = %q/%q, want empty/plain", got.Provider, got.Model)
	}
}

func TestUsageAuditRegistrationRecordsMetadataOnly(t *testing.T) {
	recorder := &usageAuditRecorder{}
	manager := NewManager(nil)
	if err := manager.Register(NewUsageAuditRegistration(recorder, nil)); err != nil {
		t.Fatal(err)
	}
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	manager.Emit(ctx, State{Event: EventModelCallEnd, SessionID: "session", InteractionID: "interaction", CallID: "call", Model: "model", Input: "secret prompt", Output: "secret answer", InputTokens: 2, OutputTokens: 3, TotalTokens: 5, UsagePresent: true, EndedAt: time.Now()})
	if len(recorder.audit) != 1 || len(recorder.usage) != 1 {
		t.Fatalf("audit/usage = %d/%d", len(recorder.audit), len(recorder.usage))
	}
	if recorder.usage[0].TotalTokens == nil || *recorder.usage[0].TotalTokens != 5 {
		t.Fatalf("usage = %+v", recorder.usage[0])
	}
	if recorder.audit[0].Status != "ok" || recorder.audit[0].CallID != "call" || recorder.audit[0].CallID != recorder.usage[0].CallID {
		t.Fatalf("audit = %+v", recorder.audit[0])
	}
}

func TestAuditCallIdentifiersSurviveWithoutUsage(t *testing.T) {
	recorder := &usageAuditRecorder{}
	manager := NewManager(nil)
	if err := manager.Register(NewUsageAuditRegistration(recorder, nil, &UsageAuditOptions{AuditEvents: true})); err != nil {
		t.Fatal(err)
	}
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	states := []State{
		{Event: EventInteractionStart},
		{Event: EventModelCallEnd, CallID: "model-1"},
		{Event: EventModelCallEnd, CallID: "model-2", Error: "failed", ErrorType: "provider_error"},
		{Event: EventToolCallEnd, ToolName: "tool", ToolCallID: "tool-1"},
		{Event: EventToolCallEnd, ToolName: "tool", ToolCallID: "tool-2", Error: "failed", ErrorType: "tool_error"},
	}
	for _, state := range states {
		state.InteractionID = "interaction"
		manager.Emit(ctx, state)
	}
	if len(recorder.usage) != 0 || len(recorder.audit) != len(states) {
		t.Fatalf("usage/audit = %d/%d", len(recorder.usage), len(recorder.audit))
	}
	for i, audit := range recorder.audit {
		wantToolCallID := conversationstore.FingerprintToolCallID("interaction", states[i].ToolCallID)
		if audit.InteractionID != "interaction" || audit.CallID != states[i].CallID || audit.ToolCallID != wantToolCallID {
			t.Fatalf("audit %d lost call identity: %+v", i, audit)
		}
	}
}

func TestAuditToolCallIDIsBoundedFingerprint(t *testing.T) {
	const secret = "token=provider-secret"
	raw := strings.Repeat("x", 4096) + secret
	first := newUsageAuditRecord(State{Event: EventToolCallEnd, InteractionID: "one", ToolCallID: raw}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	same := newUsageAuditRecord(State{Event: EventToolCallEnd, InteractionID: "one", ToolCallID: raw}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	other := newUsageAuditRecord(State{Event: EventToolCallEnd, InteractionID: "two", ToolCallID: raw}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	if first.audit == nil || same.audit == nil || other.audit == nil {
		t.Fatal("missing audit record")
	}
	if got := first.audit.ToolCallID; got != same.audit.ToolCallID || got == other.audit.ToolCallID || len(got) > 64 || strings.Contains(got, secret) {
		t.Fatalf("unsafe tool call fingerprint %q", got)
	}
	if err := conversationstore.ValidateAuditToolCallID(first.audit.ToolCallID); err != nil {
		t.Fatalf("invalid generated fingerprint: %v", err)
	}
}

func TestUsageAuditRegistrationFeatureFlagsAndFailureDeduplication(t *testing.T) {
	recorder := &usageAuditRecorder{}
	options := &UsageAuditOptions{UsagePersistence: true, AuditEvents: false, SchemaVersion: "v1"}
	manager := NewManager(nil)
	if err := manager.Register(NewUsageAuditRegistration(recorder, nil, options)); err != nil {
		t.Fatal(err)
	}
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	state := State{SessionID: "session", InteractionID: "interaction", CallID: "call", Model: "model", Error: "failed", ErrorType: "provider_error", EndedAt: time.Now()}
	manager.Emit(ctx, State{Event: EventModelCallError, SessionID: state.SessionID, InteractionID: state.InteractionID, CallID: state.CallID, Model: state.Model, Error: state.Error, ErrorType: state.ErrorType, EndedAt: state.EndedAt})
	manager.Emit(ctx, State{Event: EventModelCallEnd, SessionID: state.SessionID, InteractionID: state.InteractionID, CallID: state.CallID, Model: state.Model, Error: state.Error, ErrorType: state.ErrorType, EndedAt: state.EndedAt})
	if len(recorder.audit) != 0 {
		t.Fatalf("audit flag disabled, got %d records", len(recorder.audit))
	}
	if len(recorder.usage) != 1 {
		t.Fatalf("failed call usage records = %d, want one", len(recorder.usage))
	}
	if recorder.usage[0].InputTokens != nil || recorder.usage[0].AmountSource != conversationstore.UsageAmountUnknown {
		t.Fatalf("missing usage was treated as present: %+v", recorder.usage[0])
	}
}

func TestUsageAuditFeatureUpdatesPreserveExplicitVersions(t *testing.T) {
	recorder := &usageAuditRecorder{}
	component := NewComponent(Spec{Hooks: []HookSpec{}})
	component.usageOptions = UsageAuditOptions{SchemaVersion: "schema-custom", PolicyVersion: "policy-custom", ComponentVersion: "recorder-custom"}
	if err := component.SetUsageAuditStore(recorder); err != nil {
		t.Fatal(err)
	}
	if err := component.Init(runtime.NewRuntime()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = component.Stop() })
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	component.GetManager().Emit(ctx, State{Event: EventModelCallEnd})
	if err := component.FlushUsageAudit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(recorder.audit) != 0 || len(recorder.usage) != 0 {
		t.Fatal("explicit all-false switches were ignored")
	}
	component.SetUsageAuditFeatures(true, true)
	component.GetManager().Emit(ctx, State{Event: EventModelCallEnd, Error: "error", ErrorType: "provider_error", FallbackReason: "fallback"})
	if err := component.FlushUsageAudit(ctx); err != nil {
		t.Fatal(err)
	}
	if len(recorder.audit) != 1 || len(recorder.usage) != 1 {
		t.Fatal("feature update did not reach registered recorder")
	}
	audit, usage := recorder.audit[0], recorder.usage[0]
	if audit.SchemaVersion != "schema-custom" || audit.PolicyVersion != "policy-custom" || audit.ComponentVersion != "recorder-custom" || usage.SchemaVersion != "schema-custom" || usage.PolicyVersion != "policy-custom" {
		t.Fatalf("feature update replaced versions: %+v, %+v", audit, usage)
	}
	if audit.ReasonCode != "fallback" || usage.ReasonCode != "fallback" {
		t.Fatal("fallback must take precedence over generic error classification")
	}
}

type deadlineCheckingRecorder struct {
	t     *testing.T
	calls int
}

func (r *deadlineCheckingRecorder) check(ctx context.Context) error {
	r.t.Helper()
	r.calls++
	if err := ctx.Err(); err != nil {
		r.t.Errorf("persistence context canceled: %v", err)
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > usageAuditPersistenceTimeout {
		r.t.Error("persistence deadline is missing or unbounded")
	}
	if _, err := security.AccessContextFromContext(ctx); err != nil {
		r.t.Error("persistence lost trusted identity")
	}
	return nil
}

func (r *deadlineCheckingRecorder) RecordUsage(ctx context.Context, _ conversationstore.UsageEvent) error {
	return r.check(ctx)
}
func (r *deadlineCheckingRecorder) RecordAudit(ctx context.Context, _ conversationstore.AuditEvent) error {
	return r.check(ctx)
}

func TestUsageAuditPersistenceRetainsIdentityWithIndependentDeadline(t *testing.T) {
	recorder := &deadlineCheckingRecorder{t: t}
	ctx, cancel := context.WithCancel(security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT})))
	cancel()
	registration := NewUsageAuditRegistration(recorder, nil, &UsageAuditOptions{UsagePersistence: true, AuditEvents: true})
	if returned := registration.Hook(ctx, State{Event: EventModelCallEnd}); returned != ctx {
		t.Fatal("recorder changed the caller context")
	}
	if recorder.calls != 2 {
		t.Fatalf("writes = %d, want 2", recorder.calls)
	}
}

type independentDeadlineRecorder struct {
	auditExpired bool
	usageFresh   bool
}

func (r *independentDeadlineRecorder) RecordUsage(ctx context.Context, _ conversationstore.UsageEvent) error {
	r.usageFresh = ctx.Err() == nil
	return nil
}

func (r *independentDeadlineRecorder) RecordAudit(ctx context.Context, _ conversationstore.AuditEvent) error {
	<-ctx.Done()
	r.auditExpired = true
	return ctx.Err()
}

func TestUsageAuditWritesHaveIndependentDeadlines(t *testing.T) {
	recorder := &independentDeadlineRecorder{}
	record := newUsageAuditRecord(State{Event: EventModelCallEnd}, DefaultUsageAuditOptions(), usageAuditTestAccess())
	record.persist(context.Background(), recorder, slog.Default(), 10*time.Millisecond)
	if !recorder.usageFresh || !recorder.auditExpired {
		t.Fatalf("usage fresh/audit expired = %v/%v", recorder.usageFresh, recorder.auditExpired)
	}
}

func TestUsageAuditPersistsOnlyDurableBoundaries(t *testing.T) {
	wantAudit := map[Event]bool{
		EventInteractionStart: true, EventInteractionEnd: true,
		EventInteractionError: true, EventInteractionCancel: true,
		EventInteractionDegrade: true, EventModelCallEnd: true, EventToolCallEnd: true,
	}
	ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
	for _, event := range AllEvents() {
		t.Run(string(event), func(t *testing.T) {
			recorder := &usageAuditRecorder{}
			manager := NewManager(nil)
			if err := manager.Register(NewUsageAuditRegistration(recorder, nil)); err != nil {
				t.Fatal(err)
			}
			traceCalls := 0
			if err := manager.Register(Registration{Events: AllEvents(), Tools: []string{AllTools}, Hook: func(ctx context.Context, state State) context.Context { traceCalls++; return ctx }}); err != nil {
				t.Fatal(err)
			}
			manager.Emit(ctx, State{Event: event, ToolName: "tool", Error: "private failure", ErrorType: "provider_error"})
			want := 0
			if wantAudit[event] {
				want = 1
			}
			if len(recorder.audit) != want {
				t.Fatalf("audit writes = %d, want %d", len(recorder.audit), want)
			}
			if want == 1 && (recorder.audit[0].Status != "error" || recorder.audit[0].ReasonCode != "provider_error") {
				t.Fatalf("failure audit = %+v", recorder.audit[0])
			}
			usage := 0
			if event == EventModelCallEnd {
				usage = 1
			}
			if len(recorder.usage) != usage {
				t.Fatalf("usage writes = %d, want %d", len(recorder.usage), usage)
			}
			if traceCalls != 1 {
				t.Fatal("audit filtering suppressed a tracing event")
			}
		})
	}
}

func TestUsageAuditSingleModelInteractionWriteCounts(t *testing.T) {
	for _, outcome := range []struct {
		name, errorType string
		exceptional     Event
	}{
		{name: "success"},
		{name: "model error", errorType: "provider_error", exceptional: EventInteractionError},
		{name: "timeout", errorType: "deadline_exceeded", exceptional: EventInteractionError},
		{name: "cancel", errorType: "canceled", exceptional: EventInteractionCancel},
		{name: "panic", errorType: "panic", exceptional: EventInteractionError},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			recorder := &usageAuditRecorder{}
			manager := NewManager(nil)
			if err := manager.Register(NewUsageAuditRegistration(recorder, nil)); err != nil {
				t.Fatal(err)
			}
			ctx := security.WithAccessContext(context.Background(), security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT}))
			if outcome.name == "cancel" {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			for _, event := range []Event{EventInteractionStart, EventIterationStart, EventStageStart, EventModelCallStart} {
				manager.Emit(ctx, State{Event: event})
			}
			state := State{Event: EventModelCallEnd, CallID: "call"}
			if outcome.errorType != "" {
				state.Error, state.ErrorType = "private failure", outcome.errorType
				errorState := state
				errorState.Event = EventModelCallError
				manager.Emit(ctx, errorState)
			}
			manager.Emit(ctx, state)
			for _, event := range []Event{EventStageEnd, EventIterationEnd, outcome.exceptional, EventInteractionEnd} {
				if event != "" {
					state.Event = event
					manager.Emit(ctx, state)
				}
			}
			want := 3
			if outcome.exceptional != "" {
				want++
			}
			if len(recorder.audit) != want || len(recorder.usage) != 1 {
				t.Fatalf("audit/usage = %d/%d, want %d/1", len(recorder.audit), len(recorder.usage), want)
			}
			if recorder.usage[0].CallID != "call" || recorder.usage[0].ReasonCode != outcome.errorType {
				t.Fatalf("usage = %+v", recorder.usage[0])
			}
		})
	}
}

// blockingUsageAuditRecorder holds the writer inside RecordAudit/RecordUsage
// until the test releases it, emulating a slow or unavailable Store.
type blockingUsageAuditRecorder struct {
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
	writes      atomic.Int64
}

func newBlockingUsageAuditRecorder() *blockingUsageAuditRecorder {
	return &blockingUsageAuditRecorder{started: make(chan struct{}), release: make(chan struct{})}
}

func (r *blockingUsageAuditRecorder) block() {
	r.startOnce.Do(func() { close(r.started) })
	<-r.release
}

func (r *blockingUsageAuditRecorder) Release() {
	r.releaseOnce.Do(func() { close(r.release) })
}

func (r *blockingUsageAuditRecorder) RecordUsage(context.Context, conversationstore.UsageEvent) error {
	r.block()
	r.writes.Add(1)
	return nil
}

func (r *blockingUsageAuditRecorder) RecordAudit(context.Context, conversationstore.AuditEvent) error {
	r.block()
	r.writes.Add(1)
	return nil
}

func usageAuditTestAccess() security.AccessContext {
	return security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "user", AuthMethod: security.AuthMethodJWT})
}

func TestUsageAuditWriterKeepsPersistenceOffHotPath(t *testing.T) {
	recorder := newBlockingUsageAuditRecorder()
	writer := newUsageAuditWriter(recorder, nil, 8)
	// Cleanups run last-in-first-out: release the Store before waiting for the
	// writer, or Close would block on the recorder.
	t.Cleanup(writer.Close)
	t.Cleanup(recorder.Release)
	registration := newAsyncUsageAuditRegistration(writer, nil, func() UsageAuditOptions { return DefaultUsageAuditOptions() })
	ctx := security.WithAccessContext(context.Background(), usageAuditTestAccess())

	start := time.Now()
	registration.Hook(ctx, State{Event: EventModelCallEnd, SessionID: "session", InteractionID: "interaction", CallID: "call", EndedAt: time.Now()})
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("hook blocked for %v while the Store was unavailable", elapsed)
	}

	select {
	case <-recorder.started:
	case <-time.After(time.Second):
		t.Fatal("writer never reached the Store")
	}
	if writes := recorder.writes.Load(); writes != 0 {
		t.Fatalf("writes = %d before releasing the Store", writes)
	}

	recorder.Release()
	writer.Close()
	if writes := recorder.writes.Load(); writes != 2 {
		t.Fatalf("writes = %d, want audit and usage writes", writes)
	}
}

func TestUsageAuditWriterDropsRecordsWhenQueueIsFull(t *testing.T) {
	recorder := newBlockingUsageAuditRecorder()
	writer := newUsageAuditWriter(recorder, nil, 1)
	// Cleanups run last-in-first-out: release the Store before waiting for the
	// writer, or Close would block on the recorder.
	t.Cleanup(writer.Close)
	t.Cleanup(recorder.Release)
	record := newUsageAuditRecord(State{Event: EventInteractionEnd}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())

	writer.Enqueue(record)
	select {
	case <-recorder.started:
	case <-time.After(time.Second):
		t.Fatal("writer never reached the Store")
	}
	writer.Enqueue(record) // fills the single queue slot
	writer.Enqueue(record) // must be dropped, not block

	if dropped := writer.Dropped(); dropped != 1 {
		t.Fatalf("dropped = %d, want 1", dropped)
	}

	recorder.Release()
	writer.Close()
	if writes := recorder.writes.Load(); writes != 2 {
		t.Fatalf("writes = %d, want the queued records to be drained", writes)
	}
}

func TestUsageAuditWriterFlushWaitsForQueuedRecords(t *testing.T) {
	recorder := &usageAuditRecorder{}
	writer := newUsageAuditWriter(recorder, nil, 8)
	record := newUsageAuditRecord(State{Event: EventInteractionEnd}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	writer.Enqueue(record)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := writer.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if len(recorder.audit) != 1 {
		t.Fatalf("audit records = %d after Flush, want 1", len(recorder.audit))
	}
	writer.Close()
}

// ctxBlockingUsageAuditRecorder blocks each write until the test releases it
// or the write's own context ends, emulating a slow Store that still honors
// persistence deadlines.
type ctxBlockingUsageAuditRecorder struct {
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func newCtxBlockingUsageAuditRecorder() *ctxBlockingUsageAuditRecorder {
	return &ctxBlockingUsageAuditRecorder{started: make(chan struct{}), release: make(chan struct{})}
}

func (r *ctxBlockingUsageAuditRecorder) Release() {
	r.releaseOnce.Do(func() { close(r.release) })
}

func (r *ctxBlockingUsageAuditRecorder) block(ctx context.Context) error {
	r.startOnce.Do(func() { close(r.started) })
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *ctxBlockingUsageAuditRecorder) RecordUsage(ctx context.Context, _ conversationstore.UsageEvent) error {
	return r.block(ctx)
}

func (r *ctxBlockingUsageAuditRecorder) RecordAudit(ctx context.Context, _ conversationstore.AuditEvent) error {
	return r.block(ctx)
}

func TestUsageAuditWriterFlushYieldsEnqueueMuWhenQueueIsFull(t *testing.T) {
	recorder := newCtxBlockingUsageAuditRecorder()
	writer := newUsageAuditWriter(recorder, nil, 1)
	writer.shutdownTimeout = 50 * time.Millisecond
	t.Cleanup(writer.Close)
	t.Cleanup(recorder.Release)
	record := newUsageAuditRecord(State{Event: EventInteractionEnd}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())

	writer.Enqueue(record) // worker takes it and blocks in the Store
	select {
	case <-recorder.started:
	case <-time.After(time.Second):
		t.Fatal("writer never reached the Store")
	}
	if !writer.Enqueue(record) { // fills the single queue slot
		t.Fatal("queue should have one free slot")
	}

	flushDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		flushDone <- writer.Flush(ctx)
	}()

	// With the queue full, Flush must wait for space without pinning
	// enqueueMu: the Enqueue hot path must keep moving and Close must stay
	// within its shutdown budget instead of stalling behind Flush.
	enqueueDone := make(chan struct{})
	go func() {
		writer.Enqueue(record) // dropped: the queue is still full
		close(enqueueDone)
	}()
	select {
	case <-enqueueDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Enqueue blocked behind a full-queue Flush")
	}
	if dropped := writer.Dropped(); dropped != 1 {
		t.Fatalf("dropped = %d, want 1", dropped)
	}

	closeDone := make(chan struct{})
	go func() {
		writer.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Close blocked behind a full-queue Flush")
	}
	if err := <-flushDone; err != nil {
		t.Fatalf("Flush after Close: %v", err)
	}
	recorder.Release()
}

func TestUsageAuditWriterRejectsRecordsAfterClose(t *testing.T) {
	recorder := &usageAuditRecorder{}
	writer := newUsageAuditWriter(recorder, nil, 1)
	writer.Close()
	record := newUsageAuditRecord(State{Event: EventInteractionEnd}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	if writer.Enqueue(record) {
		t.Fatal("closed writer accepted a record")
	}
	stats := writer.Stats()
	if stats.DroppedStopped != 1 || stats.Dropped() != 1 || len(recorder.audit) != 0 {
		t.Fatalf("stats/audit = %+v/%d", stats, len(recorder.audit))
	}
}

type shutdownDeadlineRecorder struct {
	auditStarted chan struct{}
	usageErr     chan error
}

func (r *shutdownDeadlineRecorder) RecordAudit(ctx context.Context, _ conversationstore.AuditEvent) error {
	close(r.auditStarted)
	<-ctx.Done()
	return ctx.Err()
}

func (r *shutdownDeadlineRecorder) RecordUsage(ctx context.Context, _ conversationstore.UsageEvent) error {
	r.usageErr <- ctx.Err()
	return ctx.Err()
}

func TestUsageAuditWriterCloseBoundsActiveWriteAndQueue(t *testing.T) {
	recorder := &shutdownDeadlineRecorder{auditStarted: make(chan struct{}), usageErr: make(chan error, 1)}
	writer := newUsageAuditWriter(recorder, nil, 2)
	writer.persistenceTimeout = time.Second
	writer.shutdownTimeout = 20 * time.Millisecond
	active := newUsageAuditRecord(State{Event: EventModelCallEnd}, DefaultUsageAuditOptions(), usageAuditTestAccess())
	queued := newUsageAuditRecord(State{Event: EventInteractionEnd}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	if !writer.Enqueue(active) || !writer.Enqueue(queued) {
		t.Fatal("failed to enqueue shutdown test records")
	}
	select {
	case <-recorder.auditStarted:
	case <-time.After(time.Second):
		t.Fatal("writer never started the active audit write")
	}

	started := time.Now()
	writer.Close()
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("Close() exceeded the shutdown budget: %v", elapsed)
	}
	select {
	case err := <-recorder.usageErr:
		if err == nil {
			t.Fatal("usage write received a fresh context after shutdown deadline")
		}
	default:
		t.Fatal("active model record did not attempt its usage write")
	}
	stats := writer.Stats()
	if stats.DroppedShutdown != 1 || stats.Dropped() != 1 {
		t.Fatalf("shutdown drop stats = %+v", stats)
	}
}

func TestUsageAuditWriterCloseIsAnAcceptanceBarrier(t *testing.T) {
	const senders = 100
	recorder := &usageAuditRecorder{}
	writer := newUsageAuditWriter(recorder, nil, senders)
	record := newUsageAuditRecord(State{Event: EventInteractionEnd}, UsageAuditOptions{AuditEvents: true}, usageAuditTestAccess())
	start := make(chan struct{})
	var accepted atomic.Uint64
	var wg sync.WaitGroup
	for range senders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if writer.Enqueue(record) {
				accepted.Add(1)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		writer.Close()
	}()
	close(start)
	wg.Wait()

	stats := writer.Stats()
	if got := uint64(len(recorder.audit)); got != accepted.Load() {
		t.Fatalf("persisted/accepted = %d/%d", got, accepted.Load())
	}
	if stats.DroppedQueueFull != 0 || accepted.Load()+stats.DroppedStopped != senders {
		t.Fatalf("accepted/stats = %d/%+v", accepted.Load(), stats)
	}
}
