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

package gormstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"

	"github.com/firebase/genkit/go/ai"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const expirationCleanupBatchSize = 100

// Legacy NULL tenants map to the empty tenant in CleanupCursor and usage
// accounting. Sort and seek on that same value, including timestamp ties.
const sessionCleanupOrder = "updated_at ASC, COALESCE(tenant_id, '') ASC, id ASC"

// usageBackfillMigration identifies the current one-time rebuild of absolute
// usage counters. Each version must run exactly once per database: re-running
// one while other replicas serve traffic would overwrite live counters.
const usageBackfillMigration = "backfill_conversation_usage_v3"

// DefaultMaxTurns matches MemorySpec's default conversation limit.
const DefaultMaxTurns = 100

// GormStore persists sessions, turns, and messages in a relational database.
// It deliberately does not use database foreign keys: relationship checks and
// deletion ordering are handled explicitly by the store transaction.
type GormStore struct {
	db          *gorm.DB
	limit       int
	quota       conversationstore.QuotaPolicy
	lifecycle   conversationstore.LifecyclePolicy
	usagePolicy conversationstore.UsageAuditPolicy
	// usagePolicyMu guards usagePolicy: runtime rollout can swap the policy
	// while RecordUsage, RecordAudit, and cleanup read it.
	usagePolicyMu sync.RWMutex
}

var _ conversationstore.BackendStore = (*GormStore)(nil)
var _ conversationstore.UsageAuditMaintenanceStore = (*GormStore)(nil)

// NewGormStore creates a store around an already opened Gorm database. The
// optional limit exists for runtime configuration and tests; the default
// matches MemorySpec.
func NewGormStore(db *gorm.DB, limits ...int) (*GormStore, error) {
	quota := conversationstore.DefaultQuotaPolicy()
	if db == nil {
		return nil, fmt.Errorf("gorm database is nil")
	}
	// The Store owns relationship validation and deletion ordering. Keep Gorm
	// from creating database foreign-key constraints if models gain fields in
	// the future.
	if db.Config == nil {
		db.Config = &gorm.Config{}
	}
	db.Config.DisableForeignKeyConstraintWhenMigrating = true
	limit := DefaultMaxTurns
	if len(limits) > 0 && limits[0] > 0 {
		limit = limits[0]
	}
	quota.MaxTurnsPerSession = limit
	return NewGormStoreWithPolicy(db, quota)
}

func NewGormStoreWithPolicy(db *gorm.DB, quota conversationstore.QuotaPolicy) (*GormStore, error) {
	return NewGormStoreWithPolicies(db, quota, conversationstore.DefaultLifecyclePolicy())
}

func NewGormStoreWithPolicies(db *gorm.DB, quota conversationstore.QuotaPolicy, lifecycle conversationstore.LifecyclePolicy) (*GormStore, error) {
	if db == nil {
		return nil, fmt.Errorf("gorm database is nil")
	}
	if db.Config == nil {
		db.Config = &gorm.Config{}
	}
	db.Config.DisableForeignKeyConstraintWhenMigrating = true
	quota = quota.WithDefaults()
	lifecycle = lifecycle.WithDefaults()
	return &GormStore{
		db: db, limit: quota.MaxTurnsPerSession, quota: quota, lifecycle: lifecycle,
		usagePolicy: conversationstore.DefaultUsageAuditPolicy(),
	}, nil
}

func (s *GormStore) SetUsageAuditPolicy(policy conversationstore.UsageAuditPolicy) {
	if s == nil {
		return
	}
	s.usagePolicyMu.Lock()
	defer s.usagePolicyMu.Unlock()
	s.usagePolicy = policy.WithDefaults()
}

func (s *GormStore) currentUsageAuditPolicy() conversationstore.UsageAuditPolicy {
	s.usagePolicyMu.RLock()
	defer s.usagePolicyMu.RUnlock()
	return s.usagePolicy
}

func (s *GormStore) migrate(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&MemoryLedgerModel{},
		&HistoryEntryModel{}, &SummaryModel{},
		&ToolBatchModel{},
		&SessionModel{}, &TurnModel{}, &MessageModel{}, &InteractionModel{},
		&DerivedArtifactModel{}, &CleanupJobModel{}, &OutboxEventModel{}, &TenantUsageModel{},
		&SchemaMigrationModel{}, &UsageEventModel{}, &AuditEventModel{}, &EventCapacityModel{},
	); err != nil {
		return err
	}
	// These repairs are idempotent and must run on every start: a rolling
	// upgrade can still write legacy rows after a newer replica has started.
	if err := db.Transaction(func(tx *gorm.DB) error {
		return s.migrateLegacyRows(tx)
	}); err != nil {
		return err
	}
	if err := s.recoverStandaloneTurns(db, time.Now()); err != nil {
		return err
	}
	for _, entry := range []struct {
		kind  string
		model any
	}{{"usage", &UsageEventModel{}}, {"audit", &AuditEventModel{}}} {
		// Each kind initializes in its own transaction. Under MySQL
		// REPEATABLE READ the first consistent read of a transaction fixes its
		// snapshot; one transaction spanning both kinds could miss a
		// concurrently committed sibling row and abort startup migration.
		if err := db.Transaction(func(tx *gorm.DB) error {
			return initializeEventCapacity(tx, entry.kind, entry.model)
		}); err != nil {
			return err
		}
	}
	// Rebuilding absolute counters is not idempotent under concurrent traffic.
	// Fast-path ordinary restarts: only the first start after an upgrade pays
	// for the backfill.
	var applied SchemaMigrationModel
	switch err := db.Where("name = ?", usageBackfillMigration).First(&applied).Error; {
	case err == nil:
		return nil
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return err
	}
	// Claim and backfill in one transaction. The marker means "applied", not
	// merely "started": a crash or cancellation rolls it back together with
	// every counter update. A concurrent replica waits on the unique marker and
	// can only skip after the winning transaction has committed successfully.
	return db.Transaction(func(tx *gorm.DB) error {
		claimed, err := claimUsageBackfill(tx)
		if err != nil || !claimed {
			return err
		}
		return s.backfillUsage(tx)
	})
}

func initializeEventCapacity(tx *gorm.DB, kind string, model any) error {
	// A negative value marks a newly inserted counter that still needs its
	// one-time count. Existing counters are never rebuilt over live writers.
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&EventCapacityModel{Kind: kind, EventCount: -1}).Error; err != nil {
		return err
	}
	if err := tx.Model(&EventCapacityModel{}).Where("kind = ?", kind).
		Update("event_count", gorm.Expr("event_count + 0")).Error; err != nil {
		return err
	}
	var capacity EventCapacityModel
	if err := tx.First(&capacity, "kind = ?", kind).Error; err != nil {
		return err
	}
	if capacity.EventCount >= 0 {
		return nil
	}
	var count int64
	if err := tx.Model(model).Count(&count).Error; err != nil {
		return err
	}
	return tx.Model(&EventCapacityModel{}).Where("kind = ?", kind).
		Update("event_count", count).Error
}

