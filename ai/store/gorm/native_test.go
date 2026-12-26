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
	"fmt"
	"os"
	"testing"
	"time"

	gormstore "dubbo-admin-ai/store/gorm"
	storetest "dubbo-admin-ai/store/test"
	"dubbo-admin-ai/testutils"

	"github.com/firebase/genkit/go/ai"
	"gorm.io/gorm"
)

// Use dedicated test databases. An empty database exercises concurrent DDL
// on the first round and both rounds exercise the restart path on reruns.
func TestGormStore_ConcurrentMigration(t *testing.T) {
	for _, target := range []struct{ driver, env string }{
		{"postgres", "AI_TEST_POSTGRES_DSN"}, {"mysql", "AI_TEST_MYSQL_DSN"},
	} {
		t.Run(target.driver, func(t *testing.T) {
			dsn := os.Getenv(target.env)
			if dsn == "" {
				t.Skipf("%s is not set", target.env)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			replicas := migrationReplicas(t, target.driver, dsn)
			for round := 0; round < 2; round++ {
				start := make(chan struct{})
				results := make(chan error, len(replicas))
				for _, replica := range replicas {
					go func() {
						<-start
						results <- replica.Migrate(ctx)
					}()
				}
				close(start)
				for range replicas {
					if err := <-results; err != nil {
						t.Errorf("round %d: %v", round, err)
					}
				}
			}
			if !t.Failed() {
				storetest.RunInteractionReplayContract(t, replicas[0], replicas[1])
			}
		})
	}
}

func migrationReplicas(t *testing.T, driver, dsn string) [2]*gormstore.GormStore {
	t.Helper()
	var replicas [2]*gormstore.GormStore
	for i := range replicas {
		db, err := gormstore.Open(driver, dsn, nil)
		if err != nil {
			t.Fatal("cannot open test database")
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		// A migration must not need a second connection while holding its lock.
		pool.SetMaxOpenConns(1)
		replicas[i], err = gormstore.NewGormStore(db)
		if err != nil {
			t.Fatal(err)
		}
	}
	return replicas
}

func TestPostgresRepairReleasesLocksBetweenSessions(t *testing.T) {
	dsn := os.Getenv("AI_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("AI_TEST_POSTGRES_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	replicas := migrationReplicas(t, "postgres", dsn)
	writer, migrator := replicas[0], replicas[1]
	if err := writer.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	access := testutils.TestAccess()
	prefix := fmt.Sprintf("repair-%d-", time.Now().UnixNano())
	var turn uint64
	for _, id := range []string{prefix + "a", prefix + "b"} {
		if err := writer.Create(ctx, access, testutils.TestSession(id, time.Now())); err != nil {
			t.Fatal(err)
		}
		var err error
		if turn, err = writer.BeginTurn(ctx, access, id); err != nil {
			t.Fatal(err)
		}
		if err := writer.AddHistoryToTurn(ctx, access, id, turn, ai.NewUserTextMessage("old")); err != nil {
			t.Fatal(err)
		}
		expireStandaloneTurn(t, writer.DB(), id)
	}
	// At the second session lock, the first repair must already have released
	// both its DDL and tenant usage locks to the other replica.
	locks := 0
	var writeErr error
	err := migrator.DB().Callback().Query().Before("gorm:query").Register("test:write_during_repair", func(tx *gorm.DB) {
		if _, locked := tx.Statement.Clauses["FOR"]; !locked || tx.Statement.Table != "ai_sessions" {
			return
		}
		locks++
		if locks == 2 {
			writeCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			writeErr = writer.AddHistoryToTurn(writeCtx, access, prefix+"b", turn, ai.NewUserTextMessage("live"))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrator.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if locks < 2 || writeErr != nil {
		t.Fatalf("session locks=%d, concurrent append: %v", locks, writeErr)
	}
	if err := writer.AddHistoryToTurn(ctx, access, prefix+"b", turn, ai.NewUserTextMessage("continued")); err != nil {
		t.Fatalf("repair dropped the active turn: %v", err)
	}
}
