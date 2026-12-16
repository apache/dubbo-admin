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
	"database/sql/driver"
	"errors"
	"time"

	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"

	"gorm.io/gorm"
)

// Serialize the schema checks, DDL and data repairs together. Locking just
// the backfill marker leaves concurrent cold starts racing to create tables.
func (s *GormStore) Migrate(ctx context.Context) error {
	if err := s.checkContext(ctx); err != nil {
		return err
	}
	db := s.db.WithContext(normalizeContext(ctx))
	switch db.Dialector.Name() {
	case "postgres":
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('dubbo-admin-ai:migrate'), hashtext(current_schema()))").Error; err != nil {
				return err
			}
			return s.migrate(tx)
		})
	case "mysql":
		return db.Connection(s.migrateMySQL)
	default:
		return s.migrate(db)
	}
}

// DDL implicitly commits in MySQL. A named lock survives those commits but
// belongs to the connection, so pin it until the migration has finished.
func (s *GormStore) migrateMySQL(db *gorm.DB) (err error) {
	const name = "CONCAT('dubbo-admin-ai:', MD5(DATABASE()))"
	conn := db.Statement.ConnPool.(*sql.Conn)
	var acquired int
	if err := conn.QueryRowContext(db.Statement.Context, "SELECT GET_LOCK("+name+", 60)").Scan(&acquired); err != nil {
		return err
	}
	if acquired != 1 {
		return errors.New("timed out waiting for AI schema migration lock")
	}
	defer func() {
		// Cancellation of startup must not leak a lock to the pool.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released int
		releaseErr := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK("+name+")").Scan(&released)
		if releaseErr == nil && released == 1 {
			return
		}
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		err = errors.Join(err, errors.New("failed to release AI schema migration lock"), releaseErr)
	}()
	return s.migrate(db.Session(&gorm.Session{NewDB: true}))
}

// Read candidates outside the repair transactions. Under MySQL REPEATABLE
// READ the first consistent read in each transaction must follow the Session
// lock so that a writer completing or appending a message wins the race.
func (s *GormStore) recoverStandaloneTurns(db *gorm.DB, now time.Time) error {
	var sessions []string
	if err := db.Model(&TurnModel{}).Distinct("session_id").
		Where(standaloneTurnFilter).Where("created_at <= ?", now.Add(-s.lifecycle.InteractionLease)).
		Order("session_id").Pluck("session_id", &sessions).Error; err != nil {
		return err
	}
	for _, id := range sessions {
		err := db.Transaction(func(tx *gorm.DB) error {
			session, err := s.findSession(tx, security.SystemAccessContext(), id, true)
			if errors.Is(err, conversationstore.ErrSessionNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			return s.releaseIdleTurns(tx, session, now)
		})
		if err != nil && !errors.Is(err, conversationstore.ErrSessionBusy) {
			return err
		}
	}
	return nil
}
