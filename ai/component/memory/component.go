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
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	storefactory "dubbo-admin-ai/component/memory/store_factory"
	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
)

// MemoryComponent owns the single conversation Store shared by runtime
// consumers. The legacy HistoryMemory accessors remain for compatibility, but
// are initialized only when explicitly requested and are not a production data
// source.
type MemoryComponent struct {
	instanceName          string
	spec                  MemorySpec
	historyKey            HistoryKey
	maxTurns              int
	legacyOnce            sync.Once
	legacyErr             error
	memoryCtx             context.Context
	memory                *HistoryMemory
	storeMu               sync.RWMutex
	store                 conversationstore.BackendStore
	storeCloser           io.Closer
	rt                    *runtime.Runtime
	cleanupCtx            context.Context
	cleanupCancel         context.CancelFunc
	cleanupWG             sync.WaitGroup
	cleanupMu             sync.RWMutex
	cleanupHandlers       map[string]conversationstore.DerivedArtifactCleanupHandler
	cleanupSessionCursor  conversationstore.CleanupCursor
	cleanupArtifactCursor conversationstore.CleanupCursor
	usageAuditPolicy      conversationstore.UsageAuditPolicy
}

func NewMemoryComponent(historyKey HistoryKey, maxTurns ...int) (runtime.Component, error) {
	limit := 100
	if len(maxTurns) > 0 {
		limit = maxTurns[0]
	}
	spec := MemorySpec{Backend: DefaultBackend, HistoryKey: historyKey, MaxTurns: limit}
	spec.applyPolicyDefaults()
	return &MemoryComponent{
		spec:            spec,
		historyKey:      historyKey,
		maxTurns:        limit,
		cleanupHandlers: make(map[string]conversationstore.DerivedArtifactCleanupHandler),
	}, nil
}

func (m *MemoryComponent) GetLifecyclePolicy() conversationstore.LifecyclePolicy {
	// runCleanup feeds CleanupInterval straight into time.NewTicker, which
	// panics on a non-positive value. Fill defaults so an omitted config cannot
	// crash the cleanup worker at startup.
	return conversationstore.LifecyclePolicy{
		Retention:        time.Duration(m.spec.Lifecycle.RetentionSeconds) * time.Second,
		CleanupInterval:  time.Duration(m.spec.Lifecycle.CleanupIntervalSeconds) * time.Second,
		CleanupBatchSize: m.spec.Lifecycle.CleanupBatchSize,
		InteractionLease: time.Duration(m.spec.Lifecycle.InteractionLeaseSeconds) * time.Second,
	}.WithDefaults()
}

// NewMemoryComponentFromSpec creates a memory component from the complete
// configuration decoded by the runtime factory.
func NewMemoryComponentFromSpec(spec MemorySpec) (runtime.Component, error) {
	spec.Backend = strings.ToLower(strings.TrimSpace(spec.Backend))
	if spec.Backend == "" {
		spec.Backend = DefaultBackend
	}
	if spec.HistoryKey == "" {
		spec.HistoryKey = ChatHistoryKey
	}
	if spec.MaxTurns == 0 {
		spec.MaxTurns = DefaultMemorySpec().MaxTurns
	}
	spec.applyPolicyDefaults()
	if spec.Database != nil {
		spec.Database.applyDefaults()
	}
	return &MemoryComponent{
		spec:            spec,
		historyKey:      spec.HistoryKey,
		maxTurns:        spec.MaxTurns,
		cleanupHandlers: make(map[string]conversationstore.DerivedArtifactCleanupHandler),
	}, nil
}

func (m *MemoryComponent) RegisterDerivedArtifactCleanupHandler(kind string, handler conversationstore.DerivedArtifactCleanupHandler) error {
	kind = strings.TrimSpace(kind)
	if kind == "" || handler == nil {
		return fmt.Errorf("derived artifact kind and cleanup handler are required")
	}
	m.cleanupMu.Lock()
	defer m.cleanupMu.Unlock()
	if _, exists := m.cleanupHandlers[kind]; exists {
		return fmt.Errorf("derived artifact cleanup handler %q is already registered", kind)
	}
	m.cleanupHandlers[kind] = handler
	return nil
}

func (m *MemoryComponent) Name() string {
	if m.instanceName != "" {
		return m.instanceName
	}
	return "memory"
}

func (m *MemoryComponent) SetName(name string) {
	m.instanceName = name
}

func (m *MemoryComponent) Validate() error {
	return m.spec.Validate()
}

