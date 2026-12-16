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
	"os"
	"testing"
	"time"

	gormstore "dubbo-admin-ai/store/gorm"
	storetest "dubbo-admin-ai/store/test"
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
			var replicas [2]*gormstore.GormStore
			for i := range replicas {
				db, err := gormstore.Open(target.driver, dsn, nil)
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
