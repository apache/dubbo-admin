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

package store_test

import (
	"context"
	"dubbo-admin-ai/store"
	memorystore "dubbo-admin-ai/store/memory"
	"dubbo-admin-ai/testutils"
	"errors"
	"testing"
	"time"
)

func TestMemoryCanonicalIdentityAndQuota(t *testing.T) {
	a := testutils.TestAccess()
	ctx := context.Background()
	quota := store.DefaultQuotaPolicy()
	quota.ExplicitMemory = store.MemoryPolicy{MaxRecords: 2}
	s := memorystore.NewMemoryStoreWithPolicy(quota)
	w := store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "task_context", FactKey: "project.background", Value: "project context", Applicability: store.MatchContext{ProjectRef: " project-a "}}
	r, err := s.SaveMemory(ctx, a, w)
	if err != nil {
		t.Fatal(err)
	}
	w.Applicability.ProjectRef = "project-a"
	duplicate, err := s.SaveMemory(ctx, a, w)
	if err != nil || duplicate.ID != r.ID || duplicate.CanonicalKey != r.CanonicalKey {
		t.Fatal("normalization changed identity", duplicate, err)
	}
	w.Applicability.ProjectRef = "project-b"
	second, err := s.SaveMemory(ctx, a, w)
	if err != nil {
		t.Fatal(err)
	}
	w.ID = r.ID
	w.ExpectedVersion = r.Version
	w.Value = "try to overwrite B"
	if _, err := s.SaveMemory(ctx, a, w); !errors.Is(err, store.ErrMemoryConflict) {
		t.Fatal("identity conflict overwrote another record", err)
	}
	w.ID = ""
	w.ExpectedVersion = 0
	w.Applicability.ProjectRef = "project-c"
	if _, err := s.SaveMemory(ctx, a, w); !errors.Is(err, store.ErrResourceExhausted) {
		t.Fatal("record quota bypass", err)
	}
	page, err := s.ListMemories(ctx, a, "", 32)
	if err != nil || len(page.Records) != 2 {
		t.Fatal("failed write changed state", page, err)
	}
	for _, record := range page.Records {
		if record.ID == second.ID && record.Value != "project context" {
			t.Fatal("conflicting target overwritten")
		}
	}
	// Returned snapshots, including expiry pointers, must not alias the store.
	if err := s.DeleteMemory(ctx, a, second.ID, store.MemoryMutation{Generation: 1, StateVersion: 1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	w.ExpiresAt = &expires
	r, err = s.SaveMemory(ctx, a, w)
	if err != nil {
		t.Fatal(err)
	}
	*r.ExpiresAt = time.Now().Add(-time.Hour)
	items, _, err := s.RecallMemories(ctx, a, store.MatchContext{ProjectRef: "project-c"}, 16, 16384)
	if err != nil || len(items) != 1 {
		t.Fatal("returned pointer mutated storage", items, err)
	}
}

func TestExpiredMemoryRemainsDeletableWhenItConsumesQuota(t *testing.T) {
	a := testutils.TestAccess()
	quota := store.DefaultQuotaPolicy()
	quota.ExplicitMemory = store.MemoryPolicy{MaxRecords: 1}
	s := memorystore.NewMemoryStoreWithPolicy(quota)
	ctx := context.Background()
	settings, err := s.GetMemorySettings(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(3 * time.Second)
	w := memoryWriteForTest(settings)
	w.ExpiresAt = &expires
	first, err := s.SaveMemory(ctx, a, w)
	if err != nil {
		t.Fatal(err)
	}
	live, _, err := s.RecallMemories(ctx, a, store.MatchContext{}, 32, 16384)
	if err != nil || len(live) != 1 {
		t.Fatalf("record must be live after setup: %#v, %v", live, err)
	}
	testutils.WaitFor(t, 10*time.Second, "quota-consuming memory expiry", func() bool {
		items, _, err := s.RecallMemories(ctx, a, store.MatchContext{}, 32, 16384)
		if err != nil {
			t.Fatal(err)
		}
		return !time.Now().Before(expires) && len(items) == 0
	})
	page, err := s.ListMemories(ctx, a, "", 32)
	if err != nil || len(page.Records) != 1 {
		t.Fatalf("expired record missing from list: %#v, %v", page, err)
	}
	w.FactKey = "response.style"
	w.Value = "brief"
	nextExpiry := time.Now().Add(time.Hour)
	w.ExpiresAt = &nextExpiry
	if _, err := s.SaveMemory(ctx, a, w); !errors.Is(err, store.ErrResourceExhausted) {
		t.Fatalf("expired record did not consume quota: %v", err)
	}
	if err := s.DeleteMemory(ctx, a, first.ID, store.MemoryMutation{Generation: settings.Generation, StateVersion: settings.StateVersion, Version: first.Version}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveMemory(ctx, a, w); err != nil {
		t.Fatalf("quota not released after deleting expired record: %v", err)
	}
}

func TestExpiredMemoryCanBeListedDeletedAndReplaced(t *testing.T) {
	a := testutils.TestAccess()
	now := time.Now()
	newLedger := func(t *testing.T) (store.MemoryLedger, store.MemoryWrite, store.ExplicitMemory, time.Time) {
		t.Helper()
		expiresAt := now.Add(time.Minute)
		w := store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.language", Value: "Chinese", ExpiresAt: &expiresAt}
		ledger := store.NewMemoryLedger()
		r, err := ledger.Save(a, w, store.MemoryPolicy{MaxRecords: 1}, now)
		if err != nil {
			t.Fatal(err)
		}
		return ledger, w, *r, now.Add(2 * time.Minute)
	}
	t.Run("list and delete", func(t *testing.T) {
		ledger, _, r, expiredAt := newLedger(t)
		page, err := store.MemoryList(ledger, "", 32, expiredAt, func(string) bool { return true })
		if err != nil || len(page.Records) != 1 || page.Records[0].Status != "expired" {
			t.Fatalf("expired record not manageable: %+v, %v", page, err)
		}
		if ledger.Records[0].Status != "confirmed" {
			t.Fatal("list projection changed canonical status")
		}
		recalled, err := store.MemoryRecall(ledger, store.MatchContext{}, 32, 16384, expiredAt, func(string) bool { return true })
		if err != nil || len(recalled) != 0 {
			t.Fatal("expired record recalled", recalled, err)
		}
		if err := ledger.Delete(r.ID, store.MemoryMutation{Generation: 1, StateVersion: 1, Version: r.Version}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("replace at record quota", func(t *testing.T) {
		ledger, w, r, expiredAt := newLedger(t)
		w.Value = "English"
		w.ExpiresAt = nil
		replaced, err := ledger.Save(a, w, store.MemoryPolicy{MaxRecords: 1}, expiredAt)
		if err != nil {
			t.Fatal(err)
		}
		if replaced.ID != r.ID || replaced.Version != r.Version+1 || len(ledger.Records) != 1 || !store.MemoryLive(ledger, *replaced, expiredAt) {
			t.Fatalf("expired replacement = %+v, ledger = %+v", replaced, ledger)
		}
	})
}

func memoryWriteForTest(settings store.MemorySettings) store.MemoryWrite {
	return store.MemoryWrite{Generation: settings.Generation, StateVersion: settings.StateVersion, ScopeType: "user", MemoryType: "preference", FactKey: "response.language", Value: "Chinese"}
}
