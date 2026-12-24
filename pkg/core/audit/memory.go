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
	"sort"
	"sync"
	"time"
)

type memoryRepository struct {
	mu         sync.RWMutex
	entries    []AuditEvent
	head, size int
}

func NewMemoryRepository(capacity int) Repository {
	return &memoryRepository{entries: make([]AuditEvent, max(1, capacity))}
}

func (m *memoryRepository) Append(_ context.Context, e AuditEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[(m.head+m.size)%len(m.entries)] = e
	if m.size < len(m.entries) {
		m.size++
	} else {
		m.head = (m.head + 1) % len(m.entries)
	}
	return nil
}

func (m *memoryRepository) Get(_ context.Context, id string) (*AuditEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := range m.size {
		e := m.entries[(m.head+i)%len(m.entries)]
		if e.ID == id {
			return &e, nil
		}
	}
	return nil, ErrNotFound
}

func (q AuditQuery) matches(e AuditEvent) bool {
	return (q.Actor == "" || e.Actor == q.Actor) &&
		(q.Module == "" || e.Module == q.Module) &&
		(q.Action == "" || e.Action == q.Action) &&
		(q.Mesh == "" || e.Mesh == q.Mesh) &&
		(q.ResourceKind == "" || e.ResourceKind == q.ResourceKind) &&
		(q.ResourceName == "" || e.ResourceName == q.ResourceName) &&
		(q.Status == "" || e.Status == q.Status) &&
		(q.StartTime == nil || !e.OccurredAt.Before(*q.StartTime)) &&
		(q.EndTime == nil || e.OccurredAt.Before(*q.EndTime))
}

func (m *memoryRepository) List(_ context.Context, q AuditQuery) (*AuditPage, error) {
	if !q.Valid() {
		return nil, ErrInvalid
	}
	m.mu.RLock()
	rows := make([]AuditEvent, 0, m.size)
	for i := range m.size {
		e := m.entries[(m.head+i)%len(m.entries)]
		if q.matches(e) {
			e.BeforeSnapshot, e.AfterSnapshot, e.ErrorMessage, e.ClientIP, e.RequestID = "", "", "", "", ""
			rows = append(rows, e)
		}
	}
	m.mu.RUnlock()
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].OccurredAt.Equal(rows[j].OccurredAt) {
			return rows[i].ID > rows[j].ID
		}
		return rows[i].OccurredAt.After(rows[j].OccurredAt)
	})
	start := min(q.PageOffset, len(rows))
	return &AuditPage{Total: int64(len(rows)), PageOffset: q.PageOffset, PageSize: q.PageSize, List: rows[start:min(start+q.PageSize, len(rows))]}, nil
}

// Compact in FIFO order. Timestamps can arrive out of order from concurrent requests.
func (m *memoryRepository) DeleteBefore(_ context.Context, before time.Time, batch int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for i := range m.size {
		pos := (m.head + i) % len(m.entries)
		if removed < batch && m.entries[pos].OccurredAt.Before(before) {
			removed++
		} else if removed > 0 {
			m.entries[(m.head+i-removed)%len(m.entries)] = m.entries[pos]
		}
		if removed > 0 {
			m.entries[pos] = AuditEvent{}
		}
	}
	m.size -= removed
	return removed, nil
}

func (m *memoryRepository) TrimTo(_ context.Context, limit int64, batch int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := min(batch, max(0, m.size-int(limit)))
	for range n {
		m.entries[m.head] = AuditEvent{}
		m.head = (m.head + 1) % len(m.entries)
	}
	m.size -= n
	return n, nil
}
