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

package gormstore_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
	gormstore "dubbo-admin-ai/store/gorm"
	storetest "dubbo-admin-ai/store/test"
	"dubbo-admin-ai/testutils"

	"github.com/firebase/genkit/go/ai"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newSQLiteStore(t *testing.T, path string, limits ...int) *gormstore.GormStore {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db.DB() error = %v", err)
	}
	// SQLite permits only one writer. Production MySQL/PostgreSQL stores use
	// row locks; serialize this test backend so concurrent contract tests assert
	// transaction ordering instead of driver-level SQLITE_BUSY errors.
	sqlDB.SetMaxOpenConns(1)
	store, err := gormstore.NewGormStore(db, limits...)
	if err != nil {
		t.Fatalf("NewGormStore() error = %v", err)
	}
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

type legacySessionModel struct {
	ID        string `gorm:"primaryKey;size:64"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Status    string
}

func (legacySessionModel) TableName() string { return "ai_sessions" }

func TestGormStore_Contract(t *testing.T) {
	storetest.RunStoreContractTests(t, func() conversationstore.BackendStore {
		return newSQLiteStore(t, filepath.Join(t.TempDir(), "contract.db"), 3)
	}, 3)
}

func TestGormStore_ChatHistoryWithLegacyMessageRoles(t *testing.T) {
	s := newSQLiteStore(t, filepath.Join(t.TempDir(), "legacy-roles.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("legacy-roles", time.Now())
	if err := s.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	p, err := s.PrepareInteraction(ctx, access, session.ID, "request", "hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddHistoryToTurn(ctx, access, session.ID, p.TurnID,
		ai.NewSystemMessage(ai.NewTextPart("private")),
		ai.NewUserMessage(ai.NewTextPart("check "), nil, ai.NewTextPart("logs")),
		ai.NewModelTextMessage("intermediate")); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteInteraction(ctx, access, session.ID, p.InteractionID, p.TurnID, "answer"); err != nil {
		t.Fatal(err)
	}
	// Older rows carry the role only in the message payload.
	for name, role := range map[string]any{"NULL": nil, "empty": ""} {
		t.Run(name, func(t *testing.T) {
			if err := s.DB().Model(&gormstore.MessageModel{}).Where("turn_id = ?", p.TurnID).UpdateColumn("role", role).Error; err != nil {
				t.Fatal(err)
			}
			turns, err := s.ChatHistory(ctx, access, session.ID)
			if err != nil || len(turns) != 1 || turns[0].Question != "check logs" || turns[0].Answer != "answer" {
				t.Fatalf("history = %#v, err = %v", turns, err)
			}
		})
	}
}

func TestGormStore_ChatHistoryReadsBinaryAnswer(t *testing.T) {
	s := newSQLiteStore(t, filepath.Join(t.TempDir(), "history.db"))
	ctx, access := context.Background(), testutils.TestAccess()
	session := testutils.TestSession("binary-answer", time.Now())
	if err := s.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	p, err := s.PrepareInteraction(ctx, access, session.ID, "r", "h", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddHistoryToTurn(ctx, access, session.ID, p.TurnID, ai.NewUserTextMessage("question")); err != nil {
		t.Fatal(err)
	}
	const answer = "ok\x00done"
	if err := s.CompleteInteraction(ctx, access, session.ID, p.InteractionID, p.TurnID, answer); err != nil {
		t.Fatal(err)
	}
	// Simulate the binary representation when the local writer predates it.
	if !s.DB().Migrator().HasColumn(&gormstore.InteractionModel{}, "result_payload") {
		if err := s.DB().Exec("ALTER TABLE ai_interactions ADD COLUMN result_payload BLOB").Error; err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Exec("UPDATE ai_interactions SET result = '', result_payload = ? WHERE id = ?", []byte(answer), p.InteractionID).Error; err != nil {
			t.Fatal(err)
		}
	}
	history, err := s.ChatHistory(ctx, access, session.ID)
	if err != nil || len(history) != 1 || history[0].Answer != answer {
		t.Fatalf("history=%#v err=%v", history, err)
	}
}

func TestGormStore_ChatHistoryRequiresCompletedInteraction(t *testing.T) {
	s := newSQLiteStore(t, filepath.Join(t.TempDir(), "incomplete.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("incomplete", time.Now())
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
	if err := s.CompleteInteraction(ctx, access, session.ID, p.InteractionID, p.TurnID, "private"); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{conversationstore.InteractionStatusFailed, "missing"} {
		t.Run(status, func(t *testing.T) {
			q := s.DB().Model(&gormstore.InteractionModel{}).Where("id = ?", p.InteractionID)
			if status == "missing" {
				q = q.Delete(&gormstore.InteractionModel{})
			} else {
				q = q.UpdateColumn("status", status)
			}
			if q.Error != nil {
				t.Fatal(q.Error)
			}
			if turns, err := s.ChatHistory(ctx, access, session.ID); err != nil || len(turns) != 0 {
				t.Fatalf("history = %#v, err = %v", turns, err)
			}
		})
	}
}

func TestGormStore_CompilationContract(t *testing.T) {
	storetest.RunCompilationContractTests(t, func() conversationstore.BackendStore {
		return newSQLiteStore(t, filepath.Join(t.TempDir(), "compilation.db"), 10)
	})
}

func TestGormStore_BlockedRetryPreservesRecords(t *testing.T) {
	s := newSQLiteStore(t, filepath.Join(t.TempDir(), "blocked.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("blocked-session", time.Now())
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
	if _, err := s.PrepareInteraction(ctx, access, session.ID, "B", "hash-B", time.Minute); err != nil {
		t.Fatal(err)
	}
	readInteractions := func() []gormstore.InteractionModel {
		t.Helper()
		var records []gormstore.InteractionModel
		if err := s.DB().Order("id").Find(&records).Error; err != nil {
			t.Fatal(err)
		}
		return records
	}
	before := readInteractions()
	if _, err := s.PrepareInteraction(ctx, access, session.ID, "A", "hash-A", time.Minute); !errors.Is(err, conversationstore.ErrSessionBusy) {
		t.Fatalf("retry error = %v, want ErrSessionBusy", err)
	}
	if after := readInteractions(); !reflect.DeepEqual(before, after) {
		t.Fatalf("blocked retry changed interactions: before=%#v after=%#v", before, after)
	}
}

func TestGormStore_ResolvesOnlyDuplicateInteractionInsert(t *testing.T) {
	for _, outcome := range []string{"completed", "running", "conflict", "database-error"} {
		t.Run(outcome, func(t *testing.T) {
			s := newSQLiteStore(t, filepath.Join(t.TempDir(), "race.db"))
			ctx := context.Background()
			access := testutils.TestAccess()
			session := testutils.TestSession("race-session", time.Now())
			if err := s.Create(ctx, access, session); err != nil {
				t.Fatal(err)
			}
			original, err := s.PrepareInteraction(ctx, access, session.ID, "key", "hash", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if outcome != "running" {
				if err := s.CompleteInteraction(ctx, access, session.ID, original.InteractionID, original.TurnID, "answer"); err != nil {
					t.Fatal(err)
				}
			} else {
				// Model the Session snapshot before the winning transaction claimed it.
				if err := s.DB().Model(&gormstore.SessionModel{}).Where("id = ?", session.ID).Update("active_interaction_id", nil).Error; err != nil {
					t.Fatal(err)
				}
			}
			injected := false
			queryFailure := errors.New("query failed")
			// Hide the winner from the first lookup. The following real SQLite
			// unique constraint failure exercises translation with TranslateError off.
			if err := s.DB().Callback().Query().After("gorm:query").Register("test:interaction-race", func(tx *gorm.DB) {
				if !injected && tx.Statement.Table == "ai_interactions" {
					injected = true
					if outcome == "database-error" {
						tx.AddError(queryFailure)
					} else {
						tx.AddError(gorm.ErrRecordNotFound)
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			hash := "hash"
			if outcome == "conflict" {
				hash = "other-hash"
			}
			prepared, err := s.PrepareInteraction(ctx, access, session.ID, "key", hash, time.Minute)
			switch outcome {
			case "completed":
				if err != nil || prepared == nil || !prepared.Replayed || prepared.Result != "answer" || prepared.InteractionID != original.InteractionID {
					t.Fatalf("duplicate insert replay = %#v, %v", prepared, err)
				}
			case "running":
				if !errors.Is(err, conversationstore.ErrInteractionInProgress) {
					t.Fatalf("duplicate insert error = %v, want ErrInteractionInProgress", err)
				}
			case "conflict":
				if !errors.Is(err, conversationstore.ErrIdempotencyConflict) {
					t.Fatalf("duplicate insert error = %v, want ErrIdempotencyConflict", err)
				}
			case "database-error":
				if !errors.Is(err, queryFailure) || prepared != nil {
					t.Fatalf("database error masked: %#v, %v", prepared, err)
				}
			}
			var count int64
			if err := s.DB().Model(&gormstore.TurnModel{}).Where("session_id = ?", session.ID).Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("Turn count after rollback = %d, %v, want 1", count, err)
			}
		})
	}
}

func TestGormStore_SummaryContract(t *testing.T) {
	storetest.RunSummaryContractTests(t, func() conversationstore.BackendStore {
		return newSQLiteStore(t, filepath.Join(t.TempDir(), "summary.db"), 20)
	})
}

func TestGormStore_QuotaContract(t *testing.T) {
	storetest.RunQuotaContractTests(t, func(quota conversationstore.QuotaPolicy) conversationstore.BackendStore {
		path := filepath.Join(t.TempDir(), "quota.db")
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		sqlDB, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		sqlDB.SetMaxOpenConns(1)
		store, err := gormstore.NewGormStoreWithPolicy(db, quota)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	})
}

func TestGormStore_UsageAuditContract(t *testing.T) {
	storetest.RunUsageAuditContractTests(t, func() conversationstore.UsageAuditMaintenanceStore {
		return newSQLiteStore(t, filepath.Join(t.TempDir(), "usage-audit.db"), 3)
	})
}

func TestGormStore_MigratesAndAdoptsLegacySessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&legacySessionModel{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.Create(&legacySessionModel{ID: "legacy", CreatedAt: now, UpdatedAt: now, Status: "active"}).Error; err != nil {
		t.Fatal(err)
	}
	store, err := gormstore.NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate() legacy schema error = %v", err)
	}
	access := testutils.TestAccess()
	partialTenant := gormstore.SessionModel{ID: "partial-tenant", TenantID: "tenant-existing", CreatedAt: now, UpdatedAt: now, Status: "active", Version: 1}
	partialOwner := gormstore.SessionModel{ID: "partial-owner", OwnerID: "owner-existing", CreatedAt: now, UpdatedAt: now, Status: "active", Version: 1}
	if err := store.DB().Create(&partialTenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.DB().Create(&partialOwner).Error; err != nil {
		t.Fatal(err)
	}

	adopted, err := store.AdoptLegacySessions(context.Background(), security.SystemAccessContext(), access.Subject.TenantID, access.Subject.UserID)
	if err != nil || adopted != 1 {
		t.Fatalf("AdoptLegacySessions() = %d, %v", adopted, err)
	}
	got, err := store.Get(context.Background(), access, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if got.TenantID != access.Subject.TenantID || got.OwnerID != access.Subject.UserID || got.Version != 1 || got.ExpiresAt == nil {
		t.Fatalf("adopted session = %+v", got)
	}
	for id, want := range map[string][2]string{
		"partial-tenant": {"tenant-existing", ""},
		"partial-owner":  {"", "owner-existing"},
	} {
		var row gormstore.SessionModel
		if err := store.DB().First(&row, "id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		if row.TenantID != want[0] || row.OwnerID != want[1] {
			t.Fatalf("partially owned session %q changed to tenant=%q owner=%q", id, row.TenantID, row.OwnerID)
		}
	}
	admin := security.MustAccessContext(security.Subject{
		TenantID: access.Subject.TenantID, UserID: "admin", Scopes: []string{security.ScopeSessionAdmin}, AuthMethod: security.AuthMethodStatic,
	})
	for _, id := range []string{"partial-tenant", "partial-owner"} {
		if _, err := store.Get(context.Background(), admin, id); !errors.Is(err, conversationstore.ErrSessionNotFound) {
			t.Fatalf("admin Get(%q) error = %v, want ErrSessionNotFound", id, err)
		}
	}
	listed, err := store.List(context.Background(), admin)
	if err != nil {
		t.Fatalf("admin List() error = %v", err)
	}
	for _, session := range listed {
		if session.ID == "partial-tenant" || session.ID == "partial-owner" {
			t.Fatalf("admin List() returned partially owned session %+v", session)
		}
	}
}

func TestGormStore_DeleteExpiredPageCleansUnadoptedSessions(t *testing.T) {
	ctx := context.Background()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "legacy-expiry.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&legacySessionModel{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-48 * time.Hour)
	// Both expired rows have NULL ownership and the same cursor timestamp.
	if err := db.Create(&[]legacySessionModel{
		{ID: "old-a", CreatedAt: old, UpdatedAt: old, Status: "active"},
		{ID: "old-b", CreatedAt: old, UpdatedAt: old, Status: "active"},
		{ID: "recent", CreatedAt: now, UpdatedAt: now, Status: "active"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	s, err := gormstore.NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	access := testutils.TestAccess()
	if err := s.Create(ctx, access, testutils.TestSession("owned", now)); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, access, "owned"); err != nil {
		t.Fatal(err)
	}

	var cursor conversationstore.CleanupCursor
	for _, id := range []string{"old-a", "old-b", "owned"} {
		deleted, next, err := s.DeleteExpiredPage(ctx, security.SystemAccessContext(), now, cursor, 1)
		if err != nil || deleted != 1 || !next.Valid || next.ID != id {
			t.Fatalf("cleanup page for %s = %d, %+v, %v", id, deleted, next, err)
		}
		cursor = next
	}
	var live int64
	if err := db.Model(&gormstore.SessionModel{}).Where("id = ? AND tenant_id IS NULL AND owner_id IS NULL AND status = ?", "recent", conversationstore.SessionStatusActive).Count(&live).Error; err != nil || live != 1 {
		t.Fatalf("unexpired unowned sessions = %d, %v", live, err)
	}
	var usage gormstore.TenantUsageModel
	if err := db.First(&usage, "tenant_id = ?", "").Error; err != nil || usage.SessionCount != 1 {
		t.Fatalf("unowned usage = %+v, %v", usage, err)
	}
}

func TestGormStore_DeleteExpiredWithIncompleteOwnership(t *testing.T) {
	s := newSQLiteStore(t, filepath.Join(t.TempDir(), "partial-expiry.db"))
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	rows := []gormstore.SessionModel{
		{ID: "empty"},
		{ID: "no-tenant", OwnerID: "owner"},
		{ID: "no-owner", TenantID: "tenant"},
		{ID: "blank-owner", TenantID: "tenant", OwnerID: " "},
	}
	for i := range rows {
		rows[i].CreatedAt, rows[i].UpdatedAt = old, old
		rows[i].Status = conversationstore.SessionStatusActive
	}
	if err := s.DB().Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteExpired(context.Background(), security.SystemAccessContext(), now)
	if err != nil || deleted != len(rows) {
		t.Fatalf("DeleteExpired() = %d, %v, want %d", deleted, err, len(rows))
	}
}

func TestGormStore_AdoptLegacySessionsMigratesTenantUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-usage.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&legacySessionModel{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.Create(&legacySessionModel{ID: "legacy-usage", CreatedAt: now, UpdatedAt: now, Status: "active"}).Error; err != nil {
		t.Fatal(err)
	}
	store, err := gormstore.NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	access := testutils.TestAccess()

	// The one-time backfill cannot know the future owning tenant, so it books
	// the legacy Session under the unowned tenant.
	var legacyUsage gormstore.TenantUsageModel
	if err := store.DB().Where("tenant_id = ?", "").First(&legacyUsage).Error; err != nil {
		t.Fatalf("unowned tenant usage row error = %v", err)
	}
	if legacyUsage.SessionCount != 1 {
		t.Fatalf("unowned tenant session_count = %d, want 1", legacyUsage.SessionCount)
	}

	adopted, err := store.AdoptLegacySessions(ctx, security.SystemAccessContext(), access.Subject.TenantID, access.Subject.UserID)
	if err != nil || adopted != 1 {
		t.Fatalf("AdoptLegacySessions() = %d, %v; want 1, nil", adopted, err)
	}
	var targetUsage gormstore.TenantUsageModel
	if err := store.DB().Where("tenant_id = ?", access.Subject.TenantID).First(&targetUsage).Error; err != nil {
		t.Fatalf("target tenant usage row error = %v", err)
	}
	if targetUsage.SessionCount != 1 {
		t.Fatalf("target tenant session_count = %d, want 1", targetUsage.SessionCount)
	}
	if err := store.DB().Where("tenant_id = ?", "").First(&legacyUsage).Error; err != nil {
		t.Fatalf("unowned tenant usage row after adoption error = %v", err)
	}
	if legacyUsage.SessionCount != 0 {
		t.Fatalf("unowned tenant session_count after adoption = %d, want 0", legacyUsage.SessionCount)
	}

	// Writing to an adopted Session must not report quota exhaustion, which is
	// what happened when the destination usage row was missing.
	if err := store.AddHistory(ctx, access, "legacy-usage", ai.NewUserTextMessage("hello")); err != nil {
		t.Fatalf("AddHistory() on adopted Session error = %v", err)
	}
	if err := store.DB().Where("tenant_id = ?", access.Subject.TenantID).First(&targetUsage).Error; err != nil {
		t.Fatal(err)
	}
	if targetUsage.StoredBytes == 0 {
		t.Fatal("target tenant stored_bytes = 0 after writing to an adopted Session")
	}

	// Adoption is idempotent: a second call claims nothing and moves nothing.
	if again, err := store.AdoptLegacySessions(ctx, security.SystemAccessContext(), access.Subject.TenantID, access.Subject.UserID); err != nil || again != 0 {
		t.Fatalf("second AdoptLegacySessions() = %d, %v; want 0, nil", again, err)
	}

	// Cleanup must release the counters that moved with the Session.
	if err := store.Delete(ctx, access, "legacy-usage"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.DeleteExpiredPage(ctx, security.SystemAccessContext(), time.Now().Add(time.Second), conversationstore.CleanupCursor{}, 10); err != nil {
		t.Fatalf("DeleteExpiredPage() error = %v", err)
	}
	if err := store.DB().Where("tenant_id = ?", access.Subject.TenantID).First(&targetUsage).Error; err != nil {
		t.Fatal(err)
	}
	if targetUsage.SessionCount != 0 || targetUsage.StoredBytes != 0 {
		t.Fatalf("target tenant usage after cleanup = %+v, want zero", targetUsage)
	}
}

func TestGormStore_BlockedCleanupPreservesCleanupJobFailure(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "cleanup-job.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	now := time.Now()
	session := &conversationstore.Session{
		ID: "cleanup-job-blocked", TenantID: access.Subject.TenantID, OwnerID: access.Subject.UserID,
		Version: 1, CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive,
	}
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	artifact := conversationstore.DerivedArtifact{
		ID: "cleanup-job-artifact", TenantID: access.Subject.TenantID,
		CanonicalSourceID: "session:" + session.ID, Kind: "test", Locator: "test://artifact",
	}
	if err := store.RegisterDerivedArtifact(ctx, security.SystemAccessContext(), artifact); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, access, session.ID); err != nil {
		t.Fatal(err)
	}
	if cleaned, err := store.DeleteExpired(ctx, security.SystemAccessContext(), now.Add(time.Second), 10); err != nil || cleaned != 0 {
		t.Fatalf("blocked DeleteExpired() = %d, %v; want 0, nil", cleaned, err)
	}
	canonicalID := "session:" + session.ID
	var job gormstore.CleanupJobModel
	if err := store.DB().Where("canonical_source_id = ?", canonicalID).First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.Attempts != 0 || job.LastErrorCode != "" {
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
	if err := store.DB().Where("canonical_source_id = ?", canonicalID).First(&job).Error; err != nil {
		t.Fatal(err)
	}
	if job.Attempts != 1 || job.LastErrorCode != "CLEANUP_FAILED" {
		t.Fatalf("cleanup job after blocked retry = %+v, want attempts=1 code=CLEANUP_FAILED", job)
	}
}

func TestGormStore_UsesExactIdentityComparison(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "identity.db"))
	now := time.Now()
	expiresAt := now.Add(time.Hour)
	for _, session := range []gormstore.SessionModel{
		{ID: "case-tenant", TenantID: "TEST-TENANT", OwnerID: "test-user", Version: 1, CreatedAt: now, UpdatedAt: now, ExpiresAt: &expiresAt, Status: "active"},
		{ID: "case-owner", TenantID: "test-tenant", OwnerID: "TEST-USER", Version: 1, CreatedAt: now, UpdatedAt: now, ExpiresAt: &expiresAt, Status: "active"},
	} {
		if err := store.DB().Create(&session).Error; err != nil {
			t.Fatalf("seed case-variant session %q: %v", session.ID, err)
		}
	}
	access := testutils.TestAccess()
	for _, id := range []string{"case-tenant", "case-owner"} {
		if _, err := store.Get(context.Background(), access, id); !errors.Is(err, conversationstore.ErrSessionNotFound) {
			t.Fatalf("Get(%q) error = %v, want ErrSessionNotFound", id, err)
		}
	}
}

func TestGormStore_CustomRetentionBackfillsLegacySession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom-retention.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&legacySessionModel{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	if err := db.Create(&legacySessionModel{ID: "legacy-retention", CreatedAt: now, UpdatedAt: now, Status: conversationstore.SessionStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	lifecycle := conversationstore.DefaultLifecyclePolicy()
	lifecycle.Retention = 2 * time.Hour
	store, err := gormstore.NewGormStoreWithPolicies(db, conversationstore.DefaultQuotaPolicy(), lifecycle)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var row gormstore.SessionModel
	if err := store.DB().First(&row, "id = ?", "legacy-retention").Error; err != nil {
		t.Fatal(err)
	}
	if row.ExpiresAt == nil || !row.ExpiresAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("ExpiresAt = %v, want %v", row.ExpiresAt, now.Add(2*time.Hour))
	}
}

func TestGormStore_ReconciliationFindsInconsistentDerivedArtifacts(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "orphan-artifact.db"))
	now := time.Now()
	for _, session := range []gormstore.SessionModel{
		{ID: "healthy", TenantID: "tenant-a", OwnerID: "owner", Status: conversationstore.SessionStatusActive, CreatedAt: now, UpdatedAt: now},
		{ID: "mismatched", TenantID: "tenant-a", OwnerID: "owner", Status: conversationstore.SessionStatusActive, CreatedAt: now, UpdatedAt: now},
	} {
		if err := store.DB().Create(&session).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, artifact := range []gormstore.DerivedArtifactModel{
		{ID: "healthy", TenantID: "tenant-a", CanonicalSourceID: "session:healthy", SourceSessionID: "healthy", Kind: "test", Locator: "test://healthy", Status: "active", CreatedAt: now, UpdatedAt: now},
		{ID: "invalid", TenantID: "tenant-a", CanonicalSourceID: "invalid", SourceSessionID: "", Kind: "test", Locator: "test://invalid", Status: "active", CreatedAt: now, UpdatedAt: now},
		{ID: "missing", TenantID: "tenant-a", CanonicalSourceID: "session:missing", SourceSessionID: "missing", Kind: "test", Locator: "test://missing", Status: "active", CreatedAt: now, UpdatedAt: now},
		{ID: "tenant-mismatch", TenantID: "tenant-b", CanonicalSourceID: "session:mismatched", SourceSessionID: "mismatched", Kind: "test", Locator: "test://tenant-mismatch", Status: "active", CreatedAt: now, UpdatedAt: now},
	} {
		if err := store.DB().Create(&artifact).Error; err != nil {
			t.Fatal(err)
		}
	}
	pending, err := store.ListDerivedArtifactsForCleanup(context.Background(), security.SystemAccessContext(), now.Add(time.Second), 10)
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
	if err := store.MarkDerivedArtifactCleanupFailed(context.Background(), security.SystemAccessContext(), "missing", "CLEANUP_FAILED", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var job gormstore.CleanupJobModel
	if err := store.DB().First(&job, "canonical_source_id = ?", "session:missing").Error; err != nil {
		t.Fatal(err)
	}
	if job.Status != "cleanup_failed" || job.LastErrorCode != "CLEANUP_FAILED" || job.Attempts != 1 {
		t.Fatalf("cleanup job = %+v", job)
	}
}

func TestGormStore_CleanupJobProjectsEarliestArtifactRetry(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "retry-projection.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	now := time.Now()
	session := testutils.TestSession("retry-projection", now)
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	canonicalID := "session:" + session.ID
	for _, id := range []string{"artifact-a", "artifact-b"} {
		artifact := conversationstore.DerivedArtifact{ID: id, TenantID: access.Subject.TenantID, CanonicalSourceID: canonicalID, Kind: "test", Locator: "test://" + id}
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
	var job gormstore.CleanupJobModel
	if err := store.DB().First(&job, "canonical_source_id = ?", canonicalID).Error; err != nil {
		t.Fatal(err)
	}
	if job.NextRetryAt != nil {
		t.Fatalf("NextRetryAt = %v, want nil while artifact-b is immediately eligible", job.NextRetryAt)
	}
	failedB := failedA.Add(time.Second)
	if err := store.MarkDerivedArtifactCleanupFailed(ctx, security.SystemAccessContext(), "artifact-b", "B_FAILED", failedB); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().First(&job, "canonical_source_id = ?", canonicalID).Error; err != nil {
		t.Fatal(err)
	}
	wantA := conversationstore.DerivedArtifactRetryAt(failedA, 1)
	if job.NextRetryAt == nil || !job.NextRetryAt.Equal(wantA) {
		t.Fatalf("NextRetryAt = %v, want earliest %v", job.NextRetryAt, wantA)
	}
	if err := store.MarkDerivedArtifactDeleted(ctx, security.SystemAccessContext(), "artifact-a"); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().First(&job, "canonical_source_id = ?", canonicalID).Error; err != nil {
		t.Fatal(err)
	}
	wantB := conversationstore.DerivedArtifactRetryAt(failedB, 1)
	if job.NextRetryAt == nil || !job.NextRetryAt.Equal(wantB) {
		t.Fatalf("NextRetryAt after deleting artifact-a = %v, want %v", job.NextRetryAt, wantB)
	}
}

func TestGormStore_LocalCleanupDoesNotMarkOutboxPublished(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "outbox.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	now := time.Now()
	session := testutils.TestSession("outbox-session", now)
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, access, session.ID); err != nil {
		t.Fatal(err)
	}
	if deleted, err := store.DeleteExpired(ctx, security.SystemAccessContext(), now.Add(time.Second)); err != nil || deleted != 1 {
		t.Fatalf("DeleteExpired() = %d, %v; want 1, nil", deleted, err)
	}

	var event gormstore.OutboxEventModel
	if err := store.DB().First(&event, "aggregate_id = ?", "session:"+session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if event.PublishedAt != nil {
		t.Fatalf("PublishedAt = %v; local cleanup is not outbox publication", event.PublishedAt)
	}
	var job gormstore.CleanupJobModel
	if err := store.DB().First(&job, "canonical_source_id = ?", "session:"+session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if job.Status != "completed" {
		t.Fatalf("cleanup job status = %q, want completed", job.Status)
	}
}

func TestGormStore_MigrateBackfillPreservesActivityAndCountsBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migrate-backfill.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(
		&gormstore.SessionModel{}, &gormstore.TurnModel{}, &gormstore.MessageModel{},
		&gormstore.InteractionModel{}, &gormstore.TenantUsageModel{},
	); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	lastActivity := now.Add(-time.Hour)
	session := gormstore.SessionModel{ID: "backfill-session", TenantID: "tenant", OwnerID: "owner", Version: 1, CreatedAt: lastActivity, UpdatedAt: lastActivity, Status: conversationstore.SessionStatusActive}
	result := "你好世界"
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	interaction := gormstore.InteractionModel{
		ID: "backfill-interaction", TenantID: "tenant", OwnerID: "owner", SessionID: session.ID,
		IdempotencyKey: "key", RequestHash: "hash", Status: conversationstore.InteractionStatusCompleted,
		Attempt: 1, Result: result, LeaseExpiresAt: now, CreatedAt: lastActivity, UpdatedAt: lastActivity,
	}
	if err := db.Create(&interaction).Error; err != nil {
		t.Fatal(err)
	}
	payload := []byte("abc\x00def")
	interaction.ID, interaction.IdempotencyKey = "binary-reply", "other"
	interaction.Result, interaction.ResultPayload = "", payload
	if err := db.Create(&interaction).Error; err != nil {
		t.Fatal(err)
	}
	store, err := gormstore.NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	var row gormstore.SessionModel
	if err := store.DB().First(&row, "id = ?", session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !row.UpdatedAt.Equal(lastActivity) {
		t.Fatalf("Migrate() rewrote UpdatedAt = %v, want %v", row.UpdatedAt, lastActivity)
	}
	wantBytes := int64(len(result) + len(payload))
	if row.StoredBytes != wantBytes {
		t.Fatalf("StoredBytes = %d, want %d UTF-8 bytes", row.StoredBytes, wantBytes)
	}
	var usage gormstore.TenantUsageModel
	if err := store.DB().First(&usage, "tenant_id = ?", "tenant").Error; err != nil {
		t.Fatal(err)
	}
	if usage.StoredBytes != wantBytes || usage.SessionCount != 1 {
		t.Fatalf("tenant usage = %+v, want stored_bytes %d and session_count 1", usage, wantBytes)
	}
}

func TestGormStore_MigrateUsageBackfillRunsOnce(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "migrate-ledger.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("ledger-session", time.Now())
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	// Simulate counters that another replica keeps updating. A repeated
	// Migrate must not reset them.
	if err := store.DB().Model(&gormstore.TenantUsageModel{}).Where("tenant_id = ?", access.Subject.TenantID).UpdateColumn("stored_bytes", 987654).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var usage gormstore.TenantUsageModel
	if err := store.DB().First(&usage, "tenant_id = ?", access.Subject.TenantID).Error; err != nil {
		t.Fatal(err)
	}
	if usage.StoredBytes != 987654 {
		t.Fatalf("stored_bytes after repeated Migrate = %d, want 987654", usage.StoredBytes)
	}
}

func TestGormStore_RollingMigrationPreservesActiveTurn(t *testing.T) {
	ctx, a := context.Background(), testutils.TestAccess()
	path := filepath.Join(t.TempDir(), "rolling.db")
	writer := newSQLiteStore(t, path)
	session := testutils.TestSession("rolling", time.Now())
	if err := writer.Create(ctx, a, session); err != nil {
		t.Fatal(err)
	}
	turn, err := writer.BeginTurn(ctx, a, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.AddHistoryToTurn(ctx, a, session.ID, turn, ai.NewUserTextMessage("hello")); err != nil {
		t.Fatal(err)
	}
	replica := newSQLiteStore(t, path)
	// An older turn with recent messages is also live.
	if err := writer.DB().Model(&gormstore.TurnModel{}).Where("id = ?", turn).
		UpdateColumn("created_at", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if err := replica.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := replica.PrepareInteraction(ctx, a, session.ID, "other", "other", time.Minute); !errors.Is(err, conversationstore.ErrSessionBusy) {
		t.Fatalf("prepare while original writer is active: %v", err)
	}
	if err := writer.AddHistoryToTurn(ctx, a, session.ID, turn, ai.NewModelTextMessage("answer")); err != nil {
		t.Fatal(err)
	}
	if err := writer.NextTurnForTurn(ctx, a, session.ID, turn); err != nil {
		t.Fatal(err)
	}
	got, err := replica.AllMemory(ctx, a, session.ID)
	if err != nil || len(got) != 2 || got[0].Text() != "hello" || got[1].Text() != "answer" {
		t.Fatalf("history after rolling restart = %#v, %v", got, err)
	}
}

func TestGormStore_IdleTurnReleasesQuota(t *testing.T) {
	for _, path := range []string{"migration", "prepare", "begin", "upgrade"} {
		t.Run(path, func(t *testing.T) {
			ctx, a := context.Background(), testutils.TestAccess()
			db := newSQLiteStore(t, ":memory:").DB()
			quota := conversationstore.DefaultQuotaPolicy()
			quota.MaxSessionBytes, quota.MaxTenantBytes = 90, 90
			s, err := gormstore.NewGormStoreWithPolicy(db, quota)
			if err != nil {
				t.Fatal(err)
			}
			session := testutils.TestSession("idle", time.Now())
			if err := s.Create(ctx, a, session); err != nil {
				t.Fatal(err)
			}
			turn, err := s.BeginTurn(ctx, a, session.ID)
			if err != nil {
				t.Fatal(err)
			}
			msg := ai.NewUserTextMessage("work in progress")
			if err := s.AddHistoryToTurn(ctx, a, session.ID, turn, msg); err != nil {
				t.Fatal(err)
			}
			if path == "upgrade" {
				// The legacy turn has messages but no counters or usage migration marker.
				for _, stmt := range []string{
					"ALTER TABLE ai_turns DROP COLUMN stored_bytes",
					"ALTER TABLE ai_turns DROP COLUMN event_count",
				} {
					if err := db.Exec(stmt).Error; err != nil {
						t.Fatal(err)
					}
				}
				if err := db.Migrator().DropTable(&gormstore.SchemaMigrationModel{}); err != nil {
					t.Fatal(err)
				}
				if err := s.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				var active gormstore.TurnModel
				if err := db.First(&active, turn).Error; err != nil {
					t.Fatal(err)
				}
				if active.EventCount != 1 || active.StoredBytes == 0 {
					t.Errorf("upgraded turn: events=%d bytes=%d", active.EventCount, active.StoredBytes)
				}
			}
			expireStandaloneTurn(t, db, session.ID)
			if path == "migration" {
				if err := s.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				var count int64
				if err := db.Model(&gormstore.TurnModel{}).Where("id = ?", turn).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("stale turn count = %d, %v", count, err)
				}
			}
			var next uint64
			if path == "prepare" {
				p, err := s.PrepareInteraction(ctx, a, session.ID, "new", "new", time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				next = p.TurnID
			} else {
				next, err = s.BeginTurn(ctx, a, session.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			var sessionRow gormstore.SessionModel
			var usage gormstore.TenantUsageModel
			if err := db.First(&sessionRow, "id = ?", session.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&usage, "tenant_id = ?", a.Subject.TenantID).Error; err != nil {
				t.Fatal(err)
			}
			if sessionRow.StoredBytes != 0 || usage.StoredBytes != 0 {
				t.Fatalf("leaked bytes: session=%d tenant=%d", sessionRow.StoredBytes, usage.StoredBytes)
			}
			if err := s.AddHistoryToTurn(ctx, a, session.ID, next, msg); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func expireStandaloneTurn(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	var turn gormstore.TurnModel
	if err := db.First(&turn, "session_id = ? AND completed_at IS NULL", id).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&turn).UpdateColumn("created_at", old).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&gormstore.MessageModel{}).Where("turn_id = ?", turn.ID).UpdateColumn("created_at", old).Error; err != nil {
		t.Fatal(err)
	}
}

func TestGormStore_RestartDropsIdleLegacyTurn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.db")
	ctx := context.Background()
	access := testutils.TestAccess()
	first := newSQLiteStore(t, path)
	session := testutils.TestSession("restart-session", time.Now())
	if err := first.Create(ctx, access, session); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := first.AddHistory(ctx, access, session.ID, ai.NewSystemTextMessage("system"), ai.NewUserTextMessage("hello")); err != nil {
		t.Fatalf("AddHistory() error = %v", err)
	}
	if err := first.NextTurn(ctx, access, session.ID); err != nil {
		t.Fatalf("NextTurn() error = %v", err)
	}
	if err := first.AddHistory(ctx, access, session.ID, ai.NewModelTextMessage("answer")); err != nil {
		t.Fatalf("second AddHistory() error = %v", err)
	}
	expireStandaloneTurn(t, first.DB(), session.ID)
	if err := first.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}

	second := newSQLiteStore(t, path)
	got, err := second.AllMemory(ctx, access, session.ID)
	if err != nil {
		t.Fatalf("AllMemory() after restart error = %v", err)
	}
	if len(got) != 2 || got[0].Text() != "system" || got[1].Text() != "hello" {
		t.Fatalf("AllMemory() after restart = %#v, want only the archived Turn", got)
	}
}

func TestGormStore_RestartPreservesLeasedInteraction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leased.db")
	ctx := context.Background()
	access := testutils.TestAccess()
	first := newSQLiteStore(t, path)
	session := testutils.TestSession("leased-session", time.Now())
	if err := first.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}
	prepared, err := first.PrepareInteraction(ctx, access, session.ID, "request-1", "hash-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.AddHistoryToTurn(ctx, access, session.ID, prepared.TurnID, ai.NewUserTextMessage("hello")); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := newSQLiteStore(t, path)
	if _, err := second.PrepareInteraction(ctx, access, session.ID, "request-1", "hash-1", time.Minute); !errors.Is(err, conversationstore.ErrInteractionInProgress) {
		t.Fatalf("PrepareInteraction() after restart error = %v, want ErrInteractionInProgress", err)
	}
}

func TestGormStore_ReleasesUsageForDiscardedTurns(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "usage.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("usage-session", time.Now())
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatal(err)
	}

	assertStoredBytes := func(want int64) {
		t.Helper()
		var sessionRow gormstore.SessionModel
		if err := store.DB().First(&sessionRow, "id = ?", session.ID).Error; err != nil {
			t.Fatal(err)
		}
		var tenantRow gormstore.TenantUsageModel
		if err := store.DB().First(&tenantRow, "tenant_id = ?", access.Subject.TenantID).Error; err != nil {
			t.Fatal(err)
		}
		if sessionRow.StoredBytes != want || tenantRow.StoredBytes != want {
			t.Fatalf("stored bytes = session %d, tenant %d; want %d", sessionRow.StoredBytes, tenantRow.StoredBytes, want)
		}
	}

	prepared, err := store.PrepareInteraction(ctx, access, session.ID, "failed-request", "failed-hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddHistoryToTurn(ctx, access, session.ID, prepared.TurnID, ai.NewUserTextMessage("partial response")); err != nil {
		t.Fatal(err)
	}
	var failedTurn gormstore.TurnModel
	if err := store.DB().First(&failedTurn, "id = ?", prepared.TurnID).Error; err != nil {
		t.Fatal(err)
	}
	if failedTurn.StoredBytes == 0 {
		t.Fatal("failed Turn stored no bytes")
	}
	assertStoredBytes(failedTurn.StoredBytes)
	if err := store.FailInteraction(ctx, access, session.ID, prepared.InteractionID, prepared.TurnID); err != nil {
		t.Fatal(err)
	}
	assertStoredBytes(0)

	turnID, err := store.BeginTurn(ctx, access, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddHistoryToTurn(ctx, access, session.ID, turnID, ai.NewUserTextMessage("abort me")); err != nil {
		t.Fatal(err)
	}
	var turn gormstore.TurnModel
	if err := store.DB().First(&turn, "id = ?", turnID).Error; err != nil {
		t.Fatal(err)
	}
	assertStoredBytes(turn.StoredBytes)
	if err := store.AbortTurnForTurn(ctx, access, session.ID, turnID); err != nil {
		t.Fatal(err)
	}
	assertStoredBytes(0)

	expired, err := store.PrepareInteraction(ctx, access, session.ID, "expired-request", "expired-hash", time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddHistoryToTurn(ctx, access, session.ID, expired.TurnID, ai.NewUserTextMessage("stale")); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.PrepareInteraction(ctx, access, session.ID, "expired-request", "expired-hash", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.TurnID == expired.TurnID {
		t.Fatalf("recovered Turn ID = %d, want a replacement", recovered.TurnID)
	}
	assertStoredBytes(0)
	var activeTurns int64
	if err := store.DB().Model(&gormstore.TurnModel{}).Where("session_id = ? AND completed_at IS NULL", session.ID).Count(&activeTurns).Error; err != nil {
		t.Fatal(err)
	}
	if activeTurns != 1 {
		t.Fatalf("active Turn count = %d, want 1", activeTurns)
	}
}

func TestGormStore_MultiInstanceSharedDataAndDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	ctx := context.Background()
	access := testutils.TestAccess()
	first := newSQLiteStore(t, path)
	second := newSQLiteStore(t, path)
	session := testutils.TestSession("shared-session", time.Now())
	if err := first.Create(ctx, access, session); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := first.AddHistory(ctx, access, session.ID, ai.NewUserTextMessage("from-first")); err != nil {
		t.Fatalf("first AddHistory() error = %v", err)
	}
	got, err := second.WindowMemory(ctx, access, session.ID)
	if err != nil {
		t.Fatalf("second WindowMemory() error = %v", err)
	}
	if len(got) != 1 || got[0].Text() != "from-first" {
		t.Fatalf("second WindowMemory() = %#v, want first instance message", got)
	}
	if err := second.Delete(ctx, access, session.ID); err != nil {
		t.Fatalf("second Delete() error = %v", err)
	}
	if _, err := first.AllMemory(ctx, access, session.ID); !errors.Is(err, conversationstore.ErrSessionNotFound) {
		t.Fatalf("first AllMemory() after shared delete error = %v, want ErrSessionNotFound", err)
	}
}

func TestGormStore_AddHistoryRollsBackWhenMessageWriteFails(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "rollback.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("rollback-session", time.Now())
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// Fail after the Message INSERT callback has run. AddHistory must roll back
	// both that write and the Turn created earlier in the same transaction.
	if err := store.DB().Callback().Create().After("gorm:create").Register(
		"test:fail_message_create",
		func(tx *gorm.DB) {
			if tx.Statement.Table == "ai_messages" {
				tx.AddError(errors.New("injected message write failure"))
			}
		},
	); err != nil {
		t.Fatalf("register failure callback error = %v", err)
	}

	if err := store.AddHistory(ctx, access, session.ID, ai.NewUserTextMessage("should rollback")); err == nil {
		t.Fatal("AddHistory() succeeded, want injected write failure")
	}

	var turnCount int64
	if err := store.DB().Model(&gormstore.TurnModel{}).
		Where("session_id = ?", session.ID).Count(&turnCount).Error; err != nil {
		t.Fatalf("count turns error = %v", err)
	}
	if turnCount != 0 {
		t.Fatalf("turn count after rollback = %d, want 0", turnCount)
	}

	var messageCount int64
	if err := store.DB().Model(&gormstore.MessageModel{}).Count(&messageCount).Error; err != nil {
		t.Fatalf("count messages error = %v", err)
	}
	if messageCount != 0 {
		t.Fatalf("message count after rollback = %d, want 0", messageCount)
	}
}

func TestGormStore_MessageSequenceIsUniquePerTurn(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "sequence.db"))
	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("sequence-session", time.Now())
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := store.AddHistory(ctx, access, session.ID, ai.NewUserTextMessage("first")); err != nil {
		t.Fatalf("AddHistory() error = %v", err)
	}

	var turn gormstore.TurnModel
	if err := store.DB().Where("session_id = ?", session.ID).First(&turn).Error; err != nil {
		t.Fatalf("find turn error = %v", err)
	}
	duplicate := &gormstore.MessageModel{
		TurnID:    turn.ID,
		Sequence:  0,
		Payload:   []byte(`{"role":"user","content":[{"text":"duplicate"}]}`),
		CreatedAt: time.Now(),
	}
	if err := store.DB().Create(duplicate).Error; err == nil {
		t.Fatal("duplicate (turn_id, sequence) insert succeeded, want unique constraint error")
	}

	var count int64
	if err := store.DB().Model(&gormstore.MessageModel{}).
		Where("turn_id = ?", turn.ID).Count(&count).Error; err != nil {
		t.Fatalf("count messages error = %v", err)
	}
	if count != 1 {
		t.Fatalf("message count after duplicate insert = %d, want 1", count)
	}
}

func TestGormStore_DeleteExpiredDoesNotDeleteRefreshedSession(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "expired-race.db"))
	now := time.Now()
	access := testutils.TestAccess()
	session := testutils.TestSession("expired-race-session", now.Add(-25*time.Hour))
	session.ExpiresAt = nil
	if err := store.Create(context.Background(), access, session); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	// Simulate another instance refreshing the row after cleanup has selected it
	// but before cleanup revalidates it for deletion.
	refreshed := false
	if err := store.DB().Callback().Query().After("gorm:after_query").Register(
		"test:refresh_expired_session",
		func(tx *gorm.DB) {
			if refreshed {
				return
			}
			rows, ok := tx.Statement.Dest.(*[]gormstore.SessionModel)
			if !ok || len(*rows) == 0 {
				return
			}
			refreshed = true
			if err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE ai_sessions SET updated_at = ?, expires_at = ? WHERE id = ?", now, now.Add(24*time.Hour), session.ID).Error; err != nil {
				tx.AddError(err)
			}
		},
	); err != nil {
		t.Fatalf("register refresh callback error = %v", err)
	}

	deleted, err := store.DeleteExpired(context.Background(), security.SystemAccessContext(), now)
	if err != nil {
		t.Fatalf("DeleteExpired() error = %v", err)
	}
	if deleted != 0 {
		t.Fatalf("DeleteExpired() = %d, want 0 for refreshed session", deleted)
	}
	if _, err := store.Get(context.Background(), access, session.ID); err != nil {
		t.Fatalf("Get() after refreshed cleanup error = %v", err)
	}
}

func TestGormStore_NoForeignKeysAndInvalidPayload(t *testing.T) {
	store := newSQLiteStore(t, filepath.Join(t.TempDir(), "schema.db"))
	var count int
	for _, table := range []string{"ai_sessions", "ai_turns", "ai_messages"} {
		if err := store.DB().Raw("SELECT count(*) FROM pragma_foreign_key_list(?)", table).Scan(&count).Error; err != nil {
			t.Fatalf("foreign key inspection for %s error = %v", table, err)
		}
		if count != 0 {
			t.Fatalf("table %s has %d foreign keys", table, count)
		}
	}

	ctx := context.Background()
	access := testutils.TestAccess()
	session := testutils.TestSession("invalid-payload", time.Now())
	if err := store.Create(ctx, access, session); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := store.AddHistory(ctx, access, session.ID, ai.NewUserTextMessage("valid")); err != nil {
		t.Fatalf("AddHistory() error = %v", err)
	}
	var turn gormstore.TurnModel
	if err := store.DB().Where("session_id = ?", session.ID).First(&turn).Error; err != nil {
		t.Fatalf("find turn error = %v", err)
	}
	if err := store.DB().Model(&gormstore.MessageModel{}).Where("turn_id = ?", turn.ID).Update("payload", []byte("{")).Error; err != nil {
		t.Fatalf("corrupt payload error = %v", err)
	}
	_, err := store.WindowMemory(ctx, access, session.ID)
	if !containsMessageDecodeError(err) {
		t.Fatalf("WindowMemory() error = %v, want decode error", err)
	}
}

func containsMessageDecodeError(err error) bool {
	return err != nil && len(err.Error()) >= len("failed to decode message") &&
		err.Error()[:len("failed to decode message")] == "failed to decode message"
}

func TestGormStore_CleanupDefersUnreadableLedger(t *testing.T) {
	s := newSQLiteStore(t, ":memory:")
	ctx := context.Background()
	owner, system := testutils.TestAccess(), security.SystemAccessContext()
	now := time.Now().UTC()
	expired := testutils.TestSession("expired", now.Add(-50*time.Hour))
	if err := s.Create(ctx, owner, expired); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveMemory(ctx, owner, conversationstore.MemoryWrite{
		Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference",
		FactKey: "response.language", Value: "Chinese",
	}); err != nil {
		t.Fatal(err)
	}
	var ledger gormstore.MemoryLedgerModel
	if err := s.DB().First(&ledger).Error; err != nil {
		t.Fatal(err)
	}
	setPayload := func(data []byte) {
		t.Helper()
		if err := s.DB().Model(&gormstore.MemoryLedgerModel{}).Where("id = ?", ledger.ID).UpdateColumn("payload", data).Error; err != nil {
			t.Fatal(err)
		}
	}
	setPayload([]byte("{"))
	// A deployment that still has to backfill counters must be able to
	// start the sweeper without losing the damaged ledger's reservation.
	if err := s.DB().Where("1 = 1").Delete(&gormstore.SchemaMigrationModel{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var usage gormstore.TenantUsageModel
	if err := s.DB().First(&usage, "tenant_id = ?", owner.Subject.TenantID).Error; err != nil {
		t.Fatal(err)
	}
	if ledger.StoredBytes == 0 || usage.StoredBytes != ledger.StoredBytes {
		t.Fatalf("reserved bytes after migration = %d, want %d", usage.StoredBytes, ledger.StoredBytes)
	}
	other := security.MustAccessContext(security.Subject{TenantID: "other", UserID: "second", AuthMethod: "test"})
	healthy := testutils.TestSession("healthy", now)
	healthy.TenantID, healthy.OwnerID = other.Subject.TenantID, other.Subject.UserID
	if err := s.Create(ctx, other, healthy); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, other, healthy.ID); err != nil {
		t.Fatal(err)
	}
	sweep := now.Add(time.Second)
	n, cursor, err := s.DeleteExpiredPage(ctx, system, sweep, conversationstore.CleanupCursor{}, 1)
	if err != nil || n != 0 || !cursor.Valid || cursor.ID != expired.ID {
		t.Fatalf("deferred page = %d, %+v, %v", n, cursor, err)
	}
	// Even a caller that restarts from the first page can now make progress.
	if n, err := s.DeleteExpired(ctx, system, sweep, 1); err != nil || n != 1 {
		t.Fatalf("healthy tenant cleanup = %d, %v", n, err)
	}
	var row gormstore.SessionModel
	if err := s.DB().First(&row, "id = ?", expired.ID).Error; err != nil {
		t.Fatal(err)
	}
	retryAt := conversationstore.CleanupRetryAt(sweep, 1)
	if row.Status != conversationstore.SessionStatusActive || row.CleanupAttempts != 1 ||
		row.CleanupRetryAt == nil || !row.CleanupRetryAt.Equal(retryAt) || !row.UpdatedAt.Equal(expired.UpdatedAt) {
		t.Fatalf("unexpected deferred session: %+v", row)
	}
	setPayload([]byte("null"))
	if n, err := s.DeleteExpired(ctx, system, retryAt); err != nil || n != 0 {
		t.Fatalf("null ledger accepted as an empty ledger = %d, %v", n, err)
	}
	retryAt = conversationstore.CleanupRetryAt(retryAt, 2)
	setPayload(ledger.Payload)
	if n, err := s.DeleteExpired(ctx, system, retryAt.Add(-time.Nanosecond)); err != nil || n != 0 {
		t.Fatalf("early retry = %d, %v", n, err)
	}
	if n, err := s.DeleteExpired(ctx, system, retryAt); err != nil || n != 1 {
		t.Fatalf("repaired session cleanup = %d, %v", n, err)
	}
}

func TestGormStore_CleanupPropagatesLedgerReadFailure(t *testing.T) {
	s := newSQLiteStore(t, ":memory:")
	ctx, now := context.Background(), time.Now()
	expired := testutils.TestSession("database-error", now.Add(-50*time.Hour))
	if err := s.Create(ctx, testutils.TestAccess(), expired); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("ledger query failed")
	if err := s.DB().Callback().Query().Before("gorm:query").Register("test:ledger-read-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "ai_memory_ledgers" {
			tx.AddError(failure)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteExpired(ctx, security.SystemAccessContext(), now); !errors.Is(err, failure) || n != 0 {
		t.Fatalf("cleanup masked a database failure: %d, %v", n, err)
	}
}