// claimUsageBackfill reports whether this replica should run the one-time
// counter repair. Losing the unique-key race is a normal "someone else
// claimed it" result, not an error.
func claimUsageBackfill(tx *gorm.DB) (bool, error) {
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SchemaMigrationModel{Name: usageBackfillMigration, AppliedAt: time.Now()})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func (s *GormStore) migrateLegacyRows(tx *gorm.DB) error {
	var artifacts []DerivedArtifactModel
	if err := tx.Where("source_session_id = ?", "").Find(&artifacts).Error; err != nil {
		return err
	}
	for i := range artifacts {
		sessionID, err := conversationstore.SessionIDFromCanonicalSource(artifacts[i].CanonicalSourceID)
		if err != nil {
			continue
		}
		if err := tx.Model(&DerivedArtifactModel{}).Where("id = ?", artifacts[i].ID).UpdateColumn("source_session_id", sessionID).Error; err != nil {
			return err
		}
	}
	// Restrict the repair to rows that are not already completed. Without this
	// predicate every restart rewrites the whole table and takes write locks on
	// rows that need no change.
	if err := tx.Model(&TurnModel{}).Where("completed_at IS NOT NULL AND status <> ?", conversationstore.InteractionStatusCompleted).Update("status", conversationstore.InteractionStatusCompleted).Error; err != nil {
		return err
	}
	// Backfill summary history metadata only, preserving the old completed-at/id
	// ordering. Released tool records have no Turn to reconstruct their original
	// terminal order, so they take a stable trailing position.
	var legacy []TurnModel
	if err := tx.Where("completed_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM ai_history_entries h WHERE h.session_id = ai_turns.session_id AND h.turn_id = ai_turns.id)").Order("completed_at ASC").Order("id ASC").Find(&legacy).Error; err != nil {
		return err
	}
	for _, t := range legacy {
		if err := recordSummaryHistory(tx, t.SessionID, t.ID, conversationstore.InteractionStatusCompleted); err != nil {
			return err
		}
	}
	var released []ToolBatchModel
	if err := tx.Select("session_id, turn_id").Where("NOT EXISTS (SELECT 1 FROM ai_turns t WHERE t.id = ai_tool_batches.turn_id) AND NOT EXISTS (SELECT 1 FROM ai_history_entries h WHERE h.session_id = ai_tool_batches.session_id AND h.turn_id = ai_tool_batches.turn_id)").Group("session_id, turn_id").Order("turn_id ASC").Find(&released).Error; err != nil {
		return err
	}
	for _, b := range released {
		if err := recordSummaryHistory(tx, b.SessionID, b.TurnID, conversationstore.InteractionStatusFailed); err != nil {
			return err
		}
	}
	var sessions []SessionModel
	if err := tx.Where("expires_at IS NULL").Find(&sessions).Error; err != nil {
		return err
	}
	for i := range sessions {
		expiresAt := sessions[i].UpdatedAt.Add(s.lifecycle.Retention)
		// UpdateColumn keeps a backfill from masquerading as session activity.
		if err := tx.Model(&SessionModel{}).Where("id = ?", sessions[i].ID).UpdateColumn("expires_at", expiresAt).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *GormStore) backfillUsage(tx *gorm.DB) error {
	// Freeze each pre-existing tenant's usage row before scanning its Sessions.
	// Create, message persistence, completion, and cleanup all update this row,
	// so their writes either commit before this lock (and are included below) or
	// wait and apply after the repaired absolute values commit. Tenants created
	// after this snapshot already start with correct counters and are excluded.
	tenantSet := make(map[string]struct{})
	var sessionTenants []sql.NullString
	if err := tx.Model(&SessionModel{}).Distinct("tenant_id").Pluck("tenant_id", &sessionTenants).Error; err != nil {
		return err
	}
	for _, tenantID := range sessionTenants {
		tenantSet[tenantID.String] = struct{}{}
	}
	var usageTenants []string
	if err := tx.Model(&TenantUsageModel{}).Distinct("tenant_id").Pluck("tenant_id", &usageTenants).Error; err != nil {
		return err
	}
	for _, tenantID := range usageTenants {
		tenantSet[tenantID] = struct{}{}
	}
	var memoryTenants []string
	if err := tx.Model(&MemoryLedgerModel{}).Distinct("tenant_id").Pluck("tenant_id", &memoryTenants).Error; err != nil {
		return err
	}
	for _, tenantID := range memoryTenants {
		tenantSet[tenantID] = struct{}{}
	}
	tenantIDs := make([]string, 0, len(tenantSet))
	for tenantID := range tenantSet {
		tenantIDs = append(tenantIDs, tenantID)
	}
	sort.Strings(tenantIDs)
	if len(tenantIDs) == 0 {
		return nil
	}
	for _, tenantID := range tenantIDs {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&TenantUsageModel{TenantID: tenantID}).Error; err != nil {
			return err
		}
	}
	var usages []TenantUsageModel
	usageQuery := tx.Where("tenant_id IN ?", tenantIDs).Order("tenant_id ASC")
	if supportsRowLock(tx) {
		usageQuery = usageQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := usageQuery.Find(&usages).Error; err != nil {
		return err
	}
	var sessions []SessionModel
	sessionQuery := tx.Where("tenant_id IN ?", tenantIDs)
	if _, includesLegacyOwner := tenantSet[""]; includesLegacyOwner {
		sessionQuery = tx.Where("tenant_id IN ? OR tenant_id IS NULL", tenantIDs)
	}
	sessionQuery = sessionQuery.Order("tenant_id ASC, id ASC")
	// Lock Session rows after usage rows. Once both are held, persisted message
	// and result totals cannot change underneath the grouped byte queries.
	if supportsRowLock(tx) {
		sessionQuery = sessionQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := sessionQuery.Find(&sessions).Error; err != nil {
		return err
	}
	// Legacy standalone turns can survive the upgrade with both counters
	// newly defaulted to zero. Charge their messages once so idle cleanup
	// can release them without overwriting other reservations.
	if err := tx.Model(&TurnModel{}).Where(standaloneTurnFilter).Where("event_count = 0").
		UpdateColumns(map[string]any{
			"event_count":  gorm.Expr("(SELECT COUNT(*) FROM ai_messages WHERE turn_id = ai_turns.id)"),
			"stored_bytes": gorm.Expr("stored_bytes + (SELECT COALESCE(SUM(" + byteLengthSQL(tx, "payload") + "), 0) FROM ai_messages WHERE turn_id = ai_turns.id)"),
		}).Error; err != nil {
		return err
	}
	// Read the byte totals in grouped queries instead of per-Session queries.
	// This keeps the one-time lock window short on large databases.
	messageBytes, err := groupedByteTotals(tx, "ai_messages", "ai_turns.session_id", "ai_messages.payload", "JOIN ai_turns ON ai_turns.id = ai_messages.turn_id")
	if err != nil {
		return err
	}
	resultBytes, err := groupedByteTotals(tx, "ai_interactions", "session_id", "result", "")
	if err != nil {
		return err
	}
	payloadBytes, err := groupedByteTotals(tx, "ai_interactions", "session_id", "result_payload", "")
	if err != nil {
		return err
	}
	for id, size := range payloadBytes {
		resultBytes[id] += size
	}
	toolBytes, err := groupedByteTotals(tx, "ai_tool_batches", "session_id", "payload", "")
	if err != nil {
		return err
	}
	// Inspection metadata occupies per-record storage too. Count one inspection
	// allowance for every message or tool batch carrying a checked rule.
	messageInspection, err := groupedInspectionBytes(tx, "ai_messages", "ai_turns.session_id", "JOIN ai_turns ON ai_turns.id = ai_messages.turn_id")
	if err != nil {
		return err
	}
	toolInspection, err := groupedInspectionBytes(tx, "ai_tool_batches", "session_id", "")
	if err != nil {
		return err
	}
	summaryBytes, err := groupedByteTotals(tx, "ai_summaries", "session_id", "payload", "")
	if err != nil {
		return err
	}
	turnDependencyBytes, err := groupedByteTotals(tx, "ai_turns", "session_id", "dependencies", "")
	if err != nil {
		return err
	}
	journalDependencyBytes, err := groupedByteTotals(tx, "ai_history_entries", "session_id", "dependencies", "")
	if err != nil {
		return err
	}
	type usage struct{ sessions, bytes int64 }
	byTenant := make(map[string]usage)
	for i := range sessions {
		// Active Turns prepay their future terminal-journal copy.
		var activeDependencyBytes int64
		dependencyLength := byteLengthSQL(tx, "dependencies")
		if err := tx.Model(&TurnModel{}).Select("COALESCE(SUM("+dependencyLength+"),0)").Where("session_id = ? AND completed_at IS NULL", sessions[i].ID).Scan(&activeDependencyBytes).Error; err != nil {
			return err
		}
		storedBytes := messageBytes[sessions[i].ID] + messageInspection[sessions[i].ID] + resultBytes[sessions[i].ID] + toolBytes[sessions[i].ID] + toolInspection[sessions[i].ID] + summaryBytes[sessions[i].ID] + turnDependencyBytes[sessions[i].ID] + journalDependencyBytes[sessions[i].ID] + activeDependencyBytes
		if sessions[i].Status == conversationstore.SessionStatusDeleted {
			storedBytes = 0
		}
		if err := tx.Model(&SessionModel{}).Where("id = ?", sessions[i].ID).UpdateColumn("stored_bytes", storedBytes).Error; err != nil {
			return err
		}
		current := byTenant[sessions[i].TenantID]
		if sessions[i].Status != conversationstore.SessionStatusDeleted {
			current.sessions++
		}
		current.bytes += storedBytes
		byTenant[sessions[i].TenantID] = current
	}
	var memories []MemoryLedgerModel
	if err := tx.Where("tenant_id IN ?", tenantIDs).Find(&memories).Error; err != nil {
		return err
	}
	for _, row := range memories {
		ledger, err := decodeMemoryLedger(row.Payload, row.TenantID, row.OwnerID)
		var contentBytes int64
		if err != nil {
			// Keep the last reservation until repair. For old rows without a
			// reservation, charge the payload bytes instead of dropping usage.
			contentBytes = row.StoredBytes
			if contentBytes <= 0 {
				contentBytes = int64(len(row.Payload))
			}
			tx.Logger.Warn(tx.Statement.Context, "preserving quota for unreadable memory ledger during migration")
		} else {
			contentBytes = conversationstore.MemoryContentBytes(ledger)
		}
		if err := tx.Model(&MemoryLedgerModel{}).Where("id = ?", row.ID).UpdateColumn("stored_bytes", contentBytes).Error; err != nil {
			return err
		}
		current := byTenant[row.TenantID]
		current.bytes += contentBytes
		byTenant[row.TenantID] = current
	}
	for _, tenantID := range tenantIDs {
		current := byTenant[tenantID]
		if err := tx.Model(&TenantUsageModel{}).Where("tenant_id = ?", tenantID).Updates(map[string]any{"session_count": current.sessions, "stored_bytes": current.bytes}).Error; err != nil {
			return err
		}
	}
	return nil
}

// byteLengthSQL returns a dialect-specific expression that counts the bytes,
// not characters, of a text column. SQLite's LENGTH() counts characters for
// TEXT, while MySQL and PostgreSQL's OCTET_LENGTH() always counts bytes.
func byteLengthSQL(tx *gorm.DB, column string) string {
	if strings.EqualFold(tx.Dialector.Name(), "sqlite") {
		return "LENGTH(CAST(" + column + " AS BLOB))"
	}
	return "OCTET_LENGTH(" + column + ")"
}

// groupedInspectionBytes sums the per-record inspection allowance of every row
// carrying a checked summary rule, grouped by Session.
func groupedInspectionBytes(tx *gorm.DB, table, groupColumn, join string) (map[string]int64, error) {
	var rows []struct {
		SessionID string `gorm:"column:session_id"`
		Total     int64  `gorm:"column:total"`
	}
	query := tx.Table(table).
		Select(groupColumn + " AS session_id, COUNT(*) AS total").
		Where("summary_checked_rule IS NOT NULL AND summary_checked_rule <> ''")
	if join != "" {
		query = query.Joins(join)
	}
	if err := query.Group(groupColumn).Scan(&rows).Error; err != nil {
		return nil, err
	}
	totals := make(map[string]int64, len(rows))
	for i := range rows {
		totals[rows[i].SessionID] = rows[i].Total * conversationstore.SummaryInspectionBytes
	}
	return totals, nil
}

// groupedByteTotals sums byte lengths per Session in one grouped query.
func groupedByteTotals(tx *gorm.DB, table, groupColumn, byteColumn, join string) (map[string]int64, error) {
	var rows []struct {
		SessionID string `gorm:"column:session_id"`
		Total     int64  `gorm:"column:total"`
	}
	query := tx.Table(table).
		Select(groupColumn + " AS session_id, COALESCE(SUM(" + byteLengthSQL(tx, byteColumn) + "), 0) AS total")
	if join != "" {
		query = query.Joins(join)
	}
	if err := query.Group(groupColumn).Scan(&rows).Error; err != nil {
		return nil, err
	}
	totals := make(map[string]int64, len(rows))
	for i := range rows {
		totals[rows[i].SessionID] = rows[i].Total
	}
	return totals, nil
}

func isDuplicateKeyError(tx *gorm.DB, err error) bool {
	if err == nil {
		return false
	}
	if translator, ok := tx.Dialector.(gorm.ErrorTranslator); ok {
		err = translator.Translate(err)
	}
	return errors.Is(err, gorm.ErrDuplicatedKey)
}

// DB returns the underlying database for connection-pool configuration and
// test inspection. Callers must not replace the database instance.
func (s *GormStore) DB() *gorm.DB { return s.db }

// Close closes the underlying SQL database connection.
func (s *GormStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func (s *GormStore) Create(ctx context.Context, access security.AccessContext, session *conversationstore.Session) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	if err := access.ValidateBusiness(); err != nil {
		return err
	}
	if err := conversationstore.ValidateSession(session); err != nil {
		return err
	}
	if !access.CanAccessOwner(session.TenantID, session.OwnerID) {
		return security.ErrResourceNotAccessible
	}
	model := sessionModelFromDomain(session)
	if model.ExpiresAt == nil {
		expiresAt := model.UpdatedAt.Add(s.lifecycle.Retention)
		model.ExpiresAt = &expiresAt
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		// Concurrent first writes for a tenant must not race on the usage primary
		// key. ON CONFLICT DO NOTHING makes the create idempotent on every dialect.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&TenantUsageModel{TenantID: session.TenantID}).Error; err != nil {
			return err
		}
		reserved := tx.Model(&TenantUsageModel{}).Where("tenant_id = ? AND session_count < ?", session.TenantID, s.quota.MaxSessionsPerTenant).Update("session_count", gorm.Expr("session_count + 1"))
		if reserved.Error != nil {
			return reserved.Error
		}
		if reserved.RowsAffected != 1 {
			return conversationstore.ErrResourceExhausted
		}
		return tx.Create(&model).Error
	})
}

