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

package leader

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/apache/dubbo-admin/pkg/core/logger"
)

const (
	// DefaultLeaseDuration is the default duration for a leader lease
	DefaultLeaseDuration = 30 * time.Second
	// DefaultRenewInterval is the default interval for renewing the lease
	DefaultRenewInterval = 10 * time.Second
	// DefaultAcquireRetryInterval is the default retry interval for acquiring leadership
	DefaultAcquireRetryInterval = 5 * time.Second
)

// LeaderElection manages leader election for distributed components
// It uses database-based optimistic locking to ensure only one replica holds the lease at any time
type LeaderElection struct {
	db            *gorm.DB
	component     string
	holderID      string
	leaseDuration time.Duration
	renewInterval time.Duration
	acquireRetry  time.Duration
	confirmed     atomic.Pointer[confirmedLease]
	syncCheck     func() bool
	published     bool
	stopCh        chan struct{}
}

// Option is a functional option for configuring LeaderElection
type Option func(*LeaderElection)

// WithSyncCheck publishes cache readiness for this component's lease.
func WithSyncCheck(check func() bool) Option {
	return func(le *LeaderElection) { le.syncCheck = check }
}

// WithLeaseDuration sets the lease duration
func WithLeaseDuration(d time.Duration) Option {
	return func(le *LeaderElection) {
		le.leaseDuration = d
	}
}

// WithRenewInterval sets the renewal interval
func WithRenewInterval(d time.Duration) Option {
	return func(le *LeaderElection) {
		le.renewInterval = d
	}
}

// WithAcquireRetryInterval sets the acquisition retry interval
func WithAcquireRetryInterval(d time.Duration) Option {
	return func(le *LeaderElection) {
		le.acquireRetry = d
	}
}

// NewLeaderElection creates a new LeaderElection instance
func NewLeaderElection(db *gorm.DB, component, holderID string, opts ...Option) *LeaderElection {
	le := &LeaderElection{
		db:            db,
		component:     component,
		holderID:      holderID,
		leaseDuration: DefaultLeaseDuration,
		renewInterval: DefaultRenewInterval,
		acquireRetry:  DefaultAcquireRetryInterval,
		stopCh:        make(chan struct{}),
	}

	for _, opt := range opts {
		opt(le)
	}

	return le
}

// EnsureTable creates the leader_leases table if it doesn't exist
// This is idempotent and can be called multiple times
func (le *LeaderElection) EnsureTable() error {
	return le.db.AutoMigrate(&LeaderLease{})
}

// TryAcquire attempts to acquire the leader lease from an expired holder.
// It only competes for leases that have already expired and does NOT renew an
// existing self-held lease — use Renew for that.
// Returns true if the current holder successfully acquired the lease.
func (le *LeaderElection) TryAcquire(ctx context.Context) bool {
	le.published = false
	now := time.Now()
	expiresAt := now.Add(le.leaseDuration)

	// Only take over an expired lease; never pre-empt an active holder.
	result := le.db.WithContext(ctx).Model(&LeaderLease{}).
		Where("component = ? AND expires_at < ?", le.component, now).
		Updates(map[string]interface{}{
			"holder_id":      le.holderID,
			"acquired_at":    now,
			"expires_at":     expiresAt,
			"version":        gorm.Expr("version + 1"),
			"synced_version": 0,
		})

	if result.Error != nil {
		logger.Warnf("leader election: failed to update lease for component %s: %v", le.component, result.Error)
		le.confirmed.Store(nil)
		return false
	}

	// If the update succeeded (found a row to update)
	if result.RowsAffected > 0 {
		// Fetch the updated version
		var lease LeaderLease
		err := le.db.WithContext(ctx).
			Where("component = ? AND holder_id = ?", le.component, le.holderID).
			First(&lease).Error
		if err != nil {
			logger.Warnf("leader election: failed to read back updated lease for component %s: %v", le.component, err)
			le.confirmed.Store(nil)
			return false
		}
		return le.confirmLease(lease.ExpiresAt, lease.Version)
	}

	// No row was updated, try to insert a new record (lease doesn't exist)
	result = le.db.WithContext(ctx).Create(&LeaderLease{
		Component:  le.component,
		HolderID:   le.holderID,
		AcquiredAt: now,
		ExpiresAt:  expiresAt,
		Version:    1,
	})

	if result.Error != nil {
		// If insertion fails, it means another replica just created it
		// This is expected in concurrent scenarios
		logger.Debugf("leader election: failed to insert lease for component %s (probably created by another replica): %v", le.component, result.Error)
		le.confirmed.Store(nil)
		return false
	}

	return le.confirmLease(expiresAt, 1)
}

