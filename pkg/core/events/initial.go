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

package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
)

// ErrInvalidData requires a replacement or deletion from the registry.
// Retrying the same payload would prevent the watch from delivering it.
var ErrInvalidData = errors.New("invalid registry data")

// InitialEmitter provides acknowledged delivery for the initial discovery list.
// Live watch events continue to use the best-effort Send path.
type InitialEmitter interface {
	SendInitial(ctx context.Context, event Event) error
}

type initialEvent struct {
	Event
	ctx           context.Context
	done          chan error
	children      []Event
	afterChildren []func() error
}

// WithWriteGuard attaches the active discovery term to an event. Subscribers
// can use it to fence both direct and derived resource writes.
func WithWriteGuard(event Event, guard store.WriteGuard) Event {
	if guard == nil || event == nil {
		return event
	}
	return &guardedEvent{Event: event, guard: guard}
}

type guardedEvent struct {
	Event
	guard store.WriteGuard
}

func WriteGuardFor(event Event) store.WriteGuard {
	switch e := event.(type) {
	case *initialEvent:
		return WriteGuardFor(e.Event)
	case *guardedEvent:
		return e.guard
	default:
		return nil
	}
}

// IsInitial reports whether the event participates in acknowledged discovery sync.
func IsInitial(event Event) bool {
	_, ok := event.(*initialEvent)
	return ok
}

// DerivedEmitter keeps events produced by a subscriber in the same initial
// sync. The caller drains them after the parent returns, outside the worker.
func DerivedEmitter(parent Event, fallback Emitter) Emitter {
	if initial, ok := parent.(*initialEvent); ok {
		return initial
	}
	if guard := WriteGuardFor(parent); guard != nil {
		return guardedEmitter{fallback: fallback, guard: guard}
	}
	return fallback
}

type guardedEmitter struct {
	fallback Emitter
	guard    store.WriteGuard
}

func (e guardedEmitter) Send(event Event) { e.fallback.Send(WithWriteGuard(event, e.guard)) }

func (e *initialEvent) Send(child Event) {
	e.children = append(e.children, WithWriteGuard(child, WriteGuardFor(e.Event)))
}

// DeleteInitial treats a lost commit acknowledgement as success only when
// the store confirms that the source row is gone.
func DeleteInitial(st cache.Store, resource model.Resource) error {
	err := st.Delete(resource)
	if err != nil {
		if _, exists, readErr := st.GetByKey(resource.ResourceKey()); readErr == nil && !exists {
			return nil
		}
	}
	return err
}

// DeleteAndNotify keeps a derived source row available for the next leader
// until its subscribers have completed the initial deletion.
func DeleteAndNotify(emitter Emitter, st cache.Store, resource model.Resource) error {
	event := NewResourceChangedEvent(cache.Deleted, resource, nil)
	if initial, ok := emitter.(*initialEvent); ok {
		initial.Send(event)
		initial.afterChildren = append(initial.afterChildren, func() error { return DeleteInitial(st, resource) })
		return nil
	}
	if err := st.Delete(resource); err != nil {
		return err
	}
	emitter.Send(event)
	return nil
}

// Compare the persisted representation. A JSON round trip can turn
// empty protobuf maps into nil without changing the stored resource.
func matchesResource(current any, desired model.Resource) bool {
	have, err := json.Marshal(current)
	if err != nil {
		return false
	}
	want, err := json.Marshal(desired)
	return err == nil && bytes.Equal(have, want)
}

// AddResource verifies an uncertain insert before a subscriber emits its
// child event. On conflict let the subscriber re-read and merge shared
// Application or Instance state instead of overwriting another writer.
func AddResource(emitter Emitter, st cache.Store, resource model.Resource) error {
	err := st.Add(resource)
	if _, initial := emitter.(*initialEvent); initial && err != nil {
		current, exists, readErr := st.GetByKey(resource.ResourceKey())
		if readErr == nil && exists && matchesResource(current, resource) {
			return nil
		}
	}
	return err
}

// UpsertAndNotify preserves the event from the original batch even if a
// committed write loses its acknowledgement. Only the write is retried.
func UpsertAndNotify(emitter Emitter, st cache.Store, event Event) error {
	desired := event.NewObj()
	var err error
	if _, initial := emitter.(*initialEvent); initial {
		err = RetryInitialWrite(emitter, func() error {
			current, exists, err := st.GetByKey(desired.ResourceKey())
			if err != nil {
				return err
			}
			if !exists {
				return st.Add(desired)
			}
			if matchesResource(current, desired) {
				return nil
			}
			return st.Update(desired)
		})
	} else if event.Type() == cache.Added {
		err = st.Add(desired)
	} else {
		err = st.Update(desired)
	}
	if err != nil {
		return err
	}
	emitter.Send(event)
	return nil
}

// RetryInitialWrite lets a batch subscriber retry just the failed write,
// without repeating successful writes or the events they emitted.
func RetryInitialWrite(emitter Emitter, write func() error) error {
	initial, ok := emitter.(*initialEvent)
	if !ok {
		return write()
	}
	for {
		if err := initial.ctx.Err(); err != nil {
			return err
		}
		if err := write(); err == nil {
			return nil
		} else {
			logger.Warnf("retrying initial subscriber write: %v", err)
		}
		select {
		case <-initial.ctx.Done():
			return initial.ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (b *eventBus) SendInitial(ctx context.Context, event Event) error {
	b.rwMutex.RLock()
	states := slices.Clone(b.subscriberDir[eventKind(event)])
	b.rwMutex.RUnlock()
	for _, st := range states {
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			initial := &initialEvent{Event: event, ctx: ctx, done: make(chan error, 1)}
			err := b.deliverInitial(ctx, st, initial)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A subscriber may emit several successful writes before returning
			// an error. Complete those before retrying only that subscriber.
			for _, child := range initial.children {
				if childErr := b.SendInitial(ctx, child); childErr != nil {
					return childErr
				}
			}
			for _, remove := range initial.afterChildren {
				if removeErr := RetryInitialWrite(initial, remove); removeErr != nil {
					return removeErr
				}
			}
			if errors.Is(err, ErrInvalidData) {
				return err
			}
			if err == nil {
				break
			}
			logger.Warnf("retrying initial event for subscriber %s: %v", st.subscriber.Name(), err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	return nil
}

func (b *eventBus) deliverInitial(ctx context.Context, st *subscriberState, event *initialEvent) error {
	if !st.async {
		return st.subscriber.ProcessEvent(event)
	}
	// Preserve ordering with live events. Never wait for capacity or an
	// acknowledgement while holding the subscription lock.
	for {
		b.rwMutex.RLock()
		if st.closed.Load() || b.stopped.Load() {
			b.rwMutex.RUnlock()
			return errors.New("subscriber stopped")
		}
		select {
		case st.ch <- event:
			b.rwMutex.RUnlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case err := <-event.done:
				return err
			}
		default:
			b.rwMutex.RUnlock()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}
