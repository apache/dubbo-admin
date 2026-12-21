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
	"context"
	"errors"
	"slices"
	"time"

	"github.com/apache/dubbo-admin/pkg/core/logger"
)

// InitialEmitter provides acknowledged delivery for the initial discovery list.
// Live watch events continue to use the best-effort Send path.
type InitialEmitter interface {
	SendInitial(ctx context.Context, event Event) error
}

type initialEvent struct {
	Event
	ctx      context.Context
	done     chan error
	children []Event
}

// DerivedEmitter keeps events produced by a subscriber in the same initial
// sync. The caller drains them after the parent returns, outside the worker.
func DerivedEmitter(parent Event, fallback Emitter) Emitter {
	if initial, ok := parent.(*initialEvent); ok {
		return initial
	}
	return fallback
}

func (e *initialEvent) Send(child Event) {
	e.children = append(e.children, child)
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
