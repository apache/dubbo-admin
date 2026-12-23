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

package auth

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

var (
	ErrStorage     = errors.New("authentication storage unavailable")
	ErrSessionFull = errors.New("session store is full")
	errDuplicate   = errors.New("duplicate authentication identifier")
)

type OAuthTransaction struct {
	ProviderID   string
	State        string
	CodeVerifier string
	Nonce        string
}

type OAuthTransactionStore interface {
	Put(context.Context, OAuthTransaction) error
	Consume(ctx context.Context, providerID, state string) (OAuthTransaction, error)
	DeleteExpired(context.Context, int) (int64, error)
}

type ServerSessionStore interface {
	// Replace creates a fresh session. A supplied predecessor must still be active.
	Replace(ctx context.Context, previous, id string, principal Principal) error
	Get(context.Context, string) (Principal, error)
	Revoke(context.Context, string) error
	DeleteExpired(context.Context, int) (int64, error)
}

const maxPrincipalBytes = 32 << 10

func encodePrincipal(p Principal) ([]byte, error) {
	if p.Subject == "" {
		return nil, ErrNoPrincipal
	}
	if p.Groups == nil {
		p.Groups = []string{}
	}
	if p.Roles == nil {
		p.Roles = []string{}
	}
	data, err := json.Marshal(p)
	if err != nil || len(data) > maxPrincipalBytes {
		return nil, ErrStorage
	}
	return data, nil
}

func decodePrincipal(data []byte) (Principal, error) {
	var p Principal
	if json.Unmarshal(data, &p) != nil || p.Subject == "" {
		return Principal{}, ErrStorage
	}
	return p, nil
}

// All entries in a queue have the same lifetime. Remove them in insertion order.
type entry[T any] struct {
	key       string
	value     T
	expiresAt time.Time
}

type memoryStore[T any] struct {
	mu          sync.Mutex
	ttl         time.Duration
	capacity    int
	now         func() time.Time
	items       map[string]*list.Element
	expiryQueue list.List
}

func newMemoryStore[T any](ttl time.Duration, capacity int) *memoryStore[T] {
	return &memoryStore[T]{ttl: ttl, capacity: capacity, now: time.Now, items: make(map[string]*list.Element)}
}

func (s *memoryStore[T]) remove(e *list.Element) {
	delete(s.items, e.Value.(entry[T]).key)
	s.expiryQueue.Remove(e)
}

func (s *memoryStore[T]) purge(now time.Time, limit int) int64 {
	n := 0
	for n < limit {
		first := s.expiryQueue.Front()
		if first == nil || first.Value.(entry[T]).expiresAt.After(now) {
			break
		}
		s.remove(first)
		n++
	}
	return int64(n)
}

func (s *memoryStore[T]) DeleteExpired(ctx context.Context, limit int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return 0, ErrStorage
	}
	return s.purge(s.now(), limit), nil
}

func (s *memoryStore[T]) insert(ctx context.Context, previous, key string, v T, full error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return ErrStorage
	}
	now := s.now()
	s.purge(now, s.capacity)
	if s.items[key] != nil {
		return errDuplicate
	}
	if previous != "" {
		old := s.items[previous]
		if old == nil {
			return ErrNoPrincipal
		}
		s.remove(old)
	}
	if len(s.items) >= s.capacity {
		return full
	}
	s.items[key] = s.expiryQueue.PushBack(entry[T]{key, v, now.Add(s.ttl)})
	return nil
}

type memoryTransactions struct{ *memoryStore[OAuthTransaction] }

func newOAuthTransactionStore(ttl time.Duration, capacity int) *memoryTransactions {
	return &memoryTransactions{newMemoryStore[OAuthTransaction](ttl, capacity)}
}

func (s *memoryTransactions) Put(ctx context.Context, t OAuthTransaction) error {
	return s.insert(ctx, "", t.State, t, ErrTransactionStoreFull)
}

func (s *memoryTransactions) Consume(ctx context.Context, provider, state string) (OAuthTransaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return OAuthTransaction{}, ErrStorage
	}
	e := s.items[state]
	if e == nil {
		return OAuthTransaction{}, ErrTransactionGone
	}
	item := e.Value.(entry[OAuthTransaction])
	if item.value.ProviderID != provider {
		return OAuthTransaction{}, ErrProviderMismatch
	}
	s.remove(e)
	if !item.expiresAt.After(s.now()) {
		return OAuthTransaction{}, ErrTransactionGone
	}
	return item.value, nil
}

type memorySessions struct{ *memoryStore[[]byte] }

func (s *memorySessions) Replace(ctx context.Context, previous, id string, p Principal) error {
	raw, err := encodePrincipal(p)
	if err != nil {
		return err
	}
	return s.insert(ctx, previous, id, raw, ErrSessionFull)
}

func (s *memorySessions) Get(ctx context.Context, id string) (Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return Principal{}, ErrStorage
	}
	e := s.items[id]
	if e == nil {
		return Principal{}, ErrNoPrincipal
	}
	item := e.Value.(entry[[]byte])
	if !item.expiresAt.After(s.now()) {
		return Principal{}, ErrNoPrincipal
	}
	return decodePrincipal(item.value)
}

func (s *memorySessions) Revoke(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return ErrStorage
	}
	if e := s.items[id]; e != nil {
		s.remove(e)
	}
	return nil
}