func (s *GormStore) Get(ctx context.Context, access security.AccessContext, sessionID string) (*conversationstore.Session, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	if err := access.ValidateBusiness(); err != nil {
		return nil, err
	}
	model, err := s.findSession(s.db.WithContext(normalizeContext(ctx)), access, sessionID, false)
	if err != nil {
		return nil, err
	}
	if model.Status != conversationstore.SessionStatusActive {
		return nil, conversationstore.ErrSessionNotFound
	}
	if s.isExpired(model, time.Now()) {
		return nil, conversationstore.ErrSessionExpired
	}
	return sessionDomainFromModel(model), nil
}

func (s *GormStore) List(ctx context.Context, access security.AccessContext) ([]*conversationstore.Session, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	if err := access.ValidateBusiness(); err != nil {
		return nil, err
	}
	var models []SessionModel
	now := time.Now()
	cutoff := now.Add(-s.lifecycle.Retention)
	err := scopeSessions(s.db.WithContext(normalizeContext(ctx)), access).
		Where("status = ? AND ((expires_at IS NOT NULL AND expires_at > ?) OR (expires_at IS NULL AND updated_at >= ?))", "active", now, cutoff).
		Find(&models).Error
	if err != nil {
		return nil, err
	}
	result := make([]*conversationstore.Session, 0, len(models))
	for i := range models {
		if !access.CanAccessOwner(models[i].TenantID, models[i].OwnerID) {
			continue
		}
		result = append(result, sessionDomainFromModel(&models[i]))
	}
	return result, nil
}

func (s *GormStore) Touch(ctx context.Context, access security.AccessContext, sessionID string, updatedAt time.Time, retentions ...time.Duration) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	if err := access.ValidateBusiness(); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		_, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}
		retention := s.lifecycle.Retention
		if len(retentions) > 0 && retentions[0] > 0 {
			retention = retentions[0]
		}
		expiresAt := updatedAt.Add(retention)
		return scopeSessions(tx.Model(&SessionModel{}), access).Where("id = ?", sessionID).Updates(map[string]any{
			"updated_at": updatedAt,
			"expires_at": expiresAt,
			"version":    gorm.Expr("version + 1"),
		}).Error
	})
}

func (s *GormStore) Delete(ctx context.Context, access security.AccessContext, sessionID string) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	if err := access.ValidateBusiness(); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		session, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}
		return s.markSessionForDeletion(tx, session, time.Now())
	})
}

func (s *GormStore) DeleteExpired(ctx context.Context, access security.AccessContext, now time.Time, batchSizes ...int) (int, error) {
	limit := expirationCleanupBatchSize
	if len(batchSizes) > 0 {
		limit = batchSizes[0]
	}
	deleted, _, err := s.DeleteExpiredPage(ctx, access, now, conversationstore.CleanupCursor{}, limit)
	return deleted, err
}

func (s *GormStore) DeleteExpiredPage(ctx context.Context, access security.AccessContext, now time.Time, cursor conversationstore.CleanupCursor, limit int) (int, conversationstore.CleanupCursor, error) {
	if err := s.checkContext(ctx); err != nil {
		return 0, cursor, err
	}
	if err := access.Validate(); err != nil {
		return 0, cursor, err
	}
	if !access.IsSystem() {
		return 0, cursor, security.ErrResourceNotAccessible
	}
	if limit <= 0 {
		limit = expirationCleanupBatchSize
	}
	ctx = normalizeContext(ctx)
	cutoff := now.Add(-s.lifecycle.Retention)
	var sessions []SessionModel
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := tx.Where(`(status = ? AND (cleanup_retry_at IS NULL OR cleanup_retry_at <= ?)
			AND ((expires_at IS NOT NULL AND expires_at <= ?) OR (expires_at IS NULL AND updated_at < ?)))
			OR status IN ?`, conversationstore.SessionStatusActive, now.Truncate(time.Microsecond), now, cutoff,
			[]string{conversationstore.SessionStatusDeletionPending, conversationstore.SessionStatusDerivedCleanup})
		if cursor.Valid {
			query = query.Where(
				"(updated_at > ?) OR (updated_at = ? AND COALESCE(tenant_id, '') > ?) OR (updated_at = ? AND COALESCE(tenant_id, '') = ? AND id > ?)",
				cursor.SortTime, cursor.SortTime, cursor.TenantID, cursor.SortTime, cursor.TenantID, cursor.ID)
		}
		query = query.Order(sessionCleanupOrder).Limit(limit)
		if supportsRowLock(tx) {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		return query.Find(&sessions).Error
	})
	if err != nil {
		return 0, cursor, err
	}
	// A short page means this sweep reached the end of the keyset. Keep the
	// cursor only when a full page might hide more candidates; otherwise an
	// older, naturally-expired Session could stay behind a cursor that newer
	// deletions keep pushing forward.
	next := conversationstore.CleanupCursor{}
	if len(sessions) == limit {
		last := sessions[len(sessions)-1]
		next = conversationstore.CleanupCursor{SortTime: last.UpdatedAt, TenantID: last.TenantID, ID: last.ID, Valid: true}
	}
	deleted := 0
	for i := range sessions {
		if err := ctx.Err(); err != nil {
			return deleted, next, err
		}
		var finalized bool
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current, err := s.findSession(tx, access, sessions[i].ID, true)
			if err != nil {
				// Another replica already removed or rejected this candidate.
				if errors.Is(err, conversationstore.ErrSessionNotFound) {
					return nil
				}
				return err
			}
			if current.Status == conversationstore.SessionStatusActive {
				// Recheck after locking: another replica may have refreshed or deferred it.
				if !s.isExpired(current, now) || (current.CleanupRetryAt != nil && current.CleanupRetryAt.After(now)) {
					return nil
				}
				if err := s.markSessionForDeletion(tx, current, now); err != nil {
					if !errors.Is(err, errUnreadableLedger) {
						return err
					}
					// The ledger is validated before any deletion. Retain the session
					// and its original activity timestamp until the ledger is repaired.
					attempt := current.CleanupAttempts + 1
					retryAt := conversationstore.CleanupRetryAt(now, attempt)
					tx.Logger.Warn(ctx, "session cleanup deferred due to unreadable memory ledger (attempt %d, retry at %s)", attempt, retryAt)
					return tx.Model(&SessionModel{}).Where("id = ?", current.ID).UpdateColumns(map[string]any{
						"cleanup_attempts": attempt, "cleanup_retry_at": retryAt,
					}).Error
				}
			}
			finalized, err = cleanupSessionData(tx, current.ID, current.TenantID, now)
			return err
		}); err != nil {
			return deleted, next, err
		}
		if finalized {
			deleted++
		}
	}
	return deleted, next, nil
}

// Use the session already locked and validated by the caller. A legacy NULL
// tenant scans as "" and cannot be matched by a second tenant_id = ? lookup.
func (s *GormStore) markSessionForDeletion(tx *gorm.DB, source *SessionModel, now time.Time) error {
	if err := s.deleteSessionMemories(tx, source); err != nil {
		return err
	}
	sessionID, tenantID := source.ID, source.TenantID
	result := tx.Model(&SessionModel{}).Where("id = ? AND status = ?", sessionID, conversationstore.SessionStatusActive).Updates(map[string]any{
		"status": conversationstore.SessionStatusDeletionPending, "version": gorm.Expr("version + 1"),
		"updated_at": now, "active_interaction_id": nil,
		"cleanup_attempts": 0, "cleanup_retry_at": nil,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return nil
	}
	canonicalID := "session:" + sessionID
	job := CleanupJobModel{ID: uuid.NewString(), TenantID: tenantID, CanonicalSourceID: canonicalID, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := tx.Where("canonical_source_id = ?", canonicalID).FirstOrCreate(&job).Error; err != nil {
		return err
	}
	return tx.Create(&OutboxEventModel{ID: uuid.NewString(), TenantID: tenantID, AggregateID: canonicalID, EventType: "session.deletion_requested", CreatedAt: now}).Error
}

// cleanupSessionData advances one deletable Session toward its terminal state.
// It reports true only for the caller that performs the terminal
// derived_cleanup -> deleted transition, so concurrent replicas cannot release
// tenant usage twice.
func cleanupSessionData(tx *gorm.DB, sessionID, tenantID string, now time.Time) (bool, error) {
	canonicalID := "session:" + sessionID
	var session SessionModel
	if err := tx.Select("stored_bytes", "status").Where("id = ?", sessionID).First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	// Defense in depth: never touch canonical data unless the persisted state
	// proves this Session is already being deleted. The callers check first,
	// but this keeps the helper safe if a future caller forgets.
	if session.Status != conversationstore.SessionStatusDeletionPending && session.Status != conversationstore.SessionStatusDerivedCleanup {
		return false, nil
	}
	// Do not gate on RowsAffected here: setting an already-derived_cleanup row
	// to the same value can report zero rows on some dialects. The terminal
	// update below is the only authority for releasing tenant usage.
	if err := tx.Model(&SessionModel{}).
		Where("id = ? AND status IN ?", sessionID, []string{conversationstore.SessionStatusDeletionPending, conversationstore.SessionStatusDerivedCleanup}).
		UpdateColumn("status", conversationstore.SessionStatusDerivedCleanup).Error; err != nil {
		return false, err
	}
	var artifactCount int64
	if err := tx.Model(&DerivedArtifactModel{}).Where("tenant_id = ? AND canonical_source_id = ? AND status <> ?", tenantID, canonicalID, "deleted").Count(&artifactCount).Error; err != nil {
		return false, err
	}
	if artifactCount > 0 {
		// Artifact cleanup owns the job's failure code and retry accounting:
		// MarkDerivedArtifactCleanupFailed records the real error when the worker
		// runs and fails. A sweep that is blocked on those artifacts must only
		// advance the Session, otherwise every round overwrites the last real
		// failure with HANDLER_REQUIRED and inflates attempts for retries that
		// never ran.
		return false, nil
	}
	var turns []TurnModel
	if err := tx.Where("session_id = ?", sessionID).Find(&turns).Error; err != nil {
		return false, err
	}
	for i := range turns {
		if err := tx.Where("turn_id = ?", turns[i].ID).Delete(&MessageModel{}).Error; err != nil {
			return false, err
		}
	}
	if err := tx.Where("session_id = ?", sessionID).Delete(&TurnModel{}).Error; err != nil {
		return false, err
	}
	if err := tx.Where("session_id = ?", sessionID).Delete(&InteractionModel{}).Error; err != nil {
		return false, err
	}
	// Only the replica that wins this CAS may release tenant usage. A loser
	// returns without touching counters that the winner already adjusted.
	terminal := tx.Model(&SessionModel{}).
		Where("id = ? AND status = ?", sessionID, conversationstore.SessionStatusDerivedCleanup).
		UpdateColumns(map[string]any{
			"status":                conversationstore.SessionStatusDeleted,
			"updated_at":            now,
			"active_interaction_id": nil,
			"stored_bytes":          0,
		})
	if terminal.Error != nil {
		return false, terminal.Error
	}
	if terminal.RowsAffected != 1 {
		return false, nil
	}
	if err := tx.Where("session_id = ?", sessionID).Delete(&ToolBatchModel{}).Error; err != nil {
		return false, err
	}
	if err := tx.Where("session_id = ?", sessionID).Delete(&HistoryEntryModel{}).Error; err != nil {
		return false, err
	}
	if err := tx.Where("session_id = ?", sessionID).Delete(&SummaryModel{}).Error; err != nil {
		return false, err
	}
	if err := tx.Model(&TenantUsageModel{}).Where("tenant_id = ?", tenantID).Updates(map[string]any{
		"session_count": gorm.Expr("CASE WHEN session_count > 0 THEN session_count - 1 ELSE 0 END"),
		"stored_bytes":  gorm.Expr("CASE WHEN stored_bytes >= ? THEN stored_bytes - ? ELSE 0 END", session.StoredBytes, session.StoredBytes),
	}).Error; err != nil {
		return false, err
	}
	if err := tx.Model(&CleanupJobModel{}).Where("canonical_source_id = ?", canonicalID).Updates(map[string]any{"status": "completed", "attempts": gorm.Expr("attempts + 1"), "last_error_code": "", "next_retry_at": nil, "updated_at": now}).Error; err != nil {
		return false, err
	}
	return true, nil
}

func (s *GormStore) RegisterDerivedArtifact(ctx context.Context, access security.AccessContext, artifact conversationstore.DerivedArtifact) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	if err := access.Validate(); err != nil {
		return err
	}
	if !access.IsSystem() || artifact.ID == "" || artifact.TenantID == "" || artifact.CanonicalSourceID == "" || artifact.Kind == "" || artifact.Locator == "" {
		return security.ErrResourceNotAccessible
	}
	sessionID, err := conversationstore.SessionIDFromCanonicalSource(artifact.CanonicalSourceID)
	if err != nil {
		return err
	}
	now := time.Now()
	model := DerivedArtifactModel{ID: artifact.ID, TenantID: artifact.TenantID, CanonicalSourceID: artifact.CanonicalSourceID, SourceSessionID: sessionID, Kind: artifact.Kind, Locator: artifact.Locator, Status: "active", CreatedAt: now, UpdatedAt: now}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		query := tx.Where("id = ? AND tenant_id = ? AND status = ?", sessionID, artifact.TenantID, conversationstore.SessionStatusActive)
		if supportsRowLock(tx) {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var session SessionModel
		if err := query.First(&session).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrCanonicalSourceNotWritable
		} else if err != nil {
			return err
		}
		return tx.Create(&model).Error
	})
}

