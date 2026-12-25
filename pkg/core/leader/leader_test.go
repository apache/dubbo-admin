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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// setupTestDB creates an in-memory SQLite database for testing
func setupTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	return db
}

func TestLeaderElection_EnsureTable(t *testing.T) {
	db := setupTestDB(t)
	le := NewLeaderElection(db, "test-component", "holder-1")

	err := le.EnsureTable()
	assert.NoError(t, err)

	// Verify the table exists by creating another instance and checking again
	err = le.EnsureTable()
	assert.NoError(t, err)
}

func TestLeaderElection_TryAcquire(t *testing.T) {
	db := setupTestDB(t)
	le := NewLeaderElection(db, "test-component", "holder-1")
	err := le.EnsureTable()
	require.NoError(t, err)

	ctx := context.Background()

	// First attempt should succeed (no lease exists)
	acquired := le.TryAcquire(ctx)
	assert.True(t, acquired)
	assert.True(t, le.IsLeader())

	// Verify the lease was created
	var lease LeaderLease
	result := db.Where("component = ?", "test-component").First(&lease)
	assert.NoError(t, result.Error)
	assert.Equal(t, "holder-1", lease.HolderID)
}

func TestSyncPublicationFencedByLeaseVersion(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	synced := true
	le := NewLeaderElection(db, "discovery", "local", WithSyncCheck(func() bool { return synced }))
	peer := NewLeaderElection(db, "discovery", "peer")
	require.NoError(t, le.EnsureTable())
	require.True(t, le.TryAcquire(ctx))
	check := func(want bool) {
		t.Helper()
		ready, err := peer.HasSyncedPeer(ctx)
		require.NoError(t, err)
		require.Equal(t, want, ready)
	}
	check(false)
	le.publishSync(ctx)
	check(true)
	synced = false
	le.publishSync(ctx)
	check(false)

	// A late completion from the same holder cannot mark a new version.
	require.NoError(t, db.Model(&LeaderLease{}).Where("component = ?", "discovery").
		Update("version", gorm.Expr("version + 1")).Error)
	require.Error(t, db.Transaction(le.CheckWrite))
	synced = true
	le.publishSync(ctx)
	check(false)
	require.False(t, le.Renew(ctx))
}

func TestWriteDuringRenewalAcknowledgement(t *testing.T) {
	db := setupTestDB(t)
	le := NewLeaderElection(db, "discovery", "local")
	require.NoError(t, le.EnsureTable())
	require.True(t, le.TryAcquire(t.Context()))
	deadline := le.Deadline()
	var checked bool
	require.NoError(t, db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:renew_ack", func(*gorm.DB) {
		checked = true
		assert.Equal(t, deadline, le.Deadline())
		assert.NoError(t, db.Transaction(le.CheckWrite))
	}))
	require.True(t, le.Renew(t.Context()))
	require.True(t, checked)
}

func TestLeaderElection_TryAcquire_AlreadyHeld(t *testing.T) {
	db := setupTestDB(t)
	le1 := NewLeaderElection(db, "test-component", "holder-1")
	le2 := NewLeaderElection(db, "test-component", "holder-2")

	err := le1.EnsureTable()
	require.NoError(t, err)

	ctx := context.Background()

	// First holder acquires
	acquired := le1.TryAcquire(ctx)
	assert.True(t, acquired)

	// Second holder tries to acquire (should fail because lease is not expired)
	acquired = le2.TryAcquire(ctx)
	assert.False(t, acquired)
	assert.False(t, le2.IsLeader())
}

func TestLeaderElection_Renew(t *testing.T) {
	db := setupTestDB(t)
	le := NewLeaderElection(db, "test-component", "holder-1",
		WithLeaseDuration(1*time.Second),
		WithRenewInterval(500*time.Millisecond))

	err := le.EnsureTable()
	require.NoError(t, err)

	ctx := context.Background()

	// Acquire the lease first
	acquired := le.TryAcquire(ctx)
	assert.True(t, acquired)

	oldVersion := le.confirmed.Load().version

	// Renew should succeed
	renewed := le.Renew(ctx)
	assert.True(t, renewed)
	assert.Greater(t, le.confirmed.Load().version, oldVersion)

	// Verify the lease was updated
	var lease LeaderLease
	result := db.Where("component = ?", "test-component").First(&lease)
	assert.NoError(t, result.Error)
	assert.Greater(t, lease.Version, int64(1))
}

func TestLeaderElection_Release(t *testing.T) {
	db := setupTestDB(t)
	le := NewLeaderElection(db, "test-component", "holder-1")
	err := le.EnsureTable()
	require.NoError(t, err)

	ctx := context.Background()

	// Acquire the lease
	acquired := le.TryAcquire(ctx)
	assert.True(t, acquired)

	// Release it
	le.Release(ctx)
	assert.False(t, le.IsLeader())

	// Verify the lease has expired
	var lease LeaderLease
	result := db.Where("component = ?", "test-component").First(&lease)
	assert.NoError(t, result.Error)
	assert.True(t, lease.ExpiresAt.Before(time.Now()))
}

func TestLeaderElection_Failover(t *testing.T) {
	db := setupTestDB(t)
	le1 := NewLeaderElection(db, "test-component", "holder-1",
		WithLeaseDuration(100*time.Millisecond))
	le2 := NewLeaderElection(db, "test-component", "holder-2",
		WithLeaseDuration(100*time.Millisecond))

	err := le1.EnsureTable()
	require.NoError(t, err)

	ctx := context.Background()

	// First holder acquires
	acquired := le1.TryAcquire(ctx)
	assert.True(t, acquired)

	// Second holder cannot acquire yet
	acquired = le2.TryAcquire(ctx)
	assert.False(t, acquired)

	// Wait for lease to expire
	time.Sleep(150 * time.Millisecond)

	// Now second holder should be able to acquire
	acquired = le2.TryAcquire(ctx)
	assert.True(t, acquired)
	assert.True(t, le2.IsLeader())
}

func TestGenerateHolderID(t *testing.T) {
	id1, err := GenerateHolderID()
	assert.NoError(t, err)
	assert.NotEmpty(t, id1)

	id2, err := GenerateHolderID()
	assert.NoError(t, err)
	assert.NotEmpty(t, id2)

	// IDs should be different (due to UUID)
	assert.NotEqual(t, id1, id2)
}

func TestLeaderElection_IsLeader(t *testing.T) {
	db := setupTestDB(t)
	le := NewLeaderElection(db, "test-component", "holder-1")
	err := le.EnsureTable()
	require.NoError(t, err)

	ctx := context.Background()

	// Initially not leader
	assert.False(t, le.IsLeader())

	// After acquiring, should be leader
	le.TryAcquire(ctx)
	assert.True(t, le.IsLeader())

	// After releasing, should not be leader
	le.Release(ctx)
	assert.False(t, le.IsLeader())
}
