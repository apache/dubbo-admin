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

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
	storetest "dubbo-admin-ai/store/test"
	"dubbo-admin-ai/testutils"

	"github.com/firebase/genkit/go/ai"
)

func TestMemoryStore_ChatHistoryExcludesUnfinishedResults(t *testing.T) {
	s := NewMemoryStore()
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("chat", time.Now())
	if err := s.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	p, err := s.PrepareInteraction(ctx, access, session.ID, "request", "hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddHistoryToTurn(ctx, access, session.ID, p.TurnID, ai.NewUserMessage(ai.NewTextPart("question"))); err != nil {
		t.Fatal(err)
	}
	// A completed turn alone does not make an unfinished interaction result public.
	if err := s.CompleteInteraction(ctx, access, session.ID, p.InteractionID, p.TurnID, "private"); err != nil {
		t.Fatal(err)
	}
	interaction := s.interactions[p.InteractionID]
	interaction.Status = conversationstore.InteractionStatusFailed
	s.interactions[p.InteractionID] = interaction
	turns, err := s.ChatHistory(ctx, access, session.ID)
	if err != nil || len(turns) != 0 {
		t.Fatalf("history = %#v, err = %v", turns, err)
	}
}

func TestMemoryStore_ExplicitMemoryQuotaRelease(t *testing.T) {
	storetest.RunExplicitMemoryQuotaReleaseTests(t, func() conversationstore.BackendStore {
		return NewMemoryStore()
	}, func(t *testing.T, backend conversationstore.BackendStore, _ security.AccessContext) {
		backend.(*MemoryStore).quota.MaxTenantBytes = 1
	})
}

