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
	comp "dubbo-admin-ai/component/context"
	"dubbo-admin-ai/store"
	"fmt"
)

type MemoryConfig struct {
	Enabled   bool `json:"enabled" yaml:"enabled"`
	MaxItems  int  `json:"max_items" yaml:"max_items"`
	MaxBytes  int  `json:"max_bytes" yaml:"max_bytes"`
	MaxTokens int  `json:"max_tokens" yaml:"max_tokens"`
}

func (c *MemoryConfig) Defaults() {
	if c.MaxItems == 0 {
		c.MaxItems = 16
	}
	if c.MaxBytes == 0 {
		c.MaxBytes = 16384
	}
	if c.MaxTokens == 0 {
		c.MaxTokens = 4096
	}
}
func (c MemoryConfig) Validate() error {
	c.Defaults()
	if c.MaxItems < 1 || c.MaxItems > 128 || c.MaxBytes < 256 || c.MaxBytes > 2<<20 || c.MaxTokens < 64 || c.MaxTokens > 32768 {
		return fmt.Errorf("invalid explicit_memory limits")
	}
	return nil
}

func (ra *ReActAgent) initMemory(spec *AgentSpec) error {
	backend, ok := ra.messageStore.(store.ExplicitMemoryStore)
	if !ok {
		if spec.ExplicitMemory.Enabled {
			return fmt.Errorf("store does not support explicit Memory")
		}
		return nil
	}
	ra.memoryStore = backend
	cfg := spec.ExplicitMemory
	cfg.Defaults()
	return ra.compiler.Register(comp.MemorySource{Store: backend, MaxItems: cfg.MaxItems, MaxBytes: cfg.MaxBytes}, comp.SourcePolicy{Scope: "user", Order: 4, MaxTokens: cfg.MaxTokens, OptionalFailure: true, Kinds: []string{"evidence"}})
}
func (ra *ReActAgent) filterMemoryHistory(ctx context.Context, state *interactionState, id string) ([]store.TurnContext, error) {
	turns := append([]store.TurnContext(nil), state.turns...)
	if ra.memoryStore == nil {
		return turns, nil
	}
	groups := make([][]store.MemoryDependency, 0, len(turns))
	turnGroups := make([]int, len(turns))
	batchGroups := make([][]int, len(turns))
	for i := range turns {
		turnGroups[i] = len(groups)
		groups = append(groups, turns[i].Dependencies)
		batchGroups[i] = make([]int, len(turns[i].Batches))
		for j := range turns[i].Batches {
			batchGroups[i][j] = len(groups)
			groups = append(groups, turns[i].Batches[j].Dependencies)
		}
	}
	valid, err := ra.memoryStore.ValidateMemoryDependencyGroups(ctx, state.access, id, groups)
	if err != nil {
		return nil, err
	}
	for i := range turns {
		if !valid[turnGroups[i]] {
			turns[i] = store.FilterDependentTurn(turns[i])
			continue
		}
		kept := make([]store.ToolBatch, 0, len(turns[i].Batches))
		for j, batch := range turns[i].Batches {
			if valid[batchGroups[i][j]] {
				kept = append(kept, batch)
			}
		}
		turns[i].Batches = kept
	}
	return turns, nil
}

// filterMemoryRecovery removes recovered tool batches whose Memory provenance
// is no longer valid. Recovery is an ephemeral view just like history, so this
// must be repeated whenever a compile is retried after concurrent invalidation.
func (ra *ReActAgent) filterMemoryRecovery(ctx context.Context, state *interactionState, id string, recovery store.ToolRecovery) (store.ToolRecovery, error) {
	if ra.memoryStore == nil {
		return recovery, nil
	}
	kept := make([]store.ToolBatch, 0, len(recovery.Batches))
	groups := make([][]store.MemoryDependency, len(recovery.Batches))
	for i := range recovery.Batches {
		groups[i] = recovery.Batches[i].Dependencies
	}
	valid, err := ra.memoryStore.ValidateMemoryDependencyGroups(ctx, state.access, id, groups)
	if err != nil {
		return store.ToolRecovery{}, err
	}
	for i, batch := range recovery.Batches {
		if !valid[i] {
			recovery.Omitted = true
			continue
		}
		kept = append(kept, batch)
	}
	recovery.Batches = kept
	return recovery, nil
}