// MySQL rounds a higher-precision query parameter to the nearest microsecond.
// Floor the clock so a scan just before the stored deadline cannot claim a retry.
func (s *GormStore) artifactCleanupQuery(ctx context.Context, now time.Time) *gorm.DB {
	return s.db.WithContext(normalizeContext(ctx)).Table("ai_derived_artifacts AS artifact").
		Select("artifact.*").
		Joins("LEFT JOIN ai_sessions AS session ON artifact.source_session_id = session.id").
		Where("artifact.status <> ? AND (artifact.next_retry_at IS NULL OR artifact.next_retry_at <= ?)", "deleted", now.Truncate(time.Microsecond)).
		Where("session.id IS NULL OR session.tenant_id <> artifact.tenant_id OR session.status IN ?",
			[]string{conversationstore.SessionStatusDeletionPending, conversationstore.SessionStatusDerivedCleanup, conversationstore.SessionStatusDeleted}).
		Order("COALESCE(artifact.next_retry_at, artifact.created_at) ASC, artifact.tenant_id ASC, artifact.id ASC")
}

func (s *GormStore) ListDerivedArtifactsForCleanup(ctx context.Context, access security.AccessContext, now time.Time, limit int) ([]conversationstore.DerivedArtifact, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	if err := access.Validate(); err != nil {
		return nil, err
	}
	if !access.IsSystem() {
		return nil, security.ErrResourceNotAccessible
	}
	query := s.artifactCleanupQuery(ctx, now)
	if limit > 0 {
		query = query.Limit(limit)
	}
	var models []DerivedArtifactModel
	if err := query.Scan(&models).Error; err != nil {
		return nil, err
	}
	result := make([]conversationstore.DerivedArtifact, 0, len(models))
	for i := range models {
		result = append(result, conversationstore.DerivedArtifact{
			ID: models[i].ID, TenantID: models[i].TenantID, CanonicalSourceID: models[i].CanonicalSourceID,
			Kind: models[i].Kind, Locator: models[i].Locator, Status: models[i].Status,
			CleanupAttempts: models[i].CleanupAttempts, LastErrorCode: models[i].LastErrorCode,
			NextRetryAt: models[i].NextRetryAt, CreatedAt: models[i].CreatedAt, UpdatedAt: models[i].UpdatedAt,
		})
	}
	return result, nil
}

func (s *GormStore) ListDerivedArtifactsForCleanupPage(ctx context.Context, access security.AccessContext, now time.Time, cursor conversationstore.CleanupCursor, limit int) ([]conversationstore.DerivedArtifact, conversationstore.CleanupCursor, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, cursor, err
	}
	if err := access.Validate(); err != nil {
		return nil, cursor, err
	}
	if !access.IsSystem() {
		return nil, cursor, security.ErrResourceNotAccessible
	}
	if limit <= 0 {
		limit = expirationCleanupBatchSize
	}
	query := s.artifactCleanupQuery(ctx, now)
	if cursor.Valid {
		query = query.Where("(COALESCE(artifact.next_retry_at, artifact.created_at) > ?) OR (COALESCE(artifact.next_retry_at, artifact.created_at) = ? AND artifact.tenant_id > ?) OR (COALESCE(artifact.next_retry_at, artifact.created_at) = ? AND artifact.tenant_id = ? AND artifact.id > ?)", cursor.SortTime, cursor.SortTime, cursor.TenantID, cursor.SortTime, cursor.TenantID, cursor.ID)
	}
	query = query.Limit(limit)
	var models []DerivedArtifactModel
	if err := query.Scan(&models).Error; err != nil {
		return nil, cursor, err
	}
	result := make([]conversationstore.DerivedArtifact, 0, len(models))
	for i := range models {
		result = append(result, conversationstore.DerivedArtifact{ID: models[i].ID, TenantID: models[i].TenantID, CanonicalSourceID: models[i].CanonicalSourceID, Kind: models[i].Kind, Locator: models[i].Locator, Status: models[i].Status, CleanupAttempts: models[i].CleanupAttempts, LastErrorCode: models[i].LastErrorCode, NextRetryAt: models[i].NextRetryAt, CreatedAt: models[i].CreatedAt, UpdatedAt: models[i].UpdatedAt})
	}
	next := conversationstore.CleanupCursor{}
	if len(result) == limit {
		last := result[len(result)-1]
		at := last.CreatedAt
		if last.NextRetryAt != nil {
			at = *last.NextRetryAt
		}
		next = conversationstore.CleanupCursor{SortTime: at, TenantID: last.TenantID, ID: last.ID, Valid: true}
	}
	return result, next, nil
}

func (s *GormStore) MarkDerivedArtifactDeleted(ctx context.Context, access security.AccessContext, artifactID string) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	if err := access.Validate(); err != nil {
		return err
	}
	if !access.IsSystem() {
		return security.ErrResourceNotAccessible
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		var artifact DerivedArtifactModel
		query := tx.Where("id = ?", artifactID)
		if supportsRowLock(tx) {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&artifact).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrDerivedArtifactNotFound
		} else if err != nil {
			return err
		}
		now := time.Now()
		if err := tx.Model(&DerivedArtifactModel{}).Where("id = ?", artifactID).Updates(map[string]any{
			"status": "deleted", "last_error_code": "", "next_retry_at": nil, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		return refreshCleanupJobRetryProjection(tx, artifact.CanonicalSourceID, now)
	})
}

func (s *GormStore) MarkDerivedArtifactCleanupFailed(ctx context.Context, access security.AccessContext, artifactID, errorCode string, failedAt time.Time) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	if err := access.Validate(); err != nil {
		return err
	}
	if !access.IsSystem() {
		return security.ErrResourceNotAccessible
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		var artifact DerivedArtifactModel
		query := tx.Where("id = ?", artifactID)
		if supportsRowLock(tx) {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&artifact).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrDerivedArtifactNotFound
		} else if err != nil {
			return err
		}
		if artifact.Status == "deleted" {
			return nil
		}
		attempt := artifact.CleanupAttempts + 1
		nextRetryAt := conversationstore.DerivedArtifactRetryAt(failedAt, attempt)
		if err := tx.Model(&DerivedArtifactModel{}).Where("id = ? AND status <> ?", artifactID, "deleted").Updates(map[string]any{
			"cleanup_attempts": attempt, "last_error_code": errorCode, "next_retry_at": nextRetryAt, "updated_at": failedAt,
		}).Error; err != nil {
			return err
		}
		var job CleanupJobModel
		err := tx.Where("canonical_source_id = ?", artifact.CanonicalSourceID).First(&job).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			job = CleanupJobModel{
				ID:                uuid.NewString(),
				TenantID:          artifact.TenantID,
				CanonicalSourceID: artifact.CanonicalSourceID,
				Status:            "cleanup_failed",
				CreatedAt:         failedAt,
				UpdatedAt:         failedAt,
			}
			if err := tx.Create(&job).Error; err != nil {
				return err
			}
		case err != nil:
			return err
		}
		result := tx.Model(&CleanupJobModel{}).Where("canonical_source_id = ?", artifact.CanonicalSourceID).Updates(map[string]any{
			"status": "cleanup_failed", "attempts": gorm.Expr("attempts + 1"), "last_error_code": errorCode, "updated_at": failedAt,
		})
		if result.Error != nil {
			return result.Error
		}
		return refreshCleanupJobRetryProjection(tx, artifact.CanonicalSourceID, failedAt)
	})
}

// refreshCleanupJobRetryProjection keeps the canonical-source job useful for
// observation without making it a second scheduler. A nil projection means at
// least one pending artifact is immediately eligible (or none remain).
func refreshCleanupJobRetryProjection(tx *gorm.DB, canonicalSourceID string, updatedAt time.Time) error {
	var job CleanupJobModel
	jobQuery := tx.Select("id").Where("canonical_source_id = ?", canonicalSourceID)
	if supportsRowLock(tx) {
		jobQuery = jobQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := jobQuery.First(&job).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	var immediate int64
	if err := tx.Model(&DerivedArtifactModel{}).
		Where("canonical_source_id = ? AND status <> ? AND next_retry_at IS NULL", canonicalSourceID, "deleted").
		Count(&immediate).Error; err != nil {
		return err
	}
	var nextRetryAt *time.Time
	if immediate == 0 {
		var artifact DerivedArtifactModel
		err := tx.Select("next_retry_at").
			Where("canonical_source_id = ? AND status <> ?", canonicalSourceID, "deleted").
			Order("next_retry_at ASC").First(&artifact).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			nextRetryAt = artifact.NextRetryAt
		}
	}
	return tx.Model(&CleanupJobModel{}).
		Where("canonical_source_id = ?", canonicalSourceID).
		Updates(map[string]any{"next_retry_at": nextRetryAt, "updated_at": updatedAt}).Error
}