func (m *MemoryComponent) Init(rt *runtime.Runtime) (err error) {
	m.rt = rt
	quota := conversationstore.QuotaPolicy{
		ExplicitMemory:       m.spec.ExplicitMemory,
		MaxSessionsPerTenant: m.spec.Quota.MaxSessionsPerTenant, MaxTurnsPerSession: m.spec.MaxTurns,
		MaxEventsPerTurn: m.spec.Quota.MaxEventsPerTurn, MaxSessionBytes: m.spec.Quota.MaxSessionBytes,
		MaxTenantBytes: m.spec.Quota.MaxTenantBytes, MaxInMemoryEntities: m.spec.Quota.MaxInMemoryEntities,
	}
	lifecycle := m.GetLifecyclePolicy()
	usageAudit := conversationstore.UsageAuditPolicy{Retention: time.Duration(m.spec.UsageAudit.RetentionSeconds) * time.Second, MaxUsageEvents: m.spec.UsageAudit.MaxUsageEvents, MaxAuditEvents: m.spec.UsageAudit.MaxAuditEvents, CleanupBatchSize: m.spec.UsageAudit.CleanupBatchSize}
	m.usageAuditPolicy = usageAudit
	config := storefactory.Config{
		Backend:    m.spec.Backend,
		Quota:      quota,
		Lifecycle:  lifecycle,
		UsageAudit: usageAudit,
	}
	if m.spec.Database != nil {
		config.Database = &storefactory.DatabaseConfig{
			Driver:       m.spec.Database.Driver,
			DSN:          m.spec.Database.DSN,
			MaxOpenConns: m.spec.Database.MaxOpenConns,
			MaxIdleConns: m.spec.Database.MaxIdleConns,
		}
	}
	store, closer, err := storefactory.Open(config)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && closer != nil {
			_ = closer.Close()
		}
	}()
	if summaries, ok := store.(conversationstore.SummaryMaintenanceStore); ok {
		if err := m.RegisterDerivedArtifactCleanupHandler(conversationstore.SummaryArtifactKind, conversationstore.DerivedArtifactCleanupFunc(func(ctx context.Context, artifact conversationstore.DerivedArtifact) error {
			return summaries.DeleteSummary(ctx, security.SystemAccessContext(), artifact)
		})); err != nil {
			return err
		}
	}
	if memories, ok := store.(conversationstore.ExplicitMemoryMaintenanceStore); ok {
		if err := m.RegisterDerivedArtifactCleanupHandler(conversationstore.MemoryArtifactKind, conversationstore.DerivedArtifactCleanupFunc(func(ctx context.Context, artifact conversationstore.DerivedArtifact) error {
			return memories.DeleteSourceMemory(ctx, security.SystemAccessContext(), artifact)
		})); err != nil {
			return err
		}
	}
	m.storeMu.Lock()
	m.store, m.storeCloser = store, closer
	m.storeMu.Unlock()
	rt.GetLogger().Info("Memory component initialized",
		"history_key", m.historyKey,
		"retention", time.Duration(m.spec.Lifecycle.RetentionSeconds)*time.Second)

	return nil
}

func (m *MemoryComponent) Start() error {
	if _, err := m.GetStore(); err != nil {
		return err
	}
	m.cleanupCtx, m.cleanupCancel = context.WithCancel(context.Background())
	m.cleanupWG.Add(1)
	go m.runCleanup()
	return nil
}

func (m *MemoryComponent) Stop() error {
	if m.cleanupCancel != nil {
		m.cleanupCancel()
	}
	m.cleanupWG.Wait()
	m.storeMu.Lock()
	closer := m.storeCloser
	m.store, m.storeCloser = nil, nil
	m.storeMu.Unlock()
	if closer != nil {
		return closer.Close()
	}
	return nil
}

func (m *MemoryComponent) runCleanup() {
	defer m.cleanupWG.Done()
	policy := m.GetLifecyclePolicy()
	ticker := time.NewTicker(policy.CleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			count, err := m.runCleanupOnce(m.cleanupCtx, now, policy.CleanupBatchSize)
			if err != nil {
				m.rt.GetLogger().Error("Failed to run conversation cleanup", "error", security.SafeError(err))
			} else if count > 0 {
				m.rt.GetLogger().Info("Completed conversation cleanup", "count", count)
			}
		case <-m.cleanupCtx.Done():
			return
		}
	}
}

func (m *MemoryComponent) runCleanupOnce(ctx context.Context, now time.Time, batchSize int) (int, error) {
	access := security.SystemAccessContext()

	// Conversation and derived-artifact cleanup enforces the privacy retention
	// contract. It must run even when usage/audit maintenance is unsupported or
	// failing, so the two paths report their errors independently.
	deleted, sessionErr := m.cleanupConversations(ctx, access, now, batchSize)
	usageAuditDeleted, usageAuditErr := m.cleanupUsageAudit(ctx, access, now)
	return deleted + usageAuditDeleted, errors.Join(sessionErr, usageAuditErr)
}

