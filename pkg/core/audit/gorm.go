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

package audit

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type auditModel struct {
	ID             string `gorm:"column:id;primaryKey;size:36;index:idx_audit_time,priority:2;index:idx_audit_mesh_time,priority:3;index:idx_audit_actor_time,priority:3;index:idx_audit_module_action_time,priority:4"`
	OccurredAt     int64  `gorm:"column:occurred_at;not null;index:idx_audit_time,priority:1;index:idx_audit_mesh_time,priority:2;index:idx_audit_actor_time,priority:2;index:idx_audit_module_action_time,priority:3"`
	Actor          string `gorm:"column:actor;size:255;index:idx_audit_actor_time,priority:1"`
	ActorName      string `gorm:"column:actor_name;size:255"`
	ActorType      string `gorm:"column:actor_type;size:32"`
	Module         string `gorm:"column:module;size:64;index:idx_audit_module_action_time,priority:1"`
	Action         string `gorm:"column:action;size:64;index:idx_audit_module_action_time,priority:2"`
	Mesh           string `gorm:"column:mesh;size:128;index:idx_audit_mesh_time,priority:1"`
	ResourceKind   string `gorm:"column:resource_kind;size:128"`
	ResourceName   string `gorm:"column:resource_name;size:512"`
	BeforeSnapshot string `gorm:"column:before_snapshot;type:text"`
	AfterSnapshot  string `gorm:"column:after_snapshot;type:text"`
	Status         string `gorm:"column:status;size:16"`
	ErrorMessage   string `gorm:"column:error_message;type:text"`
	ClientIP       string `gorm:"column:client_ip;size:45"`
	RequestID      string `gorm:"column:request_id;size:128"`
	DurationMs     int64  `gorm:"column:duration_ms"`
}

func (auditModel) TableName() string { return "operation_audit_logs" }

func toModel(e AuditEvent) auditModel {
	return auditModel{ID: e.ID, OccurredAt: e.OccurredAt.UnixMilli(),
		Actor: e.Actor, ActorName: e.ActorName, ActorType: e.ActorType,
		Module: e.Module, Action: e.Action, Mesh: e.Mesh,
		ResourceKind: e.ResourceKind, ResourceName: e.ResourceName,
		BeforeSnapshot: e.BeforeSnapshot, AfterSnapshot: e.AfterSnapshot,
		Status: e.Status, ErrorMessage: e.ErrorMessage,
		ClientIP: e.ClientIP, RequestID: e.RequestID, DurationMs: e.DurationMs}
}

func fromModel(m auditModel) AuditEvent {
	return AuditEvent{ID: m.ID, OccurredAt: time.UnixMilli(m.OccurredAt).UTC(),
		Actor: m.Actor, ActorName: m.ActorName, ActorType: m.ActorType,
		Module: m.Module, Action: m.Action, Mesh: m.Mesh,
		ResourceKind: m.ResourceKind, ResourceName: m.ResourceName,
		BeforeSnapshot: m.BeforeSnapshot, AfterSnapshot: m.AfterSnapshot,
		Status: m.Status, ErrorMessage: m.ErrorMessage,
		ClientIP: m.ClientIP, RequestID: m.RequestID, DurationMs: m.DurationMs}
}

type gormRepository struct{ db *gorm.DB }

func NewGormRepository(db *gorm.DB) Repository { return &gormRepository{db: quietDB(db)} }

// Never log interpolated audit values on driver errors or slow queries.
func quietDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: logger.Discard})
}

func (r *gormRepository) Append(ctx context.Context, e AuditEvent) error {
	row := toModel(e)
	return r.db.WithContext(ctx).Create(&row).Error
}

const summaryColumns = "id, occurred_at, actor, actor_name, actor_type, module, action, mesh, resource_kind, resource_name, status, duration_ms"

func (r *gormRepository) List(ctx context.Context, q AuditQuery) (*AuditPage, error) {
	if !q.Valid() {
		return nil, ErrInvalid
	}
	query := applyFilters(r.db.WithContext(ctx).Model(&auditModel{}), q)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	var rows []auditModel
	err := query.Select(summaryColumns).
		Order("occurred_at DESC, id DESC").Offset(q.PageOffset).Limit(q.PageSize).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]AuditEvent, len(rows))
	for i := range rows {
		out[i] = fromModel(rows[i])
	}
	return &AuditPage{Total: total, PageOffset: q.PageOffset, PageSize: q.PageSize, List: out}, nil
}

func (r *gormRepository) Get(ctx context.Context, id string) (*AuditEvent, error) {
	var row auditModel
	err := r.db.WithContext(ctx).Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	e := fromModel(row)
	return &e, nil
}

// Millisecond instants satisfying a half-open range use the ceiling of both bounds.
func ceilMillis(t time.Time) int64 {
	ms := t.UnixMilli()
	if t.Nanosecond()%1_000_000 != 0 {
		ms++
	}
	return ms
}

func applyFilters(db *gorm.DB, q AuditQuery) *gorm.DB {
	for _, pair := range [][2]string{{"actor", q.Actor}, {"module", q.Module}, {"action", q.Action}, {"mesh", q.Mesh}, {"resource_kind", q.ResourceKind}, {"resource_name", q.ResourceName}, {"status", q.Status}} {
		column, value := pair[0], pair[1]
		if value == "" {
			continue
		}
		db = db.Where(column+" = ?", value)
		// Keep the indexed equality and reject collation-equivalent identifiers.
		if db.Dialector.Name() == "mysql" {
			db = db.Where("CAST("+column+" AS BINARY) = CAST(? AS BINARY)", value)
		}
	}
	if q.StartTime != nil {
		db = db.Where("occurred_at >= ?", ceilMillis(*q.StartTime))
	}
	if q.EndTime != nil {
		db = db.Where("occurred_at < ?", ceilMillis(*q.EndTime))
	}
	return db
}

func (r *gormRepository) DeleteBefore(ctx context.Context, before time.Time, batch int) (int, error) {
	db := r.db.WithContext(ctx).Model(&auditModel{}).Where("occurred_at < ?", ceilMillis(before))
	return r.deleteBatch(ctx, db.Order("occurred_at ASC, id ASC").Limit(batch))
}

func (r *gormRepository) TrimTo(ctx context.Context, limit int64, batch int) (int, error) {
	db := r.db.WithContext(ctx).Model(&auditModel{})
	// Only select rows outside the newest retention window. Concurrent cleaners
	// can race on the same IDs without removing additional retained rows.
	return r.deleteBatch(ctx, db.Order("occurred_at DESC, id DESC").Offset(int(limit)).Limit(batch))
}

func (r *gormRepository) deleteBatch(ctx context.Context, query *gorm.DB) (int, error) {
	var ids []string
	if err := query.Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := r.db.WithContext(ctx).Where("id IN ?", ids).Delete(&auditModel{})
	return int(res.RowsAffected), res.Error
}
