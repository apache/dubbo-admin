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

package rag

import (
	"context"
	"fmt"

	"dubbo-admin-ai/component/rag/indexers"

	"github.com/cloudwego/eino/components/indexer"
	"github.com/cloudwego/eino/schema"
)

// Ingest validates complete source documents before splitting, then uses Index
// to validate every derived chunk before it reaches a backend. batchSize <= 0
// indexes all chunks in one batch. Returned IDs include completed batches when
// a later batch fails.
func (r *RAG) Ingest(ctx context.Context, namespace string, docs []*schema.Document, batchSize int, opts ...indexer.Option) ([]string, error) {
	if r == nil {
		return nil, fmt.Errorf("rag is nil")
	}
	prepared, err := indexers.PrepareDocuments(docs)
	if err != nil {
		return nil, fmt.Errorf("failed to validate source documents: %w", err)
	}
	chunks, err := r.Split(ctx, prepared.Documents())
	if err != nil {
		return nil, fmt.Errorf("failed to split documents: %w", err)
	}
	if batchSize <= 0 {
		batchSize = len(chunks)
	}
	var ids []string
	for start := 0; start < len(chunks); start += batchSize {
		end := start + batchSize
		if end > len(chunks) {
			end = len(chunks)
		}
		batchIDs, err := r.Index(ctx, namespace, chunks[start:end], opts...)
		ids = append(ids, batchIDs...)
		if err != nil {
			return ids, fmt.Errorf("failed to index documents batch %d-%d: %w", start, end, err)
		}
	}
	return ids, nil
}
