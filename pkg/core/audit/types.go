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
	"strings"
	"time"
	"unicode/utf8"
)

const (
	StatusSuccess   = "success"
	StatusFailure   = "failure"
	ActorTypeLocal  = "local"
	ActorTypeOAuth  = "oauth"
	ActorTypeOIDC   = "oidc"
	ActorTypeAgent  = "agent"
	ActorTypeSystem = "system"
)

type AuditEvent struct {
	ID             string    `json:"id"`
	OccurredAt     time.Time `json:"timestamp"`
	Actor          string    `json:"actor"`
	ActorName      string    `json:"actorName,omitempty"`
	ActorType      string    `json:"actorType"`
	Module         string    `json:"module"`
	Action         string    `json:"action"`
	Mesh           string    `json:"mesh"`
	ResourceKind   string    `json:"resourceKind"`
	ResourceName   string    `json:"resourceName"`
	BeforeSnapshot string    `json:"beforeSnapshot,omitempty"`
	AfterSnapshot  string    `json:"afterSnapshot,omitempty"`
	Status         string    `json:"status"`
	ErrorMessage   string    `json:"errorMessage,omitempty"`
	ClientIP       string    `json:"clientIP,omitempty"`
	RequestID      string    `json:"requestID,omitempty"`
	DurationMs     int64     `json:"durationMs"`
}

// AuditQuery uses exact string matches and the half-open interval [StartTime, EndTime).
type AuditQuery struct {
	Actor, Module, Action, Mesh, ResourceKind, ResourceName, Status string
	StartTime, EndTime                                              *time.Time
	PageOffset, PageSize                                            int
}

type AuditPage struct {
	Total      int64        `json:"total"`
	PageOffset int          `json:"pageOffset"`
	PageSize   int          `json:"pageSize"`
	List       []AuditEvent `json:"list"`
}

var (
	ErrNotFound    = errors.New("audit record not found")
	ErrUnavailable = errors.New("audit service is unavailable")
	ErrQueueFull   = errors.New("audit queue is full")
	ErrInvalid     = errors.New("invalid audit input")
)

// The subject includes a provider ID (up to 64 characters), a colon and
// the OIDC sub (up to 255 characters). Match the actor column in auditModel.
const maxActorChars = 64 + 1 + 255

func validActor(actor string) bool {
	return len(actor) <= maxActorChars*utf8.UTFMax && utf8.ValidString(actor) &&
		!strings.ContainsRune(actor, 0) && utf8.RuneCountInString(actor) <= maxActorChars
}

func (q AuditQuery) Valid() bool {
	return q.PageOffset >= 0 && q.PageSize >= 1 && q.PageSize <= 100 &&
		(q.Status == "" || q.Status == StatusSuccess || q.Status == StatusFailure) &&
		(q.StartTime == nil || q.EndTime == nil || q.StartTime.Before(*q.EndTime)) &&
		validActor(q.Actor) && len(q.Module) <= 64 && len(q.Action) <= 64 && len(q.Mesh) <= 128 && len(q.ResourceKind) <= 128 && len(q.ResourceName) <= 512
}

// AuditRecorder accepts events from HTTP and non-HTTP callers. The recorder
// assigns the ID and timestamp. Supply only safe JSON summaries for snapshots.
type AuditRecorder interface {
	Record(context.Context, AuditEvent) error
}

type AuditReader interface {
	List(context.Context, AuditQuery) (*AuditPage, error)
	Get(context.Context, string) (*AuditEvent, error)
}

type AuditService interface {
	AuditRecorder
	AuditReader
	Flush(context.Context) error
	Close(context.Context) error
}

type Repository interface {
	Append(context.Context, AuditEvent) error
	List(context.Context, AuditQuery) (*AuditPage, error)
	Get(context.Context, string) (*AuditEvent, error)
	DeleteBefore(context.Context, time.Time, int) (int, error)
	TrimTo(context.Context, int64, int) (int, error)
}