type confirmedLease struct {
	expiresAt time.Time
	version   int64
	renewing  bool
}

func (le *LeaderElection) confirmLease(expiresAt time.Time, version int64) bool {
	le.confirmed.Store(&confirmedLease{expiresAt: expiresAt, version: version})
	return le.IsLeader()
}

// Renew attempts to renew the current leader lease
// Returns true if the renewal was successful
func (le *LeaderElection) Renew(ctx context.Context) bool {
	confirmed := le.confirmed.Load()
	if confirmed == nil || !time.Now().Before(confirmed.expiresAt) {
		return false
	}
	ctx, cancel := context.WithDeadline(ctx, confirmed.expiresAt)
	defer cancel()

	now := time.Now()
	expiresAt := now.Add(le.leaseDuration)

	// Renew advances the lock version even within a single term.
	next := confirmed.version + 1
	renewing := *confirmed
	renewing.renewing = true
	le.confirmed.Store(&renewing)
	synced := le.syncCheck != nil && le.syncCheck()
	result := le.db.WithContext(ctx).Model(&LeaderLease{}).
		Where("component = ? AND holder_id = ? AND version = ? AND expires_at > ?", le.component, le.holderID, confirmed.version, now).
		Updates(map[string]interface{}{
			"acquired_at":    now,
			"expires_at":     expiresAt,
			"version":        next,
			"synced_version": syncedVersion(next, synced),
		})

	// A driver may return success after the deadline. The old term can
	// no longer prove uninterrupted ownership in that case.
	if ctx.Err() != nil || !time.Now().Before(confirmed.expiresAt) {
		le.confirmed.Store(nil)
		return false
	}
	if result.Error != nil {
		logger.Warnf("leader election: failed to renew lease for component %s: %v", le.component, result.Error)
		le.confirmed.Store(nil)
		return false
	}

	if result.RowsAffected > 0 {
		le.published = synced
		return le.confirmLease(expiresAt, next)
	}

	// Lease was lost (likely held by another replica now)
	logger.Warnf("leader election: lost leader lease for component %s (renewal failed, version mismatch)", le.component)
	le.confirmed.Store(nil)
	return false
}

// Release releases the leader lease for this holder
// This should be called when the holder voluntarily gives up leadership
func (le *LeaderElection) Release(ctx context.Context) {
	le.confirmed.Store(nil)

	expiresAt := time.Now().Add(-1 * time.Second) // Immediately expire the lease

	result := le.db.WithContext(ctx).Model(&LeaderLease{}).
		Where("component = ? AND holder_id = ?", le.component, le.holderID).
		Update("expires_at", expiresAt)

	if result.Error != nil {
		logger.Warnf("leader election: failed to release lease for component %s: %v", le.component, result.Error)
	}
}

// IsLeader returns true if this holder currently holds the leader lease
func (le *LeaderElection) IsLeader() bool {
	deadline := le.Deadline()
	return time.Now().Before(deadline)
}

// Deadline returns the last confirmed expiry, independently of any pending renewal.
func (le *LeaderElection) Deadline() time.Time {
	if lease := le.confirmed.Load(); lease != nil {
		return lease.expiresAt
	}
	return time.Time{}
}

