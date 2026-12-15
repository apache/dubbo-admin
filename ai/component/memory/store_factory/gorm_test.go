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

package storefactory

import (
	"database/sql"
	"errors"
	"testing"

	"gorm.io/gorm"
)

type closeTrackingConnPool struct {
	gorm.ConnPool
	closeCalls int
}

func (p *closeTrackingConnPool) Close() error {
	p.closeCalls++
	return nil
}

func TestCloseGormPoolClosesPoolWithoutSQLHandle(t *testing.T) {
	pool := &closeTrackingConnPool{}
	db := &gorm.DB{Config: &gorm.Config{ConnPool: pool}}
	if sqlDB, err := db.DB(); sqlDB != nil || !errors.Is(err, gorm.ErrInvalidDB) {
		t.Fatalf("db.DB() = (%v, %v), want (nil, %v)", sqlDB, err, gorm.ErrInvalidDB)
	}

	closeGormPool(db)

	if pool.closeCalls != 1 {
		t.Fatalf("pool.Close() calls = %d, want 1", pool.closeCalls)
	}
}

func TestCloseGormPoolIgnoresMissingPool(t *testing.T) {
	var sqlDB *sql.DB
	closeGormPool(nil)
	closeGormPool(&gorm.DB{Config: &gorm.Config{}})
	closeGormPool(&gorm.DB{Config: &gorm.Config{ConnPool: sqlDB}})
}