func (s *GormStore) AdoptLegacySessions(ctx context.Context, access security.AccessContext, tenantID, ownerID string) (int, error) {
	if err := s.checkContext(ctx); err != nil {
		return 0, err
	}
	if err := access.Validate(); err != nil {
		return 0, err
	}
	if !access.IsSystem() {
		return 0, security.ErrResourceNotAccessible
	}
	if tenantID == "" || ownerID == "" {
		return 0, errors.New("legacy session target tenant_id and owner_id are required")
	}
	updated := 0
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		// Lock candidates in a deterministic order. Cleanup acquires a Session
		// row before its tenant usage row, so adoption must follow the same order
		// to avoid a lock-order inversion.
		query := tx.Where("(tenant_id IS NULL OR tenant_id = ?) AND (owner_id IS NULL OR owner_id = ?)", "", "").Order("id ASC")
		if supportsRowLock(tx) {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var legacy []SessionModel
		if err := query.Find(&legacy).Error; err != nil {
			return err
		}
		if len(legacy) == 0 {
			return nil
		}
		// The destination tenant must own an accounting row before adopted
		// Sessions write messages or complete interactions. Creating it here means
		// the move below and later traffic see the same row.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&TenantUsageModel{TenantID: tenantID}).Error; err != nil {
			return err
		}
		var movedSessions, movedBytes int64
		for i := range legacy {
			version := legacy[i].Version
			if version == 0 {
				version = 1
			}
			expiresAt := legacy[i].ExpiresAt
			if expiresAt == nil {
				value := legacy[i].UpdatedAt.Add(s.lifecycle.Retention)
				expiresAt = &value
			}
			result := tx.Model(&SessionModel{}).
				Where("id = ? AND (tenant_id IS NULL OR tenant_id = ?) AND (owner_id IS NULL OR owner_id = ?)", legacy[i].ID, "", "").
				UpdateColumns(map[string]any{
					"tenant_id":  tenantID,
					"owner_id":   ownerID,
					"version":    version,
					"expires_at": expiresAt,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				// Another replica won this claim between the scan and the CAS.
				continue
			}
			updated++
			if legacy[i].Status != conversationstore.SessionStatusDeleted {
				movedSessions++
				movedBytes += legacy[i].StoredBytes
			}
		}
		if movedSessions == 0 && movedBytes == 0 {
			return nil
		}
		// Move the claimed counters off the unowned tenant row. A legacy replica
		// can keep writing rows after the one-time backfill marker, so the source
		// row can hold less than the claimed amount; clamp instead of failing
		// startup on that legitimate case.
		if err := tx.Model(&TenantUsageModel{}).Where("tenant_id = ?", "").Updates(map[string]any{
			"session_count": gorm.Expr("CASE WHEN session_count >= ? THEN session_count - ? ELSE 0 END", movedSessions, movedSessions),
			"stored_bytes":  gorm.Expr("CASE WHEN stored_bytes >= ? THEN stored_bytes - ? ELSE 0 END", movedBytes, movedBytes),
		}).Error; err != nil {
			return err
		}
		return tx.Model(&TenantUsageModel{}).Where("tenant_id = ?", tenantID).Updates(map[string]any{
			"session_count": gorm.Expr("session_count + ?", movedSessions),
			"stored_bytes":  gorm.Expr("stored_bytes + ?", movedBytes),
		}).Error
	})
	return updated, err
}

func (s *GormStore) PrepareInteraction(ctx context.Context, access security.AccessContext, sessionID, idempotencyKey, requestHash string, leaseDuration time.Duration) (*conversationstore.PreparedInteraction, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	if idempotencyKey == "" || requestHash == "" || leaseDuration <= 0 {
		return nil, errors.New("idempotency key, request hash, and positive lease are required")
	}
	var prepared conversationstore.PreparedInteraction
	duplicateInsert := false
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		session, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}
		now := time.Now()
		var existing InteractionModel
		err = tx.Where("tenant_id = ? AND owner_id = ? AND session_id = ? AND idempotency_key = ?", access.Subject.TenantID, access.Subject.UserID, sessionID, idempotencyKey).First(&existing).Error
		if err == nil {
			if existing.RequestHash != requestHash {
				return conversationstore.ErrIdempotencyConflict
			}
			if existing.Status == conversationstore.InteractionStatusCompleted {
				prepared = conversationstore.PreparedInteraction{InteractionID: existing.ID, TurnID: existing.TurnID, Replayed: true, Result: existing.replayResult()}
				return nil
			}
			if existing.Status == conversationstore.InteractionStatusRunning && existing.LeaseExpiresAt.After(now) {
				return conversationstore.ErrInteractionInProgress
			}
			if err := s.releaseExpiredInteraction(tx, session, existing.ID, now); err != nil {
				return err
			}
			var completedTurnCount int64
			if err := tx.Model(&TurnModel{}).Where("session_id = ? AND completed_at IS NOT NULL", sessionID).Count(&completedTurnCount).Error; err != nil {
				return err
			}
			if completedTurnCount >= int64(s.limit) {
				return conversationstore.ErrResourceExhausted
			}
			if existing.TurnID != 0 {
				if err := s.deleteTurnAndReleaseUsage(tx, access.Subject.TenantID, sessionID, existing.TurnID); err != nil && !errors.Is(err, conversationstore.ErrTurnNotFound) {
					return err
				}
			}
			turn := TurnModel{SessionID: sessionID, InteractionID: existing.ID, Status: conversationstore.InteractionStatusRunning, CreatedAt: now}
			if err := checkSummaryHistoryCapacity(tx, sessionID); err != nil {
				return err
			}
			if err := tx.Create(&turn).Error; err != nil {
				return err
			}
			updates := map[string]any{"turn_id": turn.ID, "status": conversationstore.InteractionStatusRunning, "attempt": gorm.Expr("attempt + 1"), "result": "", "result_payload": nil, "lease_expires_at": now.Add(leaseDuration), "updated_at": now, "completed_at": nil}
			if err := tx.Model(&InteractionModel{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
				return err
			}
			claimed := tx.Model(&SessionModel{}).Where("id = ? AND active_interaction_id IS NULL", sessionID).UpdateColumn("active_interaction_id", existing.ID)
			if claimed.Error != nil {
				return claimed.Error
			}
			if claimed.RowsAffected != 1 {
				return conversationstore.ErrSessionBusy
			}
			prepared = conversationstore.PreparedInteraction{InteractionID: existing.ID, TurnID: turn.ID, CompletedTurns: completedTurnCount}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := s.releaseExpiredInteraction(tx, session, "", now); err != nil {
			return err
		}
		var completedTurnCount int64
		if err := tx.Model(&TurnModel{}).Where("session_id = ? AND completed_at IS NOT NULL", sessionID).Count(&completedTurnCount).Error; err != nil {
			return err
		}
		if completedTurnCount >= int64(s.limit) {
			return conversationstore.ErrResourceExhausted
		}
		interactionID := uuid.NewString()
		if err := checkSummaryHistoryCapacity(tx, sessionID); err != nil {
			return err
		}
		turn := TurnModel{SessionID: sessionID, InteractionID: interactionID, Status: conversationstore.InteractionStatusRunning, CreatedAt: now}
		if err := tx.Create(&turn).Error; err != nil {
			return err
		}
		interaction := InteractionModel{
			ID: interactionID, TenantID: access.Subject.TenantID, OwnerID: access.Subject.UserID,
			SessionID: sessionID, IdempotencyKey: storedIdempotencyKey(idempotencyKey), RequestHash: requestHash,
			TurnID: turn.ID, Status: conversationstore.InteractionStatusRunning, Attempt: 1,
			LeaseExpiresAt: now.Add(leaseDuration), CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&interaction).Error; err != nil {
			duplicateInsert = isDuplicateKeyError(tx, err)
			return err
		}
		result := tx.Model(&SessionModel{}).Where("id = ? AND active_interaction_id IS NULL", sessionID).UpdateColumn("active_interaction_id", interactionID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return conversationstore.ErrSessionBusy
		}
		prepared = conversationstore.PreparedInteraction{InteractionID: interactionID, TurnID: turn.ID, CompletedTurns: completedTurnCount}
		return nil
	})
	if err != nil {
		if !duplicateInsert {
			return nil, err
		}
		// Resolve only an interaction insert conflict. Authorization and lifecycle
		// must still hold after rollback, before any retained result is read.
		lookupErr := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
			if _, accessErr := s.findActiveSession(tx, access, sessionID, true); accessErr != nil {
				return accessErr
			}
			var existing InteractionModel
			if lookupErr := tx.Where("tenant_id = ? AND owner_id = ? AND session_id = ? AND idempotency_key = ?", access.Subject.TenantID, access.Subject.UserID, sessionID, idempotencyKey).First(&existing).Error; lookupErr != nil {
				return lookupErr
			}
			if existing.RequestHash != requestHash {
				return conversationstore.ErrIdempotencyConflict
			}
			if existing.Status == conversationstore.InteractionStatusCompleted {
				prepared = conversationstore.PreparedInteraction{InteractionID: existing.ID, TurnID: existing.TurnID, Replayed: true, Result: existing.replayResult()}
				return nil
			}
			if existing.Status == conversationstore.InteractionStatusRunning && existing.LeaseExpiresAt.After(time.Now()) {
				return conversationstore.ErrInteractionInProgress
			}
			// The competing request owns the key but left no replayable result
			// (an expired lease or a failed attempt). Surface a stable retryable
			// error instead of the raw duplicate-key error: the caller's next
			// PrepareInteraction enters the main path, which reclaims the record
			// under the normal expired-lease rules.
			return conversationstore.ErrInteractionInProgress
		})
		if lookupErr != nil {
			return nil, lookupErr
		}
	}
	return &prepared, nil
}

const standaloneTurnFilter = "completed_at IS NULL AND (interaction_id IS NULL OR interaction_id = '')"

// BeginTurn and the pre-Store AddHistory API do not create Interactions.
// Under the Session lock, use creation or the latest message as activity for
// their idle lease. This also protects writers running the previous schema.
func (s *GormStore) releaseIdleTurns(tx *gorm.DB, session *SessionModel, now time.Time) error {
	var open []TurnModel
	if err := tx.Select("id", "created_at").
		Where("session_id = ?", session.ID).Where(standaloneTurnFilter).Find(&open).Error; err != nil {
		return err
	}
	cutoff := now.Add(-s.lifecycle.InteractionLease)
	for _, turn := range open {
		if turn.CreatedAt.After(cutoff) {
			return conversationstore.ErrSessionBusy
		}
		var recent int64
		if err := tx.Model(&MessageModel{}).Where("turn_id = ? AND created_at > ?", turn.ID, cutoff).Count(&recent).Error; err != nil {
			return err
		}
		if recent > 0 {
			return conversationstore.ErrSessionBusy
		}
		if err := s.deleteTurnAndReleaseUsage(tx, session.TenantID, session.ID, turn.ID); err != nil {
			return err
		}
	}
	return nil
}

