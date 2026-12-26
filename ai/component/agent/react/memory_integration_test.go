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
package react

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dubbo-admin-ai/component/models"
	toolengine "dubbo-admin-ai/component/tools/engine"
	"dubbo-admin-ai/schema"
	"dubbo-admin-ai/security"
	"dubbo-admin-ai/store"
	gormstore "dubbo-admin-ai/store/gorm"
	"dubbo-admin-ai/testutils"
	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMemoryProviderRequestsAndTransitiveHistoryInvalidation(t *testing.T) {
	for _, kind := range []string{"memory", "gorm"} {
		t.Run(kind, func(t *testing.T) {
			provider := &providerFixture{first: `{"role":"assistant","content":"answer contains obsolete-memory-codeword"}`}
			unused, mem, spec, g, _ := compilerAgentFixture(t, provider)
			unused.Stop()
			var backend store.BackendStore = mem
			if kind == "gorm" {
				db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "memory.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
				if err != nil {
					t.Fatal(err)
				}
				sqlDB, _ := db.DB()
				sqlDB.SetMaxOpenConns(1)
				persistent, err := gormstore.NewGormStore(db, 20)
				if err != nil {
					t.Fatal(err)
				}
				if err = persistent.Migrate(context.Background()); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = persistent.Close() })
				backend = persistent
				createAgentSession(t, backend, "compiled")
			}
			memory := backend.(store.ExplicitMemoryStore)
			a := testutils.TestAccess()
			ctx := testutils.ContextWithTestAccess(context.Background())
			r, err := memory.SaveMemory(ctx, a, store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.style", Value: "obsolete-memory-codeword"})
			if err != nil {
				t.Fatal(err)
			}
			spec.ExplicitMemory.Enabled = true
			ra, err := NewReActAgentWithStore(g, backend, spec, newToolTimeoutResolver(5, nil), nil, nil, models.ResolvedCompat{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(ra.Stop)
			runCompiledInteraction(t, ra, backend, "first")
			provider.mu.Lock()
			first, _ := json.Marshal(provider.requests[0])
			provider.mu.Unlock()
			if !strings.Contains(string(first), "obsolete-memory-codeword") {
				t.Fatal("Memory absent at Provider", string(first))
			}
			// The second answer inherits Memory only through the first answer.
			ra.compilerSpec.ExplicitMemory.Enabled = false
			second := runCompiledInteraction(t, ra, backend, "second")
			active, err := backend.BeginTurn(ctx, a, "compiled")
			if err != nil {
				t.Fatal(err)
			}
			turns, err := backend.(store.CompilationStore).ContextTurns(ctx, a, "compiled", active, 10, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, turn := range turns {
				if turn.ID == second {
					found = len(turn.Dependencies) == 1
				}
			}
			if !found {
				t.Fatal("transitive history dependency lost", turns)
			}
			if err := backend.AbortTurnForTurn(ctx, a, "compiled", active); err != nil {
				t.Fatal(err)
			}
			if err := memory.DeleteMemory(ctx, a, r.ID, store.MemoryMutation{Generation: 1, StateVersion: 1, Version: 1}); err != nil {
				t.Fatal(err)
			}
			runCompiledInteraction(t, ra, backend, "after-delete")
			provider.mu.Lock()
			last, _ := json.Marshal(provider.requests[len(provider.requests)-1])
			provider.mu.Unlock()
			if strings.Contains(string(last), "obsolete-memory-codeword") || strings.Contains(string(last), "final answer") {
				t.Fatal("stale direct/transitive answer leaked", string(last))
			}
			original, err := backend.AllMemory(ctx, a, "compiled")
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(original)
			if !strings.Contains(string(data), "obsolete-memory-codeword") {
				t.Fatal("canonical history changed")
			}
			// Independent new Session injection uses the same current-user store.
			_, err = memory.SaveMemory(ctx, a, store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.language", Value: "fresh-cross-session-value"})
			if err != nil {
				t.Fatal(err)
			}
			createAgentSession(t, backend, "fresh-session")
			ra.compilerSpec.ExplicitMemory.Enabled = true
			channels := ra.Interact(ctx, &schema.UserInput{Content: "hello"}, "fresh-session")
			deadline := time.After(5 * time.Second)
			done := false
			for !done {
				select {
				case err := <-channels.ErrorChan:
					if err != nil {
						t.Fatal(err)
					}
				case <-channels.UserRespChan:
				case <-channels.Done():
					done = true
				case <-deadline:
					t.Fatal("new Session stalled")
				}
			}
			provider.mu.Lock()
			last, _ = json.Marshal(provider.requests[len(provider.requests)-1])
			provider.mu.Unlock()
			if !strings.Contains(string(last), "fresh-cross-session-value") {
				t.Fatal("cross-session injection missing", string(last))
			}
		})
	}
}

func TestMemoryRecoveryFilteringAfterConcurrentInvalidation(t *testing.T) {
	provider := &providerFixture{}
	unused, mem, _, _, _ := compilerAgentFixture(t, provider)
	unused.Stop()
	a := testutils.TestAccess()
	ctx := testutils.ContextWithTestAccess(context.Background())
	r, err := mem.SaveMemory(ctx, a, store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.style", Value: "recovered-value"})
	if err != nil {
		t.Fatal(err)
	}
	ra := unused
	ra.memoryStore = mem
	state := &interactionState{access: a}
	recovery := store.ToolRecovery{Batches: []store.ToolBatch{{ID: "recovered", Dependencies: []store.MemoryDependency{{ID: r.ID, Version: r.Version, Generation: 1, StateVersion: 1}}}}}
	kept, err := ra.filterMemoryRecovery(ctx, state, "compiled", recovery)
	if err != nil || len(kept.Batches) != 1 {
		t.Fatalf("valid recovery batch was filtered: %+v %v", kept, err)
	}
	if err := mem.DeleteMemory(ctx, a, r.ID, store.MemoryMutation{Generation: 1, StateVersion: 1, Version: r.Version}); err != nil {
		t.Fatal(err)
	}
	filtered, err := ra.filterMemoryRecovery(ctx, state, "compiled", kept)
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.Batches) != 0 || !filtered.Omitted {
		t.Fatalf("invalid recovery batch was retained after Memory deletion: %+v", filtered)
	}
}

func TestCompileReselectsAfterDeterministicMemoryInvalidation(t *testing.T) {
	for _, previousIteration := range []bool{false, true} {
		name := "selection"
		if previousIteration {
			name = "previous iteration"
		}
		t.Run(name, func(t *testing.T) {
			ra, mem, _, _, _ := compilerAgentFixture(t, &providerFixture{})
			a := testutils.TestAccess()
			ctx := testutils.ContextWithTestAccess(context.Background())
			r, err := mem.SaveMemory(ctx, a, store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.style", Value: "invalidated-selection-value"})
			if err != nil {
				t.Fatal(err)
			}
			ra.compilerSpec.ExplicitMemory.Enabled = true
			ctx, state, err := ra.newInteraction(ctx, &schema.UserInput{Content: "current"}, "compiled")
			if err != nil {
				t.Fatal(err)
			}
			dependency := store.MemoryDependency{ID: r.ID, Version: r.Version, Generation: 1, StateVersion: 1}
			if previousIteration {
				state.usedMemory = []store.MemoryDependency{dependency}
			}
			invalidating := &invalidatingMemoryStore{ExplicitMemoryStore: mem, record: *r, invalidateAt: 1}
			ra.memoryStore = invalidating
			compiled, err := ra.compile(ctx, state, &interactionTrace{Session: "compiled", InteractionID: "interaction"}, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(compiled.Dependencies) != 0 || len(state.usedMemory) != 0 || strings.Contains(stringMustJSON(compiled.Messages), "invalidated-selection-value") {
				t.Fatalf("stale Memory survived reselection: %+v", compiled)
			}
			if invalidating.calls < 2 || !strings.Contains(strings.Join(compiled.Report.DegradationReasons, ","), "MEMORY_VERSION_CHANGED") {
				t.Fatalf("bounded reselection not observed: calls=%d report=%+v", invalidating.calls, compiled.Report)
			}
		})
	}
}

func TestCompileReselectsUpdatedMemoryAfterDeterministicInvalidation(t *testing.T) {
	const updatedValue = "updated-memory-value"
	ra, mem, _, _, _ := compilerAgentFixture(t, &providerFixture{})
	a := testutils.TestAccess()
	ctx := testutils.ContextWithTestAccess(context.Background())
	r, err := mem.SaveMemory(ctx, a, store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.style", Value: "original-memory-value"})
	if err != nil {
		t.Fatal(err)
	}
	ra.compilerSpec.ExplicitMemory.Enabled = true
	ctx, state, err := ra.newInteraction(ctx, &schema.UserInput{Content: "current"}, "compiled")
	if err != nil {
		t.Fatal(err)
	}
	updating := &updatingMemoryStore{ExplicitMemoryStore: mem, record: *r, value: updatedValue}
	ra.memoryStore = updating
	compiled, err := ra.compile(ctx, state, &interactionTrace{Session: "compiled", InteractionID: "interaction"}, false)
	if err != nil {
		t.Fatal(err)
	}
	messages := stringMustJSON(compiled.Messages)
	if !strings.Contains(messages, updatedValue) || strings.Contains(messages, "original-memory-value") {
		t.Fatalf("updated Memory was not reselected: %+v", compiled)
	}
	if len(compiled.Dependencies) != 1 || compiled.Dependencies[0].Version != 2 {
		t.Fatalf("updated dependencies = %+v, want version 2", compiled.Dependencies)
	}
	if updating.calls < 2 || !strings.Contains(strings.Join(compiled.Report.DegradationReasons, ","), "MEMORY_VERSION_CHANGED") {
		t.Fatalf("update reselection not observed: calls=%d report=%+v", updating.calls, compiled.Report)
	}
}

func TestRunIterationFiltersInvalidatedActiveToolBatch(t *testing.T) {
	const value = "invalidated-turn-memory-value"
	provider := &providerFixture{first: `{"role":"assistant","tool_calls":[{"id":"memory-derived-call","type":"function","function":{"name":"lookup","arguments":"{\"name\":\"invalidated-turn-memory-value\"}"}}]}`}
	ra, mem, _, _, _ := compilerAgentFixture(t, provider)
	a := testutils.TestAccess()
	ctx := testutils.ContextWithTestAccess(context.Background())
	r, err := mem.SaveMemory(ctx, a, store.MemoryWrite{Generation: 1, StateVersion: 1, ScopeType: "user", MemoryType: "preference", FactKey: "response.style", Value: value})
	if err != nil {
		t.Fatal(err)
	}
	ra.compilerSpec.ExplicitMemory.Enabled = true
	invalidating := &invalidatingMemoryStore{ExplicitMemoryStore: mem, record: *r, invalidateAt: 5}
	ra.memoryStore = invalidating
	turn := runCompiledInteraction(t, ra, mem, "active-batch-invalidation")
	provider.mu.Lock()
	requests := append([]map[string]any(nil), provider.requests...)
	provider.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(requests))
	}
	first, _ := json.Marshal(requests[0])
	second, _ := json.Marshal(requests[1])
	if !strings.Contains(string(first), value) {
		t.Fatal("fixture did not select Memory before invalidation")
	}
	if strings.Contains(string(second), value) {
		t.Fatalf("invalidated active tool evidence reached Provider: %s", second)
	}
	if invalidating.calls < 7 {
		t.Fatalf("runIteration revalidation branch not exercised: calls=%d", invalidating.calls)
	}
	batches, err := mem.ToolBatches(context.Background(), a, "compiled", turn, 16)
	if err != nil || len(batches) != 1 || len(batches[0].Dependencies) != 1 || !strings.Contains(string(batches[0].Calls[0].Output), value) {
		t.Fatalf("canonical tool batch was rewritten: %+v, %v", batches, err)
	}
}

type invalidatingMemoryStore struct {
	store.ExplicitMemoryStore
	record       store.ExplicitMemory
	invalidateAt int
	calls        int
}

func (s *invalidatingMemoryStore) ValidateMemoryDependencies(ctx context.Context, a security.AccessContext, id string, deps []store.MemoryDependency) error {
	s.calls++
	if s.calls == s.invalidateAt {
		if err := s.DeleteMemory(ctx, a, s.record.ID, store.MemoryMutation{Generation: s.record.Generation, StateVersion: 1, Version: s.record.Version}); err != nil {
			return err
		}
		return store.ErrMemoryDependency
	}
	return s.ExplicitMemoryStore.ValidateMemoryDependencies(ctx, a, id, deps)
}

type updatingMemoryStore struct {
	store.ExplicitMemoryStore
	record store.ExplicitMemory
	value  string
	calls  int
}

func (s *updatingMemoryStore) ValidateMemoryDependencies(ctx context.Context, a security.AccessContext, id string, deps []store.MemoryDependency) error {
	s.calls++
	if s.calls == 1 {
		updated, err := s.SaveMemory(ctx, a, store.MemoryWrite{ID: s.record.ID, ExpectedVersion: s.record.Version, Generation: s.record.Generation, StateVersion: 1, ScopeType: "user", MemoryType: s.record.MemoryType, FactKey: s.record.FactKey, Value: s.value, Applicability: s.record.Applicability, SourceSessionID: s.record.SourceSessionID, ExpiresAt: s.record.ExpiresAt})
		if err != nil {
			return err
		}
		s.record = *updated
		return store.ErrMemoryDependency
	}
	return s.ExplicitMemoryStore.ValidateMemoryDependencies(ctx, a, id, deps)
}

func TestLegacyHistoryToolAvailabilityFollowsMemoryMode(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		enabled bool
		minimal bool
		kept    bool
	}{{"default off", false, false, true}, {"enabled", true, false, false}, {"minimal", true, true, true}} {
		t.Run(scenario.name, func(t *testing.T) {
			unused, backend, spec, g, _ := compilerAgentFixture(t, &providerFixture{})
			unused.Stop()
			spec.ExplicitMemory.Enabled = scenario.enabled
			if scenario.minimal {
				spec.ContextCompilerMode = "minimal"
			}
			legacy := genkit.DefineTool(g, toolengine.GetAllMemoryTool, "Legacy history", func(ctx *ai.ToolContext, input struct{}) (string, error) { return "[]", nil })
			ra, err := NewReActAgentWithStore(g, backend, spec, newToolTimeoutResolver(5, nil), nil, []ai.ToolRef{legacy}, models.ResolvedCompat{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, state, err := ra.newInteraction(testutils.ContextWithTestAccess(context.Background()), &schema.UserInput{Content: "current"}, "compiled")
			if err != nil {
				t.Fatal(err)
			}
			compiled, err := ra.compile(ctx, state, &interactionTrace{Session: "compiled", InteractionID: "interaction"}, false)
			if err != nil {
				t.Fatal(err)
			}
			if kept := len(compiled.Tools) == 1; kept != scenario.kept {
				t.Fatalf("legacy tool kept = %t, want %t: %+v", kept, scenario.kept, compiled.Tools)
			}
		})
	}
}