// cleanupUsageAudit prunes usage and audit metadata. These tables are
// best-effort accounting data and must never block conversation retention.
func (m *MemoryComponent) cleanupUsageAudit(ctx context.Context, access security.AccessContext, now time.Time) (int, error) {
	usageAuditStore, ok := m.store.(conversationstore.UsageAuditMaintenanceStore)
	if !ok {
		return 0, nil
	}
	usageCutoff := now.Add(-m.usageAuditPolicy.Retention)
	usageDeleted, usageErr := usageAuditStore.CleanupUsage(ctx, access, usageCutoff, m.usageAuditPolicy.CleanupBatchSize)
	auditDeleted, auditErr := usageAuditStore.CleanupAudit(ctx, access, usageCutoff, m.usageAuditPolicy.CleanupBatchSize)
	return usageDeleted + auditDeleted, errors.Join(usageErr, auditErr)
}

func (m *MemoryComponent) cleanupConversations(ctx context.Context, access security.AccessContext, now time.Time, batchSize int) (int, error) {
	deleted, nextSession, err := m.store.DeleteExpiredPage(ctx, access, now, m.cleanupSessionCursor, batchSize)
	if err != nil {
		return deleted, err
	}
	m.cleanupSessionCursor = nextSession
	artifacts, nextArtifact, err := m.store.ListDerivedArtifactsForCleanupPage(ctx, access, now, m.cleanupArtifactCursor, batchSize)
	if err != nil {
		return deleted, err
	}
	cleanedArtifact := false
	for i := range artifacts {
		m.cleanupMu.RLock()
		handler := m.cleanupHandlers[artifacts[i].Kind]
		m.cleanupMu.RUnlock()
		if handler == nil {
			if err := m.store.MarkDerivedArtifactCleanupFailed(ctx, access, artifacts[i].ID, "HANDLER_REQUIRED", now); err != nil {
				return deleted, err
			}
			continue
		}
		if err := handler.CleanupDerivedArtifact(ctx, artifacts[i]); err != nil {
			if markErr := m.store.MarkDerivedArtifactCleanupFailed(ctx, access, artifacts[i].ID, "CLEANUP_FAILED", now); markErr != nil {
				return deleted, markErr
			}
			m.rt.GetLogger().Error("Failed to clean derived artifact", "artifact_id", artifacts[i].ID, "artifact_kind", artifacts[i].Kind, "error", security.SafeError(err))
			continue
		}
		if err := m.store.MarkDerivedArtifactDeleted(ctx, access, artifacts[i].ID); err != nil {
			return deleted, err
		}
		cleanedArtifact = true
	}
	// Advance only after the whole page was processed. If a mark call fails and
	// the sweep aborts, the next round must see the unprocessed artifacts again
	// instead of skipping them until the cursor wraps.
	m.cleanupArtifactCursor = nextArtifact
	if !cleanedArtifact {
		return deleted, nil
	}
	// Sessions unblocked by this artifact pass may sit anywhere in the keyset,
	// including behind the primary cursor. Rescan from the beginning so they
	// reach their terminal state in the same round instead of waiting for the
	// cursor to wrap.
	finalized, nextSession, err := m.store.DeleteExpiredPage(ctx, access, now, conversationstore.CleanupCursor{}, batchSize)
	if err != nil {
		return deleted + finalized, err
	}
	if !m.cleanupSessionCursor.Valid {
		m.cleanupSessionCursor = nextSession
	}
	return deleted + finalized, nil
}

// initLegacyMemory initializes the deprecated context-backed memory only when
// a legacy caller explicitly requests it.
func (m *MemoryComponent) initLegacyMemory() {
	m.legacyOnce.Do(func() {
		m.memoryCtx = NewMemoryContext(m.historyKey)
		m.memory, m.legacyErr = GetHistoryMemory(m.memoryCtx, m.historyKey)
	})
}

// GetContext returns the deprecated context-backed memory context.
func (m *MemoryComponent) GetContext() context.Context {
	m.initLegacyMemory()
	return m.memoryCtx
}

// GetStore returns the single conversation Store shared by runtime consumers.
func (m *MemoryComponent) GetStore() (conversationstore.Store, error) {
	m.storeMu.RLock()
	defer m.storeMu.RUnlock()
	if m.store == nil {
		return nil, fmt.Errorf("store not initialized")
	}
	return m.store, nil
}

// GetMaintenanceStore returns the privileged lifecycle contract for runtime
// components that own cleanup or migration.
func (m *MemoryComponent) GetMaintenanceStore() (conversationstore.MaintenanceStore, error) {
	m.storeMu.RLock()
	defer m.storeMu.RUnlock()
	if m.store == nil {
		return nil, fmt.Errorf("store not initialized")
	}
	return m.store, nil
}

// GetMemory returns the deprecated HistoryMemory instance for compatibility.
func (m *MemoryComponent) GetMemory() (*HistoryMemory, error) {
	m.initLegacyMemory()
	return m.memory, m.legacyErr
}