// releaseExpiredInteraction runs under the Session lock in PrepareInteraction.
// A live holder blocks a retry before any Turn or attempt is changed.
func (s *GormStore) releaseExpiredInteraction(tx *gorm.DB, session *SessionModel, retryID string, now time.Time) error {
	if err := s.releaseIdleTurns(tx, session, now); err != nil {
		return err
	}
	if session.ActiveInteractionID == nil || *session.ActiveInteractionID == "" {
		return nil
	}
	if *session.ActiveInteractionID == retryID {
		// The caller replaces this expired attempt. Release its pointer so the
		// subsequent claim also changes a row on MySQL without clientFoundRows.
		return tx.Model(&SessionModel{}).Where("id = ? AND active_interaction_id = ?", session.ID, retryID).UpdateColumn("active_interaction_id", nil).Error
	}
	var active InteractionModel
	activeErr := tx.Where("id = ?", *session.ActiveInteractionID).First(&active).Error
	if activeErr == nil {
		if active.Status == conversationstore.InteractionStatusRunning && active.LeaseExpiresAt.After(now) {
			return conversationstore.ErrSessionBusy
		}
		if active.TurnID != 0 {
			if err := s.deleteTurnAndReleaseUsage(tx, session.TenantID, session.ID, active.TurnID); err != nil && !errors.Is(err, conversationstore.ErrTurnNotFound) {
				return err
			}
		}
		if err := tx.Model(&InteractionModel{}).Where("id = ?", active.ID).Updates(map[string]any{"status": conversationstore.InteractionStatusFailed, "updated_at": now}).Error; err != nil {
			return err
		}
	} else if !errors.Is(activeErr, gorm.ErrRecordNotFound) {
		return activeErr
	}
	return tx.Model(&SessionModel{}).Where("id = ? AND active_interaction_id = ?", session.ID, *session.ActiveInteractionID).UpdateColumn("active_interaction_id", nil).Error
}

func (s *GormStore) CompleteInteraction(ctx context.Context, access security.AccessContext, sessionID, interactionID string, turnID uint64, result string) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if _, err := s.findActiveSession(tx, access, sessionID, true); err != nil {
			return err
		}
		if conversationstore.FinalAnswerRepairRequested(ctx) && result != "" {
			messages, err := readTurnMessages(tx, normalizeContext(ctx), turnID)
			if err != nil {
				return err
			}
			if len(messages) == 0 || messages[len(messages)-1].Role != ai.RoleModel || messages[len(messages)-1].Text() != result {
				if err := s.insertMessages(tx, access, sessionID, turnID, []*ai.Message{ai.NewModelTextMessage(result)}); err != nil {
					return err
				}
			}
		}
		resultBytes := int64(len([]byte(result)))
		// MySQL reports affected rows, not matched rows: adding zero bytes would
		// return RowsAffected == 0 and be mistaken for an exhausted quota. Skip
		// the counter updates when there is nothing to reserve.
		if resultBytes > 0 {
			sessionReserved := tx.Model(&SessionModel{}).Where("id = ? AND stored_bytes + ? <= ?", sessionID, resultBytes, s.quota.MaxSessionBytes).UpdateColumn("stored_bytes", gorm.Expr("stored_bytes + ?", resultBytes))
			if sessionReserved.Error != nil {
				return sessionReserved.Error
			}
			if sessionReserved.RowsAffected != 1 {
				return conversationstore.ErrResourceExhausted
			}
			tenantReserved := tx.Model(&TenantUsageModel{}).Where("tenant_id = ? AND stored_bytes + ? <= ?", access.Subject.TenantID, resultBytes, s.quota.MaxTenantBytes).UpdateColumn("stored_bytes", gorm.Expr("stored_bytes + ?", resultBytes))
			if tenantReserved.Error != nil {
				return tenantReserved.Error
			}
			if tenantReserved.RowsAffected != 1 {
				return conversationstore.ErrResourceExhausted
			}
		}
		now := time.Now()
		var payload []byte
		if strings.IndexByte(result, 0) >= 0 {
			payload, result = []byte(result), ""
		}
		updated := tx.Model(&InteractionModel{}).Where("id = ? AND session_id = ? AND turn_id = ? AND status = ?", interactionID, sessionID, turnID, conversationstore.InteractionStatusRunning).Updates(map[string]any{
			"status": conversationstore.InteractionStatusCompleted, "result": result, "result_payload": payload,
			"updated_at": now, "completed_at": now,
		})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return conversationstore.ErrTurnNotFound
		}
		if err := tx.Model(&TurnModel{}).Where("id = ? AND session_id = ?", turnID, sessionID).Updates(map[string]any{"status": conversationstore.InteractionStatusCompleted, "completed_at": now}).Error; err != nil {
			return err
		}
		if err := recordSummaryHistory(tx, sessionID, turnID, conversationstore.InteractionStatusCompleted); err != nil {
			return err
		}
		return tx.Model(&SessionModel{}).Where("id = ? AND active_interaction_id = ?", sessionID, interactionID).UpdateColumn("active_interaction_id", nil).Error
	})
}

func (s *GormStore) FailInteraction(ctx context.Context, access security.AccessContext, sessionID, interactionID string, turnID uint64) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if _, err := s.findActiveSession(tx, access, sessionID, true); err != nil {
			return err
		}
		// Claim the running -> failed transition before touching the Turn. A late
		// failure for an already completed Interaction must not delete its Turn or
		// messages, because that result is what replay returns.
		now := time.Now()
		updated := tx.Model(&InteractionModel{}).
			Where("id = ? AND session_id = ? AND turn_id = ? AND status = ?", interactionID, sessionID, turnID, conversationstore.InteractionStatusRunning).
			Updates(map[string]any{"status": conversationstore.InteractionStatusFailed, "updated_at": now})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return conversationstore.ErrTurnNotFound
		}
		// AddHistoryToTurn removes an empty prepared Turn when its first write
		// fails, so the Turn may already be gone. Failing the Interaction must
		// still commit and release the Session; otherwise the record stays
		// running for the whole lease and every later request sees 409.
		if err := s.deleteTurnAndReleaseUsage(tx, access.Subject.TenantID, sessionID, turnID); err != nil &&
			!errors.Is(err, conversationstore.ErrTurnNotFound) {
			return err
		}
		return tx.Model(&SessionModel{}).Where("id = ? AND active_interaction_id = ?", sessionID, interactionID).UpdateColumn("active_interaction_id", nil).Error
	})
}

func (s *GormStore) BeginTurn(ctx context.Context, access security.AccessContext, sessionID string) (uint64, error) {
	if err := s.checkContext(ctx); err != nil {
		return 0, err
	}
	var turnID uint64
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		session, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}
		if session.ActiveInteractionID != nil && *session.ActiveInteractionID != "" {
			return conversationstore.ErrSessionBusy
		}
		if err := s.releaseIdleTurns(tx, session, time.Now()); err != nil {
			return err
		}
		if err := checkSummaryHistoryCapacity(tx, sessionID); err != nil {
			return err
		}

		var turns struct{ Total, Unfinished int64 }
		if err := tx.Model(&TurnModel{}).Where("session_id = ?", sessionID).
			Select("COUNT(*) AS total, COUNT(*) - COUNT(completed_at) AS unfinished").Scan(&turns).Error; err != nil {
			return err
		}
		if turns.Unfinished > 0 {
			return conversationstore.ErrSessionBusy
		}
		if turns.Total >= int64(s.limit) {
			return fmt.Errorf("%w: current session's context is full, please create a new session", conversationstore.ErrTurnLimitReached)
		}
		turn := TurnModel{SessionID: sessionID, Status: conversationstore.InteractionStatusRunning, CreatedAt: time.Now()}
		if err := tx.Create(&turn).Error; err != nil {
			return err
		}
		turnID = turn.ID
		return nil
	})
	return turnID, err
}

func (s *GormStore) AddHistoryToTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, messages ...*ai.Message) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		_, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}

		var turn TurnModel
		if err := tx.Where("id = ? AND session_id = ?", turnID, sessionID).First(&turn).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrTurnNotFound
		} else if err != nil {
			return err
		}
		if turn.CompletedAt != nil {
			return conversationstore.ErrTurnNotFound
		}

		return s.insertMessages(tx, access, sessionID, turn.ID, messages)
	})
	if err != nil {
		// BeginTurn is intentionally separate from message persistence. If this
		// first write failed before any message was stored, remove only the empty
		// Turn so a failed interaction does not leave an orphan active Turn.
		_ = s.deleteEmptyTurn(ctx, access, sessionID, turnID)
	}
	return err
}

func (s *GormStore) deleteEmptyTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) error {
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		_, err := s.findActiveSession(tx, access, sessionID, false)
		if err != nil {
			return nil
		}
		var count int64
		if err := tx.Model(&MessageModel{}).Where("turn_id = ?", turnID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return nil
		}
		return tx.Where("id = ? AND session_id = ? AND completed_at IS NULL", turnID, sessionID).Delete(&TurnModel{}).Error
	})
}

func (s *GormStore) IsTurnEmpty(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) (bool, error) {
	if err := s.checkContext(ctx); err != nil {
		return false, err
	}
	if _, err := s.findActiveSession(s.db.WithContext(normalizeContext(ctx)), access, sessionID, false); err != nil {
		return false, err
	}
	var turn TurnModel
	err := s.db.WithContext(normalizeContext(ctx)).
		Where("id = ? AND session_id = ? AND completed_at IS NULL", turnID, sessionID).
		First(&turn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, conversationstore.ErrTurnNotFound
	}
	if err != nil {
		return false, err
	}
	// An active Turn exists even when no supported messages were supplied.
	return false, nil
}

func (s *GormStore) WindowMemoryForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) ([]*ai.Message, error) {
	return s.ContextWindowForTurn(ctx, access, sessionID, turnID, 0)
}

// ContextWindowForTurn returns the most recent completed turns in chronological
// order followed by the selected active turn. The transaction makes the set of
// turns and their messages a consistent snapshot for this interaction.
func (s *GormStore) ContextWindowForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64, completedLimit int) ([]*ai.Message, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	if completedLimit < 0 {
		return nil, fmt.Errorf("completed turn limit must not be negative")
	}

	var result []*ai.Message
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if _, err := s.findActiveSession(tx, access, sessionID, false); err != nil {
			return err
		}
		var active TurnModel
		err := tx.Where("id = ? AND session_id = ? AND completed_at IS NULL", turnID, sessionID).
			First(&active).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrTurnNotFound
		}
		if err != nil {
			return err
		}

		var completed []TurnModel
		if completedLimit > 0 {
			if err := tx.Where("session_id = ? AND completed_at IS NOT NULL", sessionID).
				Order("completed_at DESC").Order("id DESC").Limit(completedLimit).Find(&completed).Error; err != nil {
				return err
			}
		}
		for left, right := 0, len(completed)-1; left < right; left, right = left+1, right-1 {
			completed[left], completed[right] = completed[right], completed[left]
		}
		completed = append(completed, active)
		for i := range completed {
			messages, err := readTurnMessages(tx, normalizeContext(ctx), completed[i].ID)
			if err != nil {
				return err
			}
			result = append(result, messages...)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	return result, err
}

