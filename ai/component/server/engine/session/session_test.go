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

package session

import (
	"context"
	"errors"
	"testing"

	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
	memorystore "dubbo-admin-ai/store/memory"
	"dubbo-admin-ai/testutils"

	"github.com/firebase/genkit/go/ai"
)

func TestManagerUsesSharedStore(t *testing.T) {
	ctx := context.Background()
	access := testutils.TestAccess()
	backingStore := memorystore.NewMemoryStore()
	manager := NewManager(backingStore, backingStore)
	defer manager.Close()

	created, err := manager.CreateSession(ctx, access)
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if err := backingStore.AddHistory(ctx, access, created.ID, ai.NewUserMessage(ai.NewTextPart("hello"))); err != nil {
		t.Fatalf("AddHistory() error = %v", err)
	}

	if err := manager.TouchSession(ctx, access, created.ID); err != nil {
		t.Fatalf("TouchSession() error = %v", err)
	}
	if _, err := manager.GetSession(ctx, access, created.ID); err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}

	if err := manager.DeleteSession(ctx, access, created.ID); err != nil {
		t.Fatalf("DeleteSession() error = %v", err)
	}
	if _, err := backingStore.Get(ctx, access, created.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("backing Store Get() error = %v, want ErrSessionNotFound", err)
	}
	if _, err := backingStore.AllMemory(ctx, access, created.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("backing Store AllMemory() error = %v, want ErrSessionNotFound", err)
	}
}

func TestManagerPinsTemplateInSessionCreation(t *testing.T) {
	s := memorystore.NewMemoryStore()
	manager := NewManager(s, nil)
	defer manager.Close()
	created, err := manager.CreateSession(context.Background(), testutils.TestAccess(), "react@1:content")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.Get(context.Background(), testutils.TestAccess(), created.ID)
	if err != nil || stored.TemplateRef != "react@1:content" {
		t.Fatalf("session template was not created atomically: %+v %v", stored, err)
	}
}

func TestNewManagerWithLifecycleFillsZeroDefaults(t *testing.T) {
	manager := NewManagerWithLifecycle(nil, nil, security.OwnershipPolicy{}, conversationstore.LifecyclePolicy{})
	// cleanupExpiredSessions would panic on time.NewTicker(0) without defaults.
	if manager.lifecycle.CleanupInterval <= 0 {
		t.Fatalf("CleanupInterval = %v, want a positive default", manager.lifecycle.CleanupInterval)
	}
	if manager.lifecycle.CleanupBatchSize <= 0 {
		t.Fatalf("CleanupBatchSize = %d, want a positive default", manager.lifecycle.CleanupBatchSize)
	}
}

func TestCreateSessionOnceScopesKeyAndHonorsDeletion(t *testing.T) {
	backing := memorystore.NewMemoryStore(32)
	m := NewManager(backing, backing)
	defer m.Close()
	ctx := context.Background()
	access := testutils.TestAccess()
	const key = "retry-1"
	first, err := m.CreateSessionOnce(ctx, access, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"owner", "tenant"} {
		other := testutils.TestAccess()
		if field == "owner" {
			other.Subject.UserID = "other"
		} else {
			other.Subject.TenantID = "other"
		}
		second, err := m.CreateSessionOnce(ctx, other, key)
		if err != nil || second.ID == first.ID {
			t.Fatalf("%s scopes not independent: %v", field, err)
		}
	}
	if err := m.DeleteSession(ctx, access, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateSessionOnce(ctx, access, key); err == nil {
		t.Fatal("deleted session reopened")
	}
}
