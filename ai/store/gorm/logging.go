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
	"errors"
	"log"
	"os"
	"time"

	gormlogger "gorm.io/gorm/logger"
)

const defaultSlowQueryThreshold = 200 * time.Millisecond

type metadataGORMLogger struct {
	writer        gormlogger.Writer
	slowThreshold time.Duration
	level         gormlogger.LogLevel
}

func newMetadataGORMLogger(writer gormlogger.Writer, slowThreshold time.Duration, level gormlogger.LogLevel) gormlogger.Interface {
	if writer == nil {
		writer = log.New(os.Stdout, "\r\n", log.LstdFlags)
	}
	return &metadataGORMLogger{writer: writer, slowThreshold: slowThreshold, level: level}
}

func (l *metadataGORMLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	clone := *l
	clone.level = level
	return &clone
}

func (l *metadataGORMLogger) Info(context.Context, string, ...interface{})  {}
func (l *metadataGORMLogger) Warn(context.Context, string, ...interface{})  {}
func (l *metadataGORMLogger) Error(context.Context, string, ...interface{}) {}

func (l *metadataGORMLogger) Trace(_ context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.level <= gormlogger.Silent {
		return
	}
	elapsed := time.Since(begin)
	failed := err != nil && !errors.Is(err, gormlogger.ErrRecordNotFound)
	slow := l.slowThreshold > 0 && elapsed > l.slowThreshold
	if (!failed || l.level < gormlogger.Error) && (!slow || l.level < gormlogger.Warn) {
		return
	}
	_, rows := fc()
	switch {
	case failed && l.level >= gormlogger.Error:
		l.writer.Printf("gorm trace failed error_type=%T elapsed_ms=%.3f rows=%d", err, float64(elapsed.Nanoseconds())/1e6, rows)
	case slow && l.level >= gormlogger.Warn:
		l.writer.Printf("gorm slow query threshold=%s elapsed_ms=%.3f rows=%d", l.slowThreshold, float64(elapsed.Nanoseconds())/1e6, rows)
	}
}

func (l *metadataGORMLogger) ParamsFilter(_ context.Context, sql string, _ ...interface{}) (string, []interface{}) {
	return sql, nil
}