func (s *GormStore) ChatHistory(ctx context.Context, access security.AccessContext, sessionID string) ([]conversationstore.ChatTurn, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	var history []conversationstore.ChatTurn
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		session, err := s.findActiveSession(tx, access, sessionID, false)
		if err != nil {
			return err
		}
		var turns []struct {
			ID            uint64    `gorm:"column:history_id"`
			CreatedAt     time.Time `gorm:"column:turn_created_at"`
			InteractionID string
			Result        string
			ResultPayload []byte
		}
		// Session access was checked above. A same-tenant admin may have authored the interaction.
		// The binary result column is absent on older schemas. Scan the joined
		// row by name and keep the turn identity distinct from interaction fields.
		if err := tx.Table("ai_turns AS t").
			Select("t.id AS history_id, t.created_at AS turn_created_at, t.interaction_id, i.*").
			Joins(`LEFT JOIN ai_interactions AS i ON i.id = t.interaction_id
				AND i.turn_id = t.id AND i.session_id = t.session_id
				AND i.tenant_id = ? AND i.status = ?`, session.TenantID, conversationstore.InteractionStatusCompleted).
			Where("t.session_id = ? AND t.completed_at IS NOT NULL", sessionID).
			Where("t.interaction_id IS NULL OR t.interaction_id = '' OR i.id IS NOT NULL").
			Order("t.completed_at ASC, t.id ASC").Scan(&turns).Error; err != nil {
			return err
		}
		if len(turns) == 0 {
			return nil
		}
		// For legacy rows without a role column value, VisibleChatTurn reads the role from the payload.
		var messages []MessageModel
		if err := tx.Model(&MessageModel{}).
			Select("ai_messages.id, ai_messages.turn_id, ai_messages.payload").
			Joins("JOIN ai_turns AS t ON t.id = ai_messages.turn_id").
			Where("t.session_id = ? AND t.completed_at IS NOT NULL", sessionID).
			Where(`ai_messages.role = ? OR ai_messages.role IS NULL OR ai_messages.role = ''
				OR t.interaction_id IS NULL OR t.interaction_id = ''`, string(ai.RoleUser)).
			Order("ai_messages.turn_id ASC, ai_messages.sequence ASC").Find(&messages).Error; err != nil {
			return err
		}
		groups := make(map[uint64][]*ai.Message, len(turns))
		for _, t := range turns {
			groups[t.ID] = nil
		}
		for _, row := range messages {
			if _, visible := groups[row.TurnID]; !visible {
				continue
			}
			msg, err := decodeMessage(row.ID, row.Payload)
			if err != nil {
				return err
			}
			groups[row.TurnID] = append(groups[row.TurnID], msg)
		}
		for _, t := range turns {
			if turn, ok := conversationstore.VisibleChatTurn(t.ID, t.CreatedAt, groups[t.ID], t.InteractionID, storedAnswer(t.Result, t.ResultPayload)); ok {
				history = append(history, turn)
			}
		}
		return nil
	})
	return history, err
}

func (s *GormStore) AllMemory(ctx context.Context, access security.AccessContext, sessionID string) ([]*ai.Message, error) {
	if err := s.checkContext(ctx); err != nil {
		return nil, err
	}
	var result []*ai.Message
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if _, err := s.findActiveSession(tx, access, sessionID, false); err != nil {
			return err
		}
		var active []TurnModel
		if err := tx.Where("session_id = ? AND completed_at IS NULL", sessionID).
			Order("id ASC").Find(&active).Error; err != nil {
			return err
		}
		var completed []TurnModel
		if err := tx.Where("session_id = ? AND completed_at IS NOT NULL", sessionID).
			Order("id ASC").Find(&completed).Error; err != nil {
			return err
		}
		turns := make([]TurnModel, 0, len(completed)+len(active))
		turns = append(turns, active...)
		turns = append(turns, completed...)
		for i := range turns {
			messages, err := readTurnMessages(tx, normalizeContext(ctx), turns[i].ID)
			if err != nil {
				return err
			}
			result = append(result, messages...)
		}
		return nil
	})
	return result, err
}

func (s *GormStore) NextTurnForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		_, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}
		var active TurnModel
		if err := tx.Where("id = ? AND session_id = ? AND completed_at IS NULL", turnID, sessionID).First(&active).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrTurnNotFound
		} else if err != nil {
			return err
		}
		var completedCount int64
		if err := tx.Model(&TurnModel{}).
			Where("session_id = ? AND completed_at IS NOT NULL", sessionID).
			Count(&completedCount).Error; err != nil {
			return err
		}
		if completedCount >= int64(s.limit) {
			return fmt.Errorf("%w: current session's context is full, please create a new session", conversationstore.ErrTurnLimitReached)
		}
		completedAt := time.Now()
		if err := recordSummaryHistory(tx, sessionID, turnID, conversationstore.InteractionStatusCompleted); err != nil {
			return err
		}
		return tx.Model(&TurnModel{}).Where("id = ?", active.ID).Updates(map[string]any{"completed_at": completedAt, "status": conversationstore.InteractionStatusCompleted}).Error
	})
}

// AbortTurnForTurn removes an unfinished interaction and its messages in one
// transaction. Aborted Turns do not count toward the configured limit.
func (s *GormStore) AbortTurnForTurn(ctx context.Context, access security.AccessContext, sessionID string, turnID uint64) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if _, err := s.findActiveSession(tx, access, sessionID, true); err != nil {
			return err
		}
		var turn TurnModel
		if err := tx.Where("id = ? AND session_id = ? AND completed_at IS NULL", turnID, sessionID).First(&turn).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return conversationstore.ErrTurnNotFound
		} else if err != nil {
			return err
		}
		return s.deleteTurnAndReleaseUsage(tx, access.Subject.TenantID, sessionID, turn.ID)
	})
}

func (s *GormStore) deleteTurnAndReleaseUsage(tx *gorm.DB, tenantID, sessionID string, turnID uint64) error {
	var turn TurnModel
	if err := tx.Where("id = ? AND session_id = ?", turnID, sessionID).First(&turn).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return conversationstore.ErrTurnNotFound
	} else if err != nil {
		return err
	}
	if err := recordSummaryHistory(tx, sessionID, turnID, conversationstore.InteractionStatusFailed); err != nil {
		return err
	}
	if err := tx.Where("turn_id = ?", turnID).Delete(&MessageModel{}).Error; err != nil {
		return err
	}
	if err := tx.Delete(&turn).Error; err != nil {
		return err
	}
	if turn.StoredBytes != 0 {
		if err := tx.Model(&SessionModel{}).Where("id = ?", sessionID).UpdateColumn("stored_bytes", gorm.Expr("CASE WHEN stored_bytes >= ? THEN stored_bytes - ? ELSE 0 END", turn.StoredBytes, turn.StoredBytes)).Error; err != nil {
			return err
		}
		if err := tx.Model(&TenantUsageModel{}).Where("tenant_id = ?", tenantID).UpdateColumn("stored_bytes", gorm.Expr("CASE WHEN stored_bytes >= ? THEN stored_bytes - ? ELSE 0 END", turn.StoredBytes, turn.StoredBytes)).Error; err != nil {
			return err
		}
	}
	return s.pruneReleasedToolBatches(tx, tenantID, sessionID)
}

// AddHistory is retained for callers of the pre-Store API. Production code
// must use BeginTurn and AddHistoryToTurn to isolate concurrent interactions.
func (s *GormStore) AddHistory(ctx context.Context, access security.AccessContext, sessionID string, messages ...*ai.Message) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		_, err := s.findActiveSession(tx, access, sessionID, true)
		if err != nil {
			return err
		}
		var active []TurnModel
		if err := tx.Where("session_id = ? AND completed_at IS NULL", sessionID).Order("id ASC").Find(&active).Error; err != nil {
			return err
		}
		var turn TurnModel
		switch len(active) {
		case 0:
			var completedCount int64
			if err := tx.Model(&TurnModel{}).Where("session_id = ? AND completed_at IS NOT NULL", sessionID).Count(&completedCount).Error; err != nil {
				return err
			}
			if completedCount >= int64(s.limit) {
				return fmt.Errorf("%w: current session's context is full, please create a new session", conversationstore.ErrTurnLimitReached)
			}
			turn = TurnModel{SessionID: sessionID, CreatedAt: time.Now()}
			if err := tx.Create(&turn).Error; err != nil {
				return err
			}
		case 1:
			turn = active[0]
		default:
			return fmt.Errorf("session %q has multiple active turns; use AddHistoryToTurn", sessionID)
		}
		return s.insertMessages(tx, access, sessionID, turn.ID, messages)
	})
}

