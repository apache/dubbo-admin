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
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Unix milliseconds avoid driver loc and database session time zone conversions.
type transactionRow struct {
	StateHash  string `gorm:"size:64;primaryKey;index:idx_admin_oauth_expiry,priority:2"`
	ProviderID string `gorm:"size:64;not null"`
	Payload    []byte `gorm:"not null"`
	CreatedAt  int64  `gorm:"autoCreateTime:false;not null"`
	ExpiresAt  int64  `gorm:"not null;index:idx_admin_oauth_expiry,priority:1"`
}

func (transactionRow) TableName() string { return "admin_oauth_transactions" }

type sessionRow struct {
	SessionIDHash string `gorm:"size:64;primaryKey;index:idx_admin_session_expiry,priority:2"`
	Payload       []byte `gorm:"not null"`
	CreatedAt     int64  `gorm:"autoCreateTime:false;not null"`
	ExpiresAt     int64  `gorm:"not null;index:idx_admin_session_expiry,priority:1"`
}

func (sessionRow) TableName() string { return "admin_sessions" }

func migrate(ctx context.Context, db *gorm.DB) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return db.WithContext(ctx).Connection(func(conn *gorm.DB) (err error) {
		// Session locks survive transaction rollback. Never return a possibly
		// locked connection to database/sql after a failed acquire or release.
		discard := func() { _ = conn.Statement.ConnPool.(*sql.Conn).Raw(func(any) error { return driver.ErrBadConn }) }
		acquire, release := "SELECT GET_LOCK('dubbo_admin_auth_schema', 20)", "SELECT RELEASE_LOCK('dubbo_admin_auth_schema')"
		if db.Name() == "postgres" {
			acquire = "SELECT pg_advisory_lock(7233175962368103796)"
			release = "SELECT pg_advisory_unlock(7233175962368103796)"
		}
		locked := true
		if db.Name() == "postgres" {
			err = conn.Exec(acquire).Error
		} else {
			err = conn.Raw(acquire).Row().Scan(&locked)
		}
		if err != nil || !locked {
			discard()
			return fmt.Errorf("acquire authentication schema lock: %v", err)
		}
		defer func() {
			releaseCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			var released bool
			if e := conn.WithContext(releaseCtx).Raw(release).Row().Scan(&released); e != nil || !released {
				discard()
				err = errors.Join(err, errors.New("failed to release authentication schema lock"))
			}
		}()
		return conn.AutoMigrate(&transactionRow{}, &sessionRow{})
	})
}

type dbStore struct {
	db    *gorm.DB
	clock string
	ttl   time.Duration
	aead  cipher.AEAD
}

type dbTransactions struct{ *dbStore }

type dbSessions struct{ *dbStore }