func TestMemoryStore_RecordTurnMemoryDependenciesIgnoresEmptyInput(t *testing.T) {
	s := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	if err := s.Create(ctx, access, &conversationstore.Session{ID: "empty-dependencies", TenantID: "tenant", OwnerID: "owner", Version: 1, Status: conversationstore.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	prepared, err := s.PrepareInteraction(ctx, access, "empty-dependencies", "empty", "empty", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	before := s.sessionBytesLocked("empty-dependencies")
	if err := s.RecordTurnMemoryDependencies(ctx, access, "empty-dependencies", prepared.TurnID, nil); err != nil {
		t.Fatal(err)
	}
	if after := s.sessionBytesLocked("empty-dependencies"); after != before {
		t.Fatalf("empty dependencies changed session bytes: before=%d after=%d", before, after)
	}
	if dependencies := s.history["empty-dependencies"].active[prepared.TurnID].dependencies; len(dependencies) != 0 {
		t.Fatalf("empty dependencies = %+v", dependencies)
	}
	if err := s.RecordTurnMemoryDependencies(ctx, access, "empty-dependencies", prepared.TurnID+1, nil); !errors.Is(err, conversationstore.ErrTurnNotFound) {
		t.Fatalf("empty dependencies skipped active Turn validation: %v", err)
	}
}

func TestAuditRecordsRetainCallIdentifiers(t *testing.T) {
	s := NewMemoryStore()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodJWT})
	ctx := security.WithAccessContext(context.Background(), access)
	events := []conversationstore.AuditEvent{
		{EventType: "interaction.start"},
		{EventType: "model_call.end", CallID: "model-1"},
		{EventType: "model_call.end", CallID: "model-2", Status: "error"},
		{EventType: "tool_call.end", ToolCallID: conversationstore.FingerprintToolCallID("interaction", "tool-1")},
		{EventType: "tool_call.end", ToolCallID: conversationstore.FingerprintToolCallID("interaction", "tool-2"), Status: "error"},
	}
	for _, event := range events {
		event.TenantID, event.InteractionID = "tenant", "interaction"
		if err := s.RecordAudit(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if s.auditEvents.Len() != len(events) {
		t.Fatalf("stored %d events", s.auditEvents.Len())
	}
	element := s.auditEvents.Front()
	for i, expected := range events {
		stored := element.Value.(conversationstore.AuditEvent)
		if stored.InteractionID != "interaction" || stored.CallID != expected.CallID || stored.ToolCallID != expected.ToolCallID {
			t.Fatalf("audit %d lost call identity: %+v", i, stored)
		}
		element = element.Next()
	}
}

func TestAuditRejectsRawToolCallID(t *testing.T) {
	s := NewMemoryStore()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodJWT})
	ctx := security.WithAccessContext(context.Background(), access)
	err := s.RecordAudit(ctx, conversationstore.AuditEvent{TenantID: "tenant", ToolCallID: "token=secret"})
	if !errors.Is(err, conversationstore.ErrInvalidAuditMetadata) {
		t.Fatalf("RecordAudit() error = %v", err)
	}
}

func TestBlockedRetryPreservesInteractionRecords(t *testing.T) {
	s := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	session := &conversationstore.Session{ID: "blocked-retry", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
	if err := s.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	a, err := s.PrepareInteraction(ctx, access, session.ID, "A", "hash-A", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailInteraction(ctx, access, session.ID, a.InteractionID, a.TurnID); err != nil {
		t.Fatal(err)
	}
	b, err := s.PrepareInteraction(ctx, access, session.ID, "B", "hash-B", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	beforeA, beforeB := s.interactions[a.InteractionID], s.interactions[b.InteractionID]
	nextTurnID := s.history[session.ID].nextID
	if _, err := s.PrepareInteraction(ctx, access, session.ID, "A", "hash-A", time.Minute); !errors.Is(err, conversationstore.ErrSessionBusy) {
		t.Fatalf("retry error = %v, want ErrSessionBusy", err)
	}
	if s.interactions[a.InteractionID] != beforeA || s.interactions[b.InteractionID] != beforeB || s.activeInteractions[session.ID] != b.InteractionID || s.history[session.ID].nextID != nextTurnID {
		t.Fatal("blocked retry changed interaction records or Session ownership")
	}
}

func TestCustomRetentionAppliesToDirectCreate(t *testing.T) {
	quota := conversationstore.DefaultQuotaPolicy()
	lifecycle := conversationstore.DefaultLifecyclePolicy()
	lifecycle.Retention = 2 * time.Hour
	store := NewMemoryStoreWithPolicies(quota, lifecycle)
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	session := &conversationstore.Session{ID: "custom-retention", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
	if err := store.Create(context.Background(), access, session); err != nil {
		t.Fatal(err)
	}
	stored := store.sessions[session.ID]
	if stored.ExpiresAt == nil || !stored.ExpiresAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("ExpiresAt = %v, want %v", stored.ExpiresAt, now.Add(2*time.Hour))
	}
}

func TestMemoryEntityQuotaBoundsInProcessConversationState(t *testing.T) {
	quota := conversationstore.DefaultQuotaPolicy()
	quota.MaxInMemoryEntities = 3
	store := NewMemoryStoreWithPolicy(quota)
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	session := &conversationstore.Session{ID: "entity-quota", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
	if err := store.Create(context.Background(), access, session); err != nil {
		t.Fatal(err)
	}
	prepared, err := store.PrepareInteraction(context.Background(), access, session.ID, "request", "hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddHistoryToTurn(context.Background(), access, session.ID, prepared.TurnID, ai.NewUserTextMessage("over limit")); err != conversationstore.ErrResourceExhausted {
		t.Fatalf("AddHistoryToTurn() error = %v, want ErrResourceExhausted", err)
	}
}

func TestCleanupReclaimsDeletedSessionsFromEntityQuota(t *testing.T) {
	quota := conversationstore.DefaultQuotaPolicy()
	quota.MaxInMemoryEntities = 2
	store := NewMemoryStoreWithPolicy(quota)
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	ctx := context.Background()
	now := time.Now()
	for _, id := range []string{"tombstone-1", "tombstone-2", "tombstone-3", "tombstone-4"} {
		session := &conversationstore.Session{ID: id, TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
		if err := store.Create(ctx, access, session); err != nil {
			t.Fatalf("Create(%q) error = %v", id, err)
		}
		if err := store.Delete(ctx, access, id); err != nil {
			t.Fatalf("Delete(%q) error = %v", id, err)
		}
		cleaned, err := store.DeleteExpired(ctx, security.SystemAccessContext(), now.Add(time.Second))
		if err != nil || cleaned != 1 {
			t.Fatalf("DeleteExpired() after %q = %d, %v; want 1, nil", id, cleaned, err)
		}
		if len(store.cleanupJobs) != 0 {
			t.Fatalf("cleanup jobs retained after finalizing %q: %d", id, len(store.cleanupJobs))
		}
	}
}

func TestCleanupReclaimsPublishedOutboxEvents(t *testing.T) {
	store := NewMemoryStore()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	ctx := context.Background()
	now := time.Now()
	session := &conversationstore.Session{ID: "outbox-reclaim", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, access, session.ID); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	for id, event := range store.outbox {
		publishedAt := now
		event.PublishedAt = &publishedAt
		store.outbox[id] = event
	}
	store.mu.Unlock()
	if cleaned, err := store.DeleteExpired(ctx, security.SystemAccessContext(), now.Add(time.Second)); err != nil || cleaned != 1 {
		t.Fatalf("DeleteExpired() = %d, %v; want 1, nil", cleaned, err)
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	if len(store.outbox) != 0 {
		t.Fatalf("published outbox events retained: %d", len(store.outbox))
	}
}

func TestAdoptLegacySessionsOnlyAdoptsFullyUnownedRows(t *testing.T) {
	now := time.Now()
	store := NewMemoryStore()
	store.sessions["legacy"] = conversationstore.Session{ID: "legacy", CreatedAt: now, UpdatedAt: now, Status: "active"}
	store.sessions["partial-tenant"] = conversationstore.Session{
		ID: "partial-tenant", TenantID: "tenant-existing", Version: 1, CreatedAt: now, UpdatedAt: now, Status: "active",
	}
	store.sessions["partial-owner"] = conversationstore.Session{
		ID: "partial-owner", OwnerID: "owner-existing", Version: 1, CreatedAt: now, UpdatedAt: now, Status: "active",
	}

	adopted, err := store.AdoptLegacySessions(context.Background(), security.SystemAccessContext(), "tenant-a", "owner-a")
	if err != nil || adopted != 1 {
		t.Fatalf("AdoptLegacySessions() = %d, %v, want 1, nil", adopted, err)
	}
	if got := store.sessions["legacy"]; got.TenantID != "tenant-a" || got.OwnerID != "owner-a" || got.Version != 1 || got.ExpiresAt == nil {
		t.Fatalf("adopted legacy session = %+v", got)
	}
	if got := store.sessions["partial-tenant"]; got.TenantID != "tenant-existing" || got.OwnerID != "" {
		t.Fatalf("partial tenant session changed: %+v", got)
	}
	if got := store.sessions["partial-owner"]; got.TenantID != "" || got.OwnerID != "owner-existing" {
		t.Fatalf("partial owner session changed: %+v", got)
	}
}

func TestListDerivedArtifactsForCleanupFindsInconsistentSources(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now()
	store.sessions["healthy"] = conversationstore.Session{ID: "healthy", TenantID: "tenant-a", Status: conversationstore.SessionStatusActive}
	store.sessions["mismatched"] = conversationstore.Session{ID: "mismatched", TenantID: "tenant-a", Status: conversationstore.SessionStatusActive}
	for _, artifact := range []conversationstore.DerivedArtifact{
		{ID: "healthy", TenantID: "tenant-a", CanonicalSourceID: "session:healthy", Status: "active", CreatedAt: now},
		{ID: "invalid", TenantID: "tenant-a", CanonicalSourceID: "invalid", Status: "active", CreatedAt: now},
		{ID: "missing", TenantID: "tenant-a", CanonicalSourceID: "session:missing", Status: "active", CreatedAt: now},
		{ID: "tenant-mismatch", TenantID: "tenant-b", CanonicalSourceID: "session:mismatched", Status: "active", CreatedAt: now},
	} {
		store.derivedArtifacts[artifact.ID] = artifact
	}

	pending, err := store.ListDerivedArtifactsForCleanup(context.Background(), security.SystemAccessContext(), now, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(pending))
	for i := range pending {
		ids = append(ids, pending[i].ID)
	}
	sort.Strings(ids)
	want := []string{"invalid", "missing", "tenant-mismatch"}
	if len(ids) != len(want) {
		t.Fatalf("cleanup candidates = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("cleanup candidates = %v, want %v", ids, want)
		}
	}
}

func TestCleanupJobProjectsEarliestArtifactRetry(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	session := &conversationstore.Session{ID: "retry-projection", TenantID: "tenant", OwnerID: "owner", Version: 1, Status: conversationstore.SessionStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	canonicalID := "session:" + session.ID
	for _, id := range []string{"artifact-a", "artifact-b"} {
		artifact := conversationstore.DerivedArtifact{ID: id, TenantID: "tenant", CanonicalSourceID: canonicalID, Kind: "test", Locator: "test://" + id}
		if err := store.RegisterDerivedArtifact(ctx, security.SystemAccessContext(), artifact); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Delete(ctx, access, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteExpired(ctx, security.SystemAccessContext(), now.Add(time.Second), 10); err != nil {
		t.Fatal(err)
	}

	failedA := now.Add(2 * time.Second)
	if err := store.MarkDerivedArtifactCleanupFailed(ctx, security.SystemAccessContext(), "artifact-a", "A_FAILED", failedA); err != nil {
		t.Fatal(err)
	}
	if job := store.cleanupJobs[canonicalID]; job.NextRetryAt != nil {
		t.Fatalf("NextRetryAt = %v, want nil while artifact-b is immediately eligible", job.NextRetryAt)
	}
	failedB := failedA.Add(time.Second)
	if err := store.MarkDerivedArtifactCleanupFailed(ctx, security.SystemAccessContext(), "artifact-b", "B_FAILED", failedB); err != nil {
		t.Fatal(err)
	}
	wantA := conversationstore.DerivedArtifactRetryAt(failedA, 1)
	if job := store.cleanupJobs[canonicalID]; job.NextRetryAt == nil || !job.NextRetryAt.Equal(wantA) {
		t.Fatalf("NextRetryAt = %v, want earliest %v", job.NextRetryAt, wantA)
	}
	if err := store.MarkDerivedArtifactDeleted(ctx, security.SystemAccessContext(), "artifact-a"); err != nil {
		t.Fatal(err)
	}
	wantB := conversationstore.DerivedArtifactRetryAt(failedB, 1)
	if job := store.cleanupJobs[canonicalID]; job.NextRetryAt == nil || !job.NextRetryAt.Equal(wantB) {
		t.Fatalf("NextRetryAt after deleting artifact-a = %v, want %v", job.NextRetryAt, wantB)
	}
}

func TestBlockedCleanupPreservesCleanupJobFailure(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	session := &conversationstore.Session{ID: "blocked-job", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	canonicalID := "session:" + session.ID
	artifact := conversationstore.DerivedArtifact{ID: "blocked-job-artifact", TenantID: "tenant", CanonicalSourceID: canonicalID, Kind: "test", Locator: "test://artifact"}
	if err := store.RegisterDerivedArtifact(ctx, security.SystemAccessContext(), artifact); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, access, session.ID); err != nil {
		t.Fatal(err)
	}
	// The first scan blocks on the artifact. It must leave the job's failure
	// state to the artifact cleanup path.
	if cleaned, err := store.DeleteExpired(ctx, security.SystemAccessContext(), now.Add(time.Second), 10); err != nil || cleaned != 0 {
		t.Fatalf("blocked DeleteExpired() = %d, %v; want 0, nil", cleaned, err)
	}
	if job := store.cleanupJobs[canonicalID]; job.Attempts != 0 || job.LastErrorCode != "" {
		t.Fatalf("blocked sweep mutated cleanup job before artifact failure: %+v", job)
	}

	failedAt := now.Add(2 * time.Second)
	if err := store.MarkDerivedArtifactCleanupFailed(ctx, security.SystemAccessContext(), artifact.ID, "CLEANUP_FAILED", failedAt); err != nil {
		t.Fatal(err)
	}
	// Still inside the artifact backoff: the scan must not overwrite the real
	// failure code or count a retry that never ran.
	if _, err := store.DeleteExpired(ctx, security.SystemAccessContext(), failedAt.Add(30*time.Second), 10); err != nil {
		t.Fatal(err)
	}
	if job := store.cleanupJobs[canonicalID]; job.Attempts != 1 || job.LastErrorCode != "CLEANUP_FAILED" {
		t.Fatalf("cleanup job after blocked retry = %+v, want attempts=1 code=CLEANUP_FAILED", job)
	}
}

func TestPruneReleasedToolBatchesDeletesSummaryInspections(t *testing.T) {
	s := NewMemoryStore()
	s.summaryChecks = map[string]map[string]conversationstore.SummaryInspection{}
	count := conversationstore.MaxRecoveryToolBatches + 1
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("batch-%d", i)
		s.toolBatches[id] = conversationstore.ToolBatch{ID: id, SessionID: "prune-inspection", TurnID: uint64(i), Sequence: 1, Version: 1}
		if s.summaryChecks["prune-inspection"] == nil {
			s.summaryChecks["prune-inspection"] = map[string]conversationstore.SummaryInspection{}
		}
		s.summaryChecks["prune-inspection"]["batch:"+id] = conversationstore.SummaryInspection{Rule: conversationstore.SummaryInspectionRule, Version: 1}
	}
	before := s.sessionBytesLocked("prune-inspection")
	expired, err := json.Marshal(s.toolBatches["batch-1"])
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.pruneReleasedToolBatchesLocked("prune-inspection")
	after := s.sessionBytesLocked("prune-inspection")
	s.mu.Unlock()
	want := before - int64(len(expired)) - conversationstore.SummaryInspectionBytes
	if after != want || len(s.toolBatches) != conversationstore.MaxRecoveryToolBatches || len(s.summaryChecks["prune-inspection"]) != conversationstore.MaxRecoveryToolBatches {
		t.Fatalf("prune accounting = %d, want %d; batches=%d checks=%d", after, want, len(s.toolBatches), len(s.summaryChecks["prune-inspection"]))
	}
	if _, ok := s.summaryChecks["prune-inspection"]["batch:batch-1"]; ok {
		t.Fatal("expired batch inspection was retained")
	}
}

func TestCommitSummaryAllowsShrinkAboveReducedQuota(t *testing.T) {
	s := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	if err := s.Create(ctx, access, &conversationstore.Session{ID: "summary-shrink", TenantID: "tenant", OwnerID: "owner", Version: 1, Status: conversationstore.SessionStatusActive, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	terminal, err := s.PrepareInteraction(ctx, access, "summary-shrink", "terminal", "terminal", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddHistoryToTurn(ctx, access, "summary-shrink", terminal.TurnID, ai.NewUserTextMessage("objective")); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteInteraction(ctx, access, "summary-shrink", terminal.InteractionID, terminal.TurnID, "done"); err != nil {
		t.Fatal(err)
	}
	active, err := s.PrepareInteraction(ctx, access, "summary-shrink", "active", "active", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.OpenHistorySnapshot(ctx, access, "summary-shrink", active.TurnID, 0)
	if err != nil {
		t.Fatal(err)
	}
	read := conversationstore.SummaryReadRequest{Snapshot: snap, MaxBytes: 8192}
	batch, err := s.ReadSummaryBatch(ctx, access, read)
	if err != nil || !batch.Done {
		t.Fatalf("ReadSummaryBatch() = %+v, %v", batch, err)
	}
	source := batch.Source
	value := conversationstore.Summary{TenantID: "tenant", OwnerID: "owner", SessionID: "summary-shrink", Version: 1, SourceUpper: snap.Upper, Target: snap.Target, SchemaVersion: conversationstore.SummarySchemaVersion, TemplateVersion: "test", Model: "test", Covered: batch.Next.After}
	value.Payload = conversationstore.SummaryPayload{Goals: []conversationstore.SummaryStatement{{Text: strings.Repeat("old objective ", 200), Sources: []string{source}}}}
	value.Sources = conversationstore.SummarySources(value.Payload)
	if err := s.CommitSummary(ctx, access, conversationstore.SummaryCommit{Read: read, Digest: batch.Digest, Value: value}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddHistoryToTurn(ctx, access, "summary-shrink", active.TurnID, ai.NewUserTextMessage("next objective")); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteInteraction(ctx, access, "summary-shrink", active.InteractionID, active.TurnID, "done"); err != nil {
		t.Fatal(err)
	}
	active, err = s.PrepareInteraction(ctx, access, "summary-shrink", "next", "next", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	snap, err = s.OpenHistorySnapshot(ctx, access, "summary-shrink", active.TurnID, 0)
	if err != nil {
		t.Fatal(err)
	}
	read = conversationstore.SummaryReadRequest{Snapshot: snap, Cursor: conversationstore.SummaryCursorFor(&value), MaxBytes: 8192}
	batch, err = s.ReadSummaryBatch(ctx, access, read)
	if err != nil || !batch.Done {
		t.Fatalf("second ReadSummaryBatch() = %+v, %v", batch, err)
	}
	before := s.sessionBytesLocked("summary-shrink")
	s.quota.MaxSessionBytes = before - 1
	s.quota.MaxTenantBytes = s.tenantBytesLocked("tenant") - 1
	value.Version = 2
	value.SourceUpper = snap.Upper
	value.Target = snap.Target
	value.Covered = batch.Next.After
	value.Payload.Goals[0].Text = "small"
	value.Sources = conversationstore.SummarySources(value.Payload)
	if err := s.CommitSummary(ctx, access, conversationstore.SummaryCommit{Read: read, Digest: batch.Digest, ExpectedVersion: 1, Value: value}); err != nil {
		t.Fatalf("shrinking above reduced quota failed: %v", err)
	}
	if after := s.sessionBytesLocked("summary-shrink"); after >= before {
		t.Fatalf("summary bytes did not shrink: before=%d after=%d", before, after)
	}
	stored, err := s.GetSummary(ctx, access, "summary-shrink")
	if err != nil || stored.Version != 2 || stored.Payload.Goals[0].Text != "small" {
		t.Fatalf("updated summary = %+v, %v", stored, err)
	}
}

func TestPrepareInteractionRetryPrunesReleasedToolBatches(t *testing.T) {
	s := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	if err := s.Create(ctx, access, &conversationstore.Session{ID: "retry-prune", TenantID: "tenant", OwnerID: "owner", Version: 1, Status: conversationstore.SessionStatusActive, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	prepared, err := s.PrepareInteraction(ctx, access, "retry-prune", "retry", "request", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < conversationstore.MaxRecoveryToolBatches+1; i++ {
		batch := conversationstore.ToolBatch{
			ID: fmt.Sprintf("retry-batch-%d", i), TenantID: "tenant", OwnerID: "owner", SessionID: "retry-prune",
			TurnID: prepared.TurnID, InteractionID: prepared.InteractionID, Sequence: uint64(i + 1), Version: 1, SchemaVersion: "v1",
			Calls: []conversationstore.ToolCall{{ID: fmt.Sprintf("call-%d", i), Name: "lookup", Input: json.RawMessage(`{}`), Status: "pending"}},
		}
		if err := s.CreateToolBatch(ctx, access, batch); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	interaction := s.interactions[prepared.InteractionID]
	interaction.LeaseExpiresAt = time.Now().Add(-time.Second)
	s.interactions[prepared.InteractionID] = interaction
	s.mu.Unlock()
	retried, err := s.PrepareInteraction(ctx, access, "retry-prune", "retry", "request", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if retried.TurnID == prepared.TurnID {
		t.Fatal("retry reused the expired Turn")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.toolBatches) != conversationstore.MaxRecoveryToolBatches {
		t.Fatalf("retained released batches = %d, want %d", len(s.toolBatches), conversationstore.MaxRecoveryToolBatches)
	}
	if _, ok := s.toolBatches["retry-batch-0"]; ok {
		t.Fatal("oldest released batch was not pruned")
	}
}

func TestCloneMessagePreservesMetadataIntegerPrecision(t *testing.T) {
	original := ai.NewMessage(ai.RoleUser, map[string]any{"resourceId": int64(9007199254740993)})
	cloned, err := cloneMessage(original)
	if err != nil {
		t.Fatalf("cloneMessage() error = %v", err)
	}
	if got := cloned.Metadata["resourceId"]; got != json.Number("9007199254740993") {
		t.Fatalf("cloned metadata resourceId = %#v, want json.Number(9007199254740993)", got)
	}
	clonedJSON, err := json.Marshal(cloned)
	if err != nil {
		t.Fatalf("marshal cloned message error = %v", err)
	}
	if !strings.Contains(string(clonedJSON), "9007199254740993") {
		t.Fatalf("cloned message JSON = %s, want resourceId 9007199254740993 preserved", clonedJSON)
	}
}

func TestSummarySnapshotRequiresBoundRunningInteraction(t *testing.T) {
	for _, scenario := range []string{"valid", "missing", "wrong session", "wrong turn", "not running", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			s := NewMemoryStore()
			ctx := context.Background()
			access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
			now := time.Now()
			if err := s.Create(ctx, access, &conversationstore.Session{ID: "snapshot-lease", TenantID: "tenant", OwnerID: "owner", Version: 1, Status: conversationstore.SessionStatusActive, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			active, err := s.PrepareInteraction(ctx, access, "snapshot-lease", "active", "active", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			interaction := s.interactions[active.InteractionID]
			switch scenario {
			case "missing":
				delete(s.interactions, active.InteractionID)
			case "wrong session":
				interaction.SessionID = "other"
				s.interactions[active.InteractionID] = interaction
			case "wrong turn":
				interaction.TurnID++
				s.interactions[active.InteractionID] = interaction
			case "not running":
				interaction.Status = conversationstore.InteractionStatusCompleted
				s.interactions[active.InteractionID] = interaction
			case "expired":
				interaction.LeaseExpiresAt = time.Now().Add(-time.Second)
				s.interactions[active.InteractionID] = interaction
			}
			s.mu.Unlock()
			_, err = s.OpenHistorySnapshot(ctx, access, "snapshot-lease", active.TurnID, 0)
			if scenario == "valid" && err != nil {
				t.Fatal(err)
			}
			if scenario != "valid" && !errors.Is(err, conversationstore.ErrContextConflict) {
				t.Fatalf("OpenHistorySnapshot() error = %v, want ErrContextConflict", err)
			}
		})
	}
}

func TestMemoryStore_StandaloneTurnLease(t *testing.T) {
	s := NewMemoryStore()
	ctx := context.Background()
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: security.AuthMethodStatic})
	now := time.Now()
	sess := &conversationstore.Session{ID: "unclaimed", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}
	if err := s.Create(ctx, access, sess); err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(ctx, access, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginTurn(ctx, access, sess.ID); !errors.Is(err, conversationstore.ErrSessionBusy) {
		t.Fatalf("fresh turn must remain busy: %v", err)
	}
	created := now.Add(-s.lifecycle.InteractionLease - time.Hour)
	s.history[sess.ID].active[turn].createdAt = created
	if err := s.AddHistoryToTurn(ctx, access, sess.ID, turn, ai.NewUserTextMessage("still active")); err != nil {
		t.Fatal(err)
	}
	if !s.history[sess.ID].active[turn].createdAt.Equal(created) {
		t.Fatal("appending a message changed the turn creation time")
	}
	if _, err := s.PrepareInteraction(ctx, access, sess.ID, "new", "new", time.Minute); !errors.Is(err, conversationstore.ErrSessionBusy) {
		t.Fatalf("recent message must renew the lease: %v", err)
	}
	s.history[sess.ID].active[turn].lastMessageAt = now.Add(-s.lifecycle.InteractionLease)
	if _, err := s.PrepareInteraction(ctx, access, sess.ID, "new", "new", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.AddHistoryToTurn(ctx, access, sess.ID, turn, ai.NewUserTextMessage("late")); !errors.Is(err, conversationstore.ErrTurnNotFound) {
		t.Fatalf("idle turn was not reclaimed: %v", err)
	}
}