func (s *GormStore) insertMessages(tx *gorm.DB, access security.AccessContext, sessionID string, turnID uint64, messages []*ai.Message) error {
	var last MessageModel
	err := tx.Where("turn_id = ?", turnID).Order("sequence DESC").First(&last).Error
	nextSequence := uint64(0)
	if err == nil {
		nextSequence = last.Sequence + 1
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	models := make([]MessageModel, 0, len(messages))
	var addedBytes int64
	for _, message := range messages {
		if message == nil || !supportedRole(message.Role) {
			continue
		}
		payload, err := encodeMessage(message)
		if err != nil {
			return fmt.Errorf("failed to encode message: %w", err)
		}
		models = append(models, MessageModel{Role: string(message.Role), TurnID: turnID, Sequence: nextSequence, Payload: payload, CreatedAt: time.Now()})
		addedBytes += int64(len(payload))
		nextSequence++
	}
	// Nothing to persist after role filtering. Returning early also avoids a
	// zero-delta UPDATE, which MySQL reports as RowsAffected == 0.
	if len(models) == 0 {
		return nil
	}
	turnReserved := tx.Model(&TurnModel{}).Where("id = ? AND event_count + ? <= ?", turnID, len(models), s.quota.MaxEventsPerTurn).Updates(map[string]any{"event_count": gorm.Expr("event_count + ?", len(models)), "stored_bytes": gorm.Expr("stored_bytes + ?", addedBytes)})
	if turnReserved.Error != nil {
		return turnReserved.Error
	}
	if turnReserved.RowsAffected != 1 {
		return conversationstore.ErrResourceExhausted
	}
	// Reserve byte counters only when they actually change. event_count above
	// always changes when len(models) > 0, so that update is MySQL-safe.
	if addedBytes > 0 {
		sessionReserved := tx.Model(&SessionModel{}).Where("id = ? AND stored_bytes + ? <= ?", sessionID, addedBytes, s.quota.MaxSessionBytes).UpdateColumn("stored_bytes", gorm.Expr("stored_bytes + ?", addedBytes))
		if sessionReserved.Error != nil {
			return sessionReserved.Error
		}
		if sessionReserved.RowsAffected != 1 {
			return conversationstore.ErrResourceExhausted
		}
		tenantReserved := tx.Model(&TenantUsageModel{}).Where("tenant_id = ? AND stored_bytes + ? <= ?", access.Subject.TenantID, addedBytes, s.quota.MaxTenantBytes).UpdateColumn("stored_bytes", gorm.Expr("stored_bytes + ?", addedBytes))
		if tenantReserved.Error != nil {
			return tenantReserved.Error
		}
		if tenantReserved.RowsAffected != 1 {
			return conversationstore.ErrResourceExhausted
		}
	}
	for i := range models {
		if err := tx.Create(&models[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *GormStore) IsEmpty(ctx context.Context, access security.AccessContext, sessionID string) (bool, error) {
	turnID, err := s.activeTurnID(ctx, access, sessionID)
	if err != nil {
		if errors.Is(err, conversationstore.ErrNoActiveTurn) {
			return true, nil
		}
		return false, err
	}
	if _, err := s.IsTurnEmpty(ctx, access, sessionID, turnID); err != nil {
		return false, err
	}
	return false, nil
}

func (s *GormStore) WindowMemory(ctx context.Context, access security.AccessContext, sessionID string) ([]*ai.Message, error) {
	turnID, err := s.activeTurnID(ctx, access, sessionID)
	if err != nil {
		if errors.Is(err, conversationstore.ErrNoActiveTurn) {
			return nil, nil
		}
		return nil, err
	}
	return s.WindowMemoryForTurn(ctx, access, sessionID, turnID)
}

func (s *GormStore) NextTurn(ctx context.Context, access security.AccessContext, sessionID string) error {
	turnID, err := s.activeTurnID(ctx, access, sessionID)
	if err != nil {
		return err
	}
	return s.NextTurnForTurn(ctx, access, sessionID, turnID)
}

func (s *GormStore) activeTurnID(ctx context.Context, access security.AccessContext, sessionID string) (uint64, error) {
	if _, err := s.findActiveSession(s.db.WithContext(normalizeContext(ctx)), access, sessionID, false); err != nil {
		return 0, err
	}
	var turns []TurnModel
	err := s.db.WithContext(normalizeContext(ctx)).Where("session_id = ? AND completed_at IS NULL", sessionID).Order("id ASC").Find(&turns).Error
	if err != nil {
		return 0, err
	}
	if len(turns) == 0 {
		return 0, conversationstore.ErrNoActiveTurn
	}
	if len(turns) > 1 {
		return 0, fmt.Errorf("session %q has multiple active turns", sessionID)
	}
	return turns[0].ID, nil
}

func readTurnMessages(db *gorm.DB, ctx context.Context, turnID uint64) ([]*ai.Message, error) {
	var models []MessageModel
	if err := db.WithContext(normalizeContext(ctx)).Where("turn_id = ?", turnID).Order("sequence ASC").Find(&models).Error; err != nil {
		return nil, err
	}
	return decodeMessages(models)
}

func decodeMessages(models []MessageModel) ([]*ai.Message, error) {
	result := make([]*ai.Message, 0, len(models))
	for i := range models {
		message, err := decodeMessage(models[i].ID, models[i].Payload)
		if err != nil {
			return nil, err
		}
		switch message.Role {
		case ai.RoleSystem, ai.RoleUser, ai.RoleModel:
			result = append(result, message)
		}
	}
	return result, nil
}

func (s *GormStore) findSession(tx *gorm.DB, access security.AccessContext, sessionID string, lock bool) (*SessionModel, error) {
	if err := access.Validate(); err != nil {
		return nil, err
	}
	query := scopeSessions(tx, access).Where("id = ?", sessionID)
	if lock && supportsRowLock(tx) {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var model SessionModel
	if err := query.First(&model).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, conversationstore.ErrSessionNotFound
	} else if err != nil {
		return nil, err
	}
	if !access.IsSystem() && !access.CanAccessOwner(model.TenantID, model.OwnerID) {
		return nil, conversationstore.ErrSessionNotFound
	}
	return &model, nil
}

func (s *GormStore) findActiveSession(tx *gorm.DB, access security.AccessContext, sessionID string, lock bool) (*SessionModel, error) {
	if err := access.ValidateBusiness(); err != nil {
		return nil, err
	}
	model, err := s.findSession(tx, access, sessionID, lock)
	if err != nil {
		return nil, err
	}
	if err := conversationstore.ValidateSessionActive(sessionID, model.Status, s.isExpired(model, time.Now())); err != nil {
		return nil, err
	}
	return model, nil
}

func scopeSessions(query *gorm.DB, access security.AccessContext) *gorm.DB {
	if access.IsSystem() {
		return query
	}
	query = query.Where("tenant_id = ?", access.Subject.TenantID)
	return query
}

func sessionModelFromDomain(session *conversationstore.Session) SessionModel {
	return SessionModel{
		TemplateRef: session.TemplateRef,
		ID:          session.ID, TenantID: session.TenantID, OwnerID: session.OwnerID, Version: session.Version,
		CreatedAt: session.CreatedAt, UpdatedAt: session.UpdatedAt, ExpiresAt: session.ExpiresAt, Status: session.Status,
	}
}

func sessionDomainFromModel(model *SessionModel) *conversationstore.Session {
	return &conversationstore.Session{
		TemplateRef: model.TemplateRef,
		ID:          model.ID, TenantID: model.TenantID, OwnerID: model.OwnerID, Version: model.Version,
		CreatedAt: model.CreatedAt, UpdatedAt: model.UpdatedAt, ExpiresAt: model.ExpiresAt, Status: model.Status,
	}
}

func (s *GormStore) checkContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func supportsRowLock(tx *gorm.DB) bool {
	name := strings.ToLower(tx.Name())
	return name == "mysql" || name == "postgres"
}

func supportedRole(role ai.Role) bool {
	return role == ai.RoleSystem || role == ai.RoleUser || role == ai.RoleModel
}

func (s *GormStore) isExpired(session *SessionModel, now time.Time) bool {
	return conversationstore.IsSessionExpired(session.ExpiresAt, session.UpdatedAt, now, s.lifecycle.Retention)
}

func (s *GormStore) RecordUsage(ctx context.Context, event conversationstore.UsageEvent) error {
	access, err := security.AccessContextFromContext(ctx)
	if err != nil || access.ValidateBusiness() != nil || event.TenantID == "" || event.TenantID != access.Subject.TenantID || (event.UserID != "" && event.UserID != access.Subject.UserID) {
		return security.ErrResourceNotAccessible
	}
	event.UserID = access.Subject.UserID
	if event.ID == "" {
		event.ID = uuid.NewString()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	return s.recordEvent(ctx, "usage", s.currentUsageAuditPolicy().MaxUsageEvents, &UsageEventModel{ID: event.ID, SchemaVersion: event.SchemaVersion, TenantID: event.TenantID, UserID: event.UserID, SessionID: event.SessionID, InteractionID: event.InteractionID, CallID: event.CallID, CallType: event.CallType, Provider: event.Provider, Model: event.Model, ProviderVersion: event.ProviderVersion, ModelVersion: event.ModelVersion, PolicyVersion: event.PolicyVersion, AmountSource: event.AmountSource, InputTokens: event.InputTokens, OutputTokens: event.OutputTokens, TotalTokens: event.TotalTokens, PricingVersion: event.PricingVersion, CostStatus: event.CostStatus, Cost: event.Cost, Status: event.Status, ReasonCode: event.ReasonCode, Attempt: event.Attempt, Retry: event.Retry, Auxiliary: event.Auxiliary, CreatedAt: event.CreatedAt, EstimatedInputTokens: event.EstimatedInputTokens, TemplateRef: event.TemplateRef, CompilerVersion: event.CompilerVersion, EstimatorVersion: event.EstimatorVersion})
}

func (s *GormStore) RecordAudit(ctx context.Context, event conversationstore.AuditEvent) error {
	access, err := security.AccessContextFromContext(ctx)
	if err != nil || access.ValidateBusiness() != nil || event.TenantID == "" || event.TenantID != access.Subject.TenantID || (event.UserID != "" && event.UserID != access.Subject.UserID) {
		return security.ErrResourceNotAccessible
	}
	if err := conversationstore.ValidateAuditToolCallID(event.ToolCallID); err != nil {
		return err
	}
	event.UserID = access.Subject.UserID
	if event.ID == "" {
		event.ID = uuid.NewString()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	return s.recordEvent(ctx, "audit", s.currentUsageAuditPolicy().MaxAuditEvents, &AuditEventModel{ID: event.ID, SchemaVersion: event.SchemaVersion, TenantID: event.TenantID, UserID: event.UserID, SessionID: event.SessionID, InteractionID: event.InteractionID, CallID: event.CallID, ToolCallID: event.ToolCallID, EventType: event.EventType, Status: event.Status, ReasonCode: event.ReasonCode, PolicyVersion: event.PolicyVersion, ComponentVersion: event.ComponentVersion, CreatedAt: event.CreatedAt})
}

// recordEvent reserves a slot and inserts atomically. The conditional update
// serializes writers in the database, including independent Store processes.
func (s *GormStore) recordEvent(ctx context.Context, kind string, maximum int, model any) error {
	return s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&EventCapacityModel{}).Where("kind = ? AND event_count >= 0 AND event_count < ?", kind, maximum).
			Update("event_count", gorm.Expr("event_count + 1"))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return conversationstore.ErrResourceExhausted
		}
		return tx.Create(model).Error
	})
}

func (s *GormStore) CleanupUsage(ctx context.Context, access security.AccessContext, cutoff time.Time, limit int) (int, error) {
	return s.cleanupEvents(ctx, access, cutoff, limit, "usage", &UsageEventModel{})
}

func (s *GormStore) CleanupAudit(ctx context.Context, access security.AccessContext, cutoff time.Time, limit int) (int, error) {
	return s.cleanupEvents(ctx, access, cutoff, limit, "audit", &AuditEventModel{})
}

func (s *GormStore) cleanupEvents(ctx context.Context, access security.AccessContext, cutoff time.Time, limit int, kind string, model any) (int, error) {
	if err := access.Validate(); err != nil {
		return 0, err
	}
	if !access.IsSystem() {
		return 0, security.ErrResourceNotAccessible
	}
	if err := s.checkContext(ctx); err != nil {
		return 0, err
	}
	policy := s.currentUsageAuditPolicy()
	if limit <= 0 || limit > policy.CleanupBatchSize {
		limit = policy.CleanupBatchSize
	}
	cutoff = conversationstore.UsageAuditCleanupCutoff(cutoff, time.Now(), policy)
	removed := 0
	err := s.db.WithContext(normalizeContext(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&EventCapacityModel{}).Where("kind = ?", kind).
			Update("event_count", gorm.Expr("event_count + 0")).Error; err != nil {
			return err
		}
		var ids []string
		if err := tx.Model(model).Where("created_at < ?", cutoff).Order("created_at ASC, id ASC").
			Limit(limit).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		result := tx.Where("id IN ?", ids).Delete(model)
		if result.Error != nil {
			return result.Error
		}
		removed = int(result.RowsAffected)
		// Floor at zero: an externally corrupted negative count must not wedge
		// recordEvent into permanently reporting ErrResourceExhausted.
		return tx.Model(&EventCapacityModel{}).Where("kind = ?", kind).
			Update("event_count", gorm.Expr("CASE WHEN event_count >= ? THEN event_count - ? ELSE 0 END", removed, removed)).Error
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}
