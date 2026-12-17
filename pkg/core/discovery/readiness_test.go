//go:build cgo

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

package discovery

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/leader"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

type termInformer struct {
	controller.Informer
	synced bool
}

func (i *termInformer) HasSynced() bool { return i.synced }

func TestDiscoveryReadinessWithLeaderElection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })

	ctx := context.Background()
	local := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "local")
	peer := leader.NewLeaderElection(db, runtime.ResourceDiscovery, "peer")
	other := leader.NewLeaderElection(db, runtime.ResourceEngine, "other")
	d := &discoveryComponent{leaderElection: local, needsLeaderElection: true}
	require.NoError(t, local.EnsureTable())
	check := func(want bool) {
		t.Helper()
		ready, err := d.IsReady(ctx)
		require.NoError(t, err)
		require.Equal(t, want, ready)
	}

	informer := &termInformer{}
	d.informers = map[string]Informers{"mesh": {informer}}
	d.started.Store(true)
	check(false)
	require.True(t, other.TryAcquire(ctx))
	check(false)
	require.True(t, peer.TryAcquire(ctx))
	check(true)
	peer.Release(ctx)
	check(false)
	require.True(t, local.TryAcquire(ctx))
	check(false) // leadership alone cannot stand in for local sync
	d.subscribed.Store(true)
	check(false)
	informer.synced = true
	check(true)
	local.Release(ctx)
	check(false) // previous local sync must not make a follower ready

	// A failed renewal can leave a self-held lease in the shared database.
	require.NoError(t, db.Model(&leader.LeaderLease{}).Where("component = ?", runtime.ResourceDiscovery).
		Update("expires_at", time.Now().Add(time.Minute)).Error)
	check(false)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ready, err := d.IsReady(canceled)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, ready)
}