// CheckWrite locks the lease until the resource transaction commits.
func (le *LeaderElection) CheckWrite(tx *gorm.DB) error {
	var lease LeaderLease
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("component = ? AND holder_id = ?", le.component, le.holderID).Take(&lease).Error
	if err != nil {
		return err
	}
	confirmed := le.confirmed.Load()
	now := time.Now()
	if confirmed == nil || !now.Before(confirmed.expiresAt) || !now.Before(lease.ExpiresAt) {
		return fmt.Errorf("lease for %s is no longer valid", le.component)
	}
	// The database may have committed our renewal before the driver's
	// response arrives. Only the old confirmed deadline applies until then.
	if lease.Version != confirmed.version && !(confirmed.renewing && lease.Version == confirmed.version+1) {
		return fmt.Errorf("lease version changed for %s", le.component)
	}
	return nil
}

func syncedVersion(version int64, synced bool) int64 {
	if synced {
		return version
	}
	return 0
}

// Only the election loop publishes sync state, serialized with acquire and
// renew. A delayed write cannot mark a different lease version ready.
func (le *LeaderElection) publishSync(ctx context.Context) {
	confirmed := le.confirmed.Load()
	if confirmed == nil || !time.Now().Before(confirmed.expiresAt) {
		return
	}
	synced := le.syncCheck()
	if synced == le.published {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	result := le.db.WithContext(ctx).Model(&LeaderLease{}).
		Where("component = ? AND holder_id = ? AND version = ? AND expires_at > ?",
			le.component, le.holderID, confirmed.version, time.Now()).
		Update("synced_version", syncedVersion(confirmed.version, synced))
	if result.Error == nil && result.RowsAffected == 1 {
		le.published = synced
	}
}

// HasSyncedPeer checks the current lease and excludes stale self-held leases.
func (le *LeaderElection) HasSyncedPeer(ctx context.Context) (bool, error) {
	var lease LeaderLease
	err := le.db.WithContext(ctx).Select("expires_at").
		Where("component = ? AND holder_id <> ? AND holder_id <> '' AND synced_version = version AND version > 0",
			le.component, le.holderID).Find(&lease).Error
	return err == nil && time.Now().Before(lease.ExpiresAt), err
}

// RunLeaderElection runs the leader election loop
// It blocks and runs onStartLeading/onStopLeading callbacks as leadership changes
// This is designed to be run in a separate goroutine
func (le *LeaderElection) RunLeaderElection(ctx context.Context, stopCh <-chan struct{},
	onStartLeading func(), onStopLeading func()) {

	ticker := time.NewTicker(le.acquireRetry)
	defer ticker.Stop()

	renewTicker := time.NewTicker(le.renewInterval)
	defer renewTicker.Stop()
	renewTicker.Stop() // Don't start renewal ticker yet

	var syncTick <-chan time.Time
	if le.syncCheck != nil {
		syncTicker := time.NewTicker(200 * time.Millisecond)
		defer syncTicker.Stop()
		syncTick = syncTicker.C
	}
	isLeader := false

	for {
		select {
		case <-ctx.Done():
			if isLeader {
				le.Release(context.Background())
				onStopLeading()
			}
			return
		case <-stopCh:
			if isLeader {
				le.Release(context.Background())
				onStopLeading()
			}
			return
		case <-syncTick:
			if isLeader {
				le.publishSync(ctx)
			}
		case <-ticker.C:
			// Try to acquire leadership if not already leader
			if !isLeader {
				if le.TryAcquire(ctx) {
					logger.Infof("leader election: component %s acquired leadership (holder: %s)", le.component, le.holderID)
					isLeader = true
					renewTicker.Reset(le.renewInterval)
					onStartLeading()
				}
			}
		case <-renewTicker.C:
			// Renew leadership if currently leader
			if isLeader {
				if !le.Renew(ctx) {
					logger.Warnf("leader election: component %s lost leadership (holder: %s)", le.component, le.holderID)
					isLeader = false
					renewTicker.Stop()
					ticker.Reset(le.acquireRetry)
					onStopLeading()
				}
			}
		}
	}
}

// GenerateHolderID generates a unique holder ID combining hostname and UUID
func GenerateHolderID() (string, error) {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}
	return fmt.Sprintf("%s-%s", hostname, uuid.New().String()), nil
}