func newDBStores(ctx context.Context, db *gorm.DB, secret string, ttl time.Duration) (OAuthTransactionStore, ServerSessionStore, error) {
	// UTC_TIMESTAMP avoids ambiguous local timestamps during DST transitions.
	clock := "TIMESTAMPDIFF(MICROSECOND, '1970-01-01 00:00:00', UTC_TIMESTAMP(3)) DIV 1000"
	switch db.Name() {
	case "postgres":
		clock = "CAST(FLOOR(EXTRACT(EPOCH FROM clock_timestamp())*1000) AS BIGINT)"
	case "mysql":
	default:
		return nil, nil, errors.New("unsupported authentication database")
	}
	db = db.Session(&gorm.Session{Logger: logger.Discard})
	if err := migrate(ctx, db); err != nil {
		return nil, nil, fmt.Errorf("migrate authentication schema: %w", err)
	}
	makeStore := func(purpose string, lifetime time.Duration) (*dbStore, error) {
		key, err := hkdf.Key(sha256.New, []byte(secret), nil, "dubbo-admin/v1/"+purpose, 32)
		if err != nil {
			return nil, err
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
		return &dbStore{db, clock, lifetime, aead}, nil
	}
	tx, err := makeStore("oauth", oauthTransactionTTL)
	if err != nil {
		return nil, nil, err
	}
	sessions, err := makeStore("sessions", ttl)
	if err != nil {
		return nil, nil, err
	}
	return &dbTransactions{tx}, &dbSessions{sessions}, nil
}

func digest(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

func associatedData(key string, expires int64) []byte {
	return []byte(fmt.Sprintf("v1/%s/%d", key, expires))
}

func (s *dbStore) now(db *gorm.DB) (int64, error) {
	var ms int64
	err := db.Raw("SELECT " + s.clock).Row().Scan(&ms)
	return ms, err
}

func (s *dbTransactions) Put(ctx context.Context, v OAuthTransaction) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db := s.db.WithContext(ctx)
	now, err := s.now(db)
	if err != nil {
		return ErrStorage
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ErrStorage
	}
	row := transactionRow{StateHash: digest(v.State), ProviderID: v.ProviderID, CreatedAt: now, ExpiresAt: now + s.ttl.Milliseconds()}
	row.Payload = s.aead.Seal(nil, nil, raw, associatedData(row.StateHash, row.ExpiresAt))
	if db.Create(&row).Error != nil {
		return ErrStorage
	}
	return nil
}

func (s *dbTransactions) Consume(ctx context.Context, provider, state string) (OAuthTransaction, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out OAuthTransaction
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row transactionRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row, "state_hash = ?", digest(state)).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTransactionGone
		}
		if err != nil {
			return ErrStorage
		}
		if row.ProviderID != provider {
			return ErrProviderMismatch
		}
		raw, err := s.aead.Open(nil, nil, row.Payload, associatedData(row.StateHash, row.ExpiresAt))
		if err != nil || json.Unmarshal(raw, &out) != nil || out.ProviderID != provider || out.State != state {
			return ErrStorage
		}
		// Check the database clock in a new statement after waiting for the lock.
		res := tx.Where("expires_at > " + s.clock).Delete(&row)
		if res.Error != nil {
			return ErrStorage
		}
		if res.RowsAffected != 1 {
			return ErrTransactionGone
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrTransactionGone) || errors.Is(err, ErrProviderMismatch) {
			return OAuthTransaction{}, err
		}
		return OAuthTransaction{}, ErrStorage
	}
	return out, nil
}

func (s *dbSessions) Replace(ctx context.Context, previous, id string, p Principal) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := encodePrincipal(p)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if previous != "" {
			var old sessionRow
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("session_id_hash").Take(&old, "session_id_hash = ?", digest(previous)).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNoPrincipal
			}
			if err != nil {
				return err
			}
			res := tx.Where("expires_at > " + s.clock).Delete(&old)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrNoPrincipal
			}
		}
		now, err := s.now(tx)
		if err != nil {
			return err
		}
		row := sessionRow{SessionIDHash: digest(id), CreatedAt: now, ExpiresAt: now + s.ttl.Milliseconds()}
		row.Payload = s.aead.Seal(nil, nil, raw, associatedData(row.SessionIDHash, row.ExpiresAt))
		return tx.Create(&row).Error
	})
	if err != nil && !errors.Is(err, ErrNoPrincipal) {
		return ErrStorage
	}
	return err
}

func (s *dbSessions) Get(ctx context.Context, id string) (Principal, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row sessionRow
	err := s.db.WithContext(ctx).Take(&row, "session_id_hash = ? AND expires_at > "+s.clock, digest(id)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Principal{}, ErrNoPrincipal
	}
	if err != nil {
		return Principal{}, ErrStorage
	}
	raw, err := s.aead.Open(nil, nil, row.Payload, associatedData(row.SessionIDHash, row.ExpiresAt))
	if err != nil {
		return Principal{}, ErrStorage
	}
	return decodePrincipal(raw)
}

func (s *dbSessions) Revoke(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if s.db.WithContext(ctx).Delete(&sessionRow{}, "session_id_hash = ?", digest(id)).Error != nil {
		return ErrStorage
	}
	return nil
}

func (s *dbStore) purge(ctx context.Context, model any, key string, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	db := s.db.WithContext(ctx)
	var ids []string
	expired := "expires_at <= " + s.clock
	err := db.Model(model).Where(expired).Order("expires_at, "+key).Limit(limit).Pluck(key, &ids).Error
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	res := db.Where(key+" IN ? AND "+expired, ids).Delete(model)
	return res.RowsAffected, res.Error
}

func (s *dbSessions) DeleteExpired(ctx context.Context, limit int) (int64, error) {
	return s.purge(ctx, &sessionRow{}, "session_id_hash", limit)
}

func (s *dbTransactions) DeleteExpired(ctx context.Context, limit int) (int64, error) {
	return s.purge(ctx, &transactionRow{}, "state_hash", limit)
}
