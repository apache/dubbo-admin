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

package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
)

// Supply dedicated empty test databases. Never drop pre-existing tables.
func TestAuthDatabase(t *testing.T) {
	for _, dialect := range []string{"mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("DUBBO_AUTH_TEST_" + strings.ToUpper(dialect))
			if dsn == "" {
				t.Skip("no isolated database configured")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cfg := &configauth.Config{SessionSecret: strings.Repeat("s", 32), ExpirationTime: 120}
			const replicas = 4
			var dbs [replicas]*gorm.DB
			for i := range dbs {
				var dialector gorm.Dialector = mysql.Open(dsn)
				if dialect == "postgres" {
					dialector = postgres.Open(dsn)
				}
				db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Discard})
				require.NoError(t, err)
				pool, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = pool.Close() })
				// Keep each replica on its own session with a different time zone.
				pool.SetMaxOpenConns(1)
				zone := []string{"+08:00", "-05:00", "+00:00", "+05:30"}[i]
				stmt := "SET time_zone = '" + zone + "'"
				if dialect == "postgres" {
					stmt = "SET TIME ZONE '" + zone + "'"
				}
				require.NoError(t, db.Exec(stmt).Error)
				dbs[i] = db
			}
			var name string
			query := "SELECT DATABASE()"
			if dialect == "postgres" {
				query = "SELECT current_database()"
			}
			require.NoError(t, dbs[0].Raw(query).Scan(&name).Error)
			require.True(t, strings.HasSuffix(name, "_test"), "database name must end in _test")
			for _, model := range []any{&transactionRow{}, &sessionRow{}} {
				require.False(t, dbs[0].Migrator().HasTable(model), "refusing to reuse existing tables")
			}
			t.Cleanup(func() { require.NoError(t, dbs[0].Migrator().DropTable(&transactionRow{}, &sessionRow{})) })
			var runtimes [replicas]*AuthRuntime
			gate := make(chan struct{})
			results := make(chan error, replicas)
			for i, db := range dbs {
				go func() {
					<-gate
					rt, err := NewDatabaseRuntime(ctx, cfg, db)
					runtimes[i] = rt
					results <- err
				}()
			}
			close(gate)
			var startup error
			for range replicas {
				startup = errors.Join(startup, <-results)
			}
			require.NoError(t, startup)
			require.True(t, dbs[0].Migrator().HasIndex(&transactionRow{}, "idx_admin_oauth_expiry"))
			require.True(t, dbs[0].Migrator().HasIndex(&sessionRow{}, "idx_admin_session_expiry"))
			for _, db := range dbs {
				var unlocked bool
				sql := "SELECT IS_FREE_LOCK('dubbo_admin_auth_schema')"
				if dialect == "postgres" {
					sql = "SELECT NOT EXISTS (SELECT FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory')"
				}
				require.NoError(t, db.Raw(sql).Row().Scan(&unlocked))
				require.True(t, unlocked)
			}

			a, b := runtimes[0], runtimes[1]
			provider := &stubProvider{id: "test", needsNonce: true}
			first, err := newServiceWithStore([]Provider{provider}, a.Transactions)
			require.NoError(t, err)
			second, err := newServiceWithStore([]Provider{&stubProvider{id: "test", needsNonce: true}}, b.Transactions)
			require.NoError(t, err)
			tx, _, err := first.BeginContext(ctx, "test")
			require.NoError(t, err)
			var row transactionRow
			require.NoError(t, dbs[1].Take(&row).Error)
			require.Equal(t, oauthTransactionTTL.Milliseconds(), row.ExpiresAt-row.CreatedAt)
			require.NotContains(t, string(row.Payload), tx.CodeVerifier)
			require.NotEqual(t, tx.State, row.StateHash)
			_, err = b.Transactions.Consume(ctx, "wrong", tx.State)
			require.ErrorIs(t, err, ErrProviderMismatch)
			require.Error(t, a.Transactions.Put(ctx, tx))
			_, err = second.Complete(ctx, "test", tx.State, "ok", tx)
			require.NoError(t, err)
			_, err = first.Complete(ctx, "test", tx.State, "ok", tx)
			require.ErrorIs(t, err, ErrTransactionGone)

			require.NoError(t, a.Transactions.Put(ctx, tx))
			const attempts = 100
			consumed := make(chan error, attempts)
			for i := range attempts {
				go func() {
					got, err := runtimes[i%replicas].Transactions.Consume(ctx, tx.ProviderID, tx.State)
					if err == nil && got != tx {
						err = errors.New("lost PKCE or nonce")
					}
					consumed <- err
				}()
			}
			winners := 0
			for range attempts {
				if err := <-consumed; err == nil {
					winners++
				} else {
					require.ErrorIs(t, err, ErrTransactionGone)
				}
			}
			require.Equal(t, 1, winners)

			p := LocalPrincipal("admin")
			require.NoError(t, a.sessions.Replace(ctx, "", "old", p))
			got, err := b.sessions.Get(ctx, "old")
			require.NoError(t, err)
			require.Equal(t, p, got)
			var sr sessionRow
			require.NoError(t, dbs[1].Take(&sr).Error)
			require.Equal(t, int64(120000), sr.ExpiresAt-sr.CreatedAt)
			require.NotContains(t, string(sr.Payload), p.Subject)
			require.NoError(t, b.sessions.Replace(ctx, "old", "new", p))
			require.ErrorIs(t, a.sessions.Replace(ctx, "old", "stale", p), ErrNoPrincipal)
			require.NoError(t, a.sessions.Replace(ctx, "", "other", p))
			require.Error(t, b.sessions.Replace(ctx, "new", "other", p))
			_, err = a.sessions.Get(ctx, "new")
			require.NoError(t, err, "failed rotation must roll back")
			require.NoError(t, a.sessions.Revoke(ctx, "new"))
			for _, r := range runtimes {
				_, err = r.sessions.Get(ctx, "new")
				require.ErrorIs(t, err, ErrNoPrincipal)
			}
			require.NoError(t, dbs[0].Model(&sessionRow{}).Where("session_id_hash = ?", digest("other")).Update("expires_at", sr.ExpiresAt+99999).Error)
			_, err = b.sessions.Get(ctx, "other")
			require.ErrorIs(t, err, ErrStorage, "tampered lifetime must fail authentication")
			require.NoError(t, b.sessions.Revoke(ctx, "other"))

			// Hold the row beyond its TTL. PostgreSQL transaction time and the
			// first statement's timestamp both precede the actual delete.
			a.Transactions.(*dbTransactions).ttl = 400 * time.Millisecond
			tx.State = "wait"
			require.NoError(t, a.Transactions.Put(ctx, tx))
			wait := make(chan error, 1)
			require.NoError(t, dbs[0].WithContext(ctx).Transaction(func(lock *gorm.DB) error {
				if err := lock.Exec("SELECT state_hash FROM admin_oauth_transactions WHERE state_hash=? FOR UPDATE", digest(tx.State)).Error; err != nil {
					return err
				}
				go func() { _, e := b.Transactions.Consume(ctx, "test", tx.State); wait <- e }()
				select {
				case <-time.After(550 * time.Millisecond):
					return nil
				case <-wait:
					return errors.New("consumer did not wait for the row lock")
				}
			}))
			require.ErrorIs(t, <-wait, ErrTransactionGone)
			a.sessions.(*dbSessions).ttl = -time.Second
			a.Transactions.(*dbTransactions).ttl = -time.Second
			for i := range 3 {
				tx.State = fmt.Sprint(i)
				require.NoError(t, a.sessions.Replace(ctx, "", tx.State, p))
				require.NoError(t, a.Transactions.Put(ctx, tx))
			}
			_, err = b.sessions.Get(ctx, "0")
			require.ErrorIs(t, err, ErrNoPrincipal)
			for _, fn := range []func(context.Context, int) (int64, error){b.sessions.DeleteExpired, b.Transactions.DeleteExpired} {
				n, e := fn(ctx, 2)
				require.NoError(t, e)
				require.Equal(t, int64(2), n)
			}
			a.cleanup(ctx)
			for _, model := range []any{&transactionRow{}, &sessionRow{}} {
				var n int64
				require.NoError(t, dbs[0].Model(model).Count(&n).Error)
				require.Zero(t, n)
			}
			cancelled, stop := context.WithCancel(ctx)
			stop()
			_, err = b.sessions.Get(cancelled, "x")
			require.ErrorIs(t, err, ErrStorage)
			require.ErrorIs(t, b.sessions.Revoke(cancelled, "x"), ErrStorage)
			require.ErrorIs(t, b.Transactions.Put(cancelled, tx), ErrStorage)
		})
	}
}
