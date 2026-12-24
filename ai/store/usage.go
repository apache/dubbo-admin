// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements.  See the NOTICE file distributed with
// this work for additional information regarding copyright ownership.
// The ASF licenses this file to You under the Apache License, Version 2.0
// (the "License"); you may not use this file except in compliance with
// the License.  You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package store

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"dubbo-admin-ai/security"
)

const toolCallIDFingerprintPrefix = "toolref:v1:"

var ErrInvalidAuditMetadata = errors.New("invalid audit metadata")

// FingerprintToolCallID converts an untrusted Provider reference into a
// bounded, interaction-scoped identifier suitable for durable metadata.
func FingerprintToolCallID(interactionID, raw string) string {
	if raw == "" {
		return ""
	}
	digest := sha256.Sum256([]byte("dubbo-admin-ai/tool-call-id/v1\x00" + interactionID + "\x00" + raw))
	return toolCallIDFingerprintPrefix + base64.RawURLEncoding.EncodeToString(digest[:])
}

// ValidateAuditToolCallID prevents Store callers from bypassing the recorder
// and persisting raw Provider-controlled text.
func ValidateAuditToolCallID(value string) error {
	if value == "" {
		return nil
	}
	if !strings.HasPrefix(value, toolCallIDFingerprintPrefix) {
		return ErrInvalidAuditMetadata
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(value, toolCallIDFingerprintPrefix))
	if err != nil || len(decoded) != sha256.Size {
		return ErrInvalidAuditMetadata
	}
	return nil
}

const (
	UsageCallInteraction = "interaction"
	UsageCallModel       = "model"
	UsageCallTool        = "tool"

	UsageAmountEstimated = "estimated"
	UsageAmountProvider  = "provider"
	UsageAmountUnknown   = "unknown"
	UsageCostKnown       = "known"
	UsageCostUnknown     = "unknown"
)

// UsageEvent contains privacy-safe accounting metadata. Token pointers retain
// the distinction between an unavailable value and a real zero.
type UsageEvent struct {
	EstimatedInputTokens *int
	TemplateRef          string
	CompilerVersion      string
	EstimatorVersion     string
	SchemaVersion        string
	ID                   string
	TenantID             string
	UserID               string
	SessionID            string
	InteractionID        string
	CallID               string
	CallType             string
	Provider             string
	Model                string
	ProviderVersion      string
	ModelVersion         string
	PolicyVersion        string
	AmountSource         string
	InputTokens          *int
	OutputTokens         *int
	TotalTokens          *int
	PricingVersion       string
	CostStatus           string
	Cost                 *float64
	Status               string
	ReasonCode           string
	Attempt              int
	Retry                bool
	Auxiliary            bool
	CreatedAt            time.Time
}

type AuditEvent struct {
	SchemaVersion    string
	ID               string
	TenantID         string
	UserID           string
	SessionID        string
	InteractionID    string
	CallID           string // Model call identifier, shared with UsageEvent.
	ToolCallID       string // Fingerprint of the Provider reference, scoped to the interaction.
	EventType        string
	Status           string
	ReasonCode       string
	PolicyVersion    string
	ComponentVersion string
	CreatedAt        time.Time
}

type PricingRecord struct {
	Provider         string
	Model            string
	PricingVersion   string
	InputTokenPrice  float64
	OutputTokenPrice float64
	Currency         string
	EffectiveFrom    time.Time
	EffectiveUntil   *time.Time
}

type PricingResolver interface {
	Resolve(context.Context, string, string, time.Time) (PricingRecord, error)
}

type UsageAuditStore interface {
	RecordUsage(context.Context, UsageEvent) error
	RecordAudit(context.Context, AuditEvent) error
}

type UsageAuditMaintenanceStore interface {
	UsageAuditStore
	// Cleanup requires the system capability and clamps cutoff to the retention
	// boundary. limit is capped by CleanupBatchSize. Memory limits records scanned
	// per call and advances a cursor; callers must not treat zero removals as
	// proof that all expired records have been visited.
	CleanupUsage(context.Context, security.AccessContext, time.Time, int) (int, error)
	CleanupAudit(context.Context, security.AccessContext, time.Time, int) (int, error)
}
