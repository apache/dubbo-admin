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
	"bytes"
	"context"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type loggingMessage struct {
	ID   string `gorm:"primaryKey"`
	Body string
}

func TestGORMLoggingOmitsFailedMessagePayloadAndDriverDiagnostics(t *testing.T) {
	const secret = "failed-message-conversation-payload"
	var output bytes.Buffer
	db := openLoggingTestDB(t, &output, time.Hour)
	if err := db.Create(&loggingMessage{ID: "message", Body: "first"}).Error; err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := db.Create(&loggingMessage{ID: "message", Body: secret}).Error; err == nil {
		t.Fatal("duplicate message unexpectedly succeeded")
	}
	logs := output.String()
	if !strings.Contains(logs, "error_type=") {
		t.Fatalf("failed write emitted no metadata log: %s", logs)
	}
	if strings.Contains(logs, secret) || strings.Contains(logs, "UNIQUE constraint failed") || strings.Contains(logs, "INSERT INTO") {
		t.Fatalf("failed write logged sensitive SQL or driver diagnostics: %s", logs)
	}
}

func TestGORMLoggingOmitsSlowMessagePayload(t *testing.T) {
	const secret = "slow-message-conversation-payload"
	var output bytes.Buffer
	db := openLoggingTestDB(t, &output, time.Nanosecond)
	output.Reset()
	if err := db.Create(&loggingMessage{ID: "slow-message", Body: secret}).Error; err != nil {
		t.Fatal(err)
	}
	logs := output.String()
	if !strings.Contains(logs, "gorm slow query") {
		t.Fatalf("slow write emitted no metadata log: %s", logs)
	}
	if strings.Contains(logs, secret) || strings.Contains(logs, "INSERT INTO") {
		t.Fatalf("slow write logged sensitive SQL: %s", logs)
	}
}

func openLoggingTestDB(t *testing.T, output *bytes.Buffer, threshold time.Duration) *gorm.DB {
	t.Helper()
	logger := newMetadataGORMLogger(log.New(output, "", 0), threshold, gormlogger.Warn)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "logging.db")), &gorm.Config{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&loggingMessage{}); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db = db.WithContext(context.Background())
	return db
}
