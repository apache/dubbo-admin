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
	"testing"
	"time"
)

func TestPoliciesWithDefaultsPreserveOverrides(t *testing.T) {
	quota := (QuotaPolicy{MaxSessionBytes: 123}).WithDefaults()
	if quota.MaxSessionBytes != 123 || quota.MaxSessionsPerTenant <= 0 || quota.MaxTurnsPerSession <= 0 || quota.MaxEventsPerTurn <= 0 || quota.MaxTenantBytes <= 0 || quota.MaxInMemoryEntities <= 0 {
		t.Fatalf("quota defaults = %#v", quota)
	}

	lifecycle := (LifecyclePolicy{Retention: 2 * time.Hour}).WithDefaults()
	if lifecycle.Retention != 2*time.Hour || lifecycle.CleanupInterval <= 0 || lifecycle.CleanupBatchSize <= 0 || lifecycle.InteractionLease <= 0 {
		t.Fatalf("lifecycle defaults = %#v", lifecycle)
	}
}

func TestCleanupRetryAtRoundsUpToDatabasePrecision(t *testing.T) {
	base := time.Unix(1000, 123456000)
	for _, extra := range []time.Duration{0, 1, 499, 999} {
		failedAt := base.Add(extra)
		got := CleanupRetryAt(failedAt, 1)
		if diff := got.Sub(failedAt.Add(derivedArtifactRetryBase)); diff < 0 || diff >= time.Microsecond || got.Nanosecond()%1000 != 0 {
			t.Errorf("retry time for %v = %v", failedAt, got)
		}
	}
}
