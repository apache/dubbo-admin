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

package hooks

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"
)

const (
	// usageAuditQueueSize bounds the number of metadata records waiting for a
	// Store write. Accounting is best effort: when the queue is full the event is
	// dropped instead of blocking the model/tool hot path.
	usageAuditQueueSize = 1024
	// usageAuditShutdownTimeout bounds the final drain in Component.Stop.
	usageAuditShutdownTimeout = 5 * time.Second
)

// usageAuditRecord carries one durable boundary's metadata plus the trusted
// identity needed to write it after the request has finished. It never carries
// prompt, response, or tool payloads.
type usageAuditRecord struct {
	access security.AccessContext
	event  Event
	audit  *conversationstore.AuditEvent
	usage  *conversationstore.UsageEvent
	// flushed is set by Flush; the worker closes it after all earlier records.
	flushed chan struct{}
}

func (r usageAuditRecord) persist(base context.Context, store conversationstore.UsageAuditStore, logger *slog.Logger, timeout time.Duration) {
	base = security.WithAccessContext(base, r.access)
	if r.audit != nil {
		ctx, cancel := context.WithTimeout(base, timeout)
		if err := store.RecordAudit(ctx, *r.audit); err != nil {
			logger.Warn("failed to record AI audit event", "event", r.event, "error_type", ErrorType(err))
		}
		cancel()
	}
	if r.usage != nil {
		ctx, cancel := context.WithTimeout(base, timeout)
		if err := store.RecordUsage(ctx, *r.usage); err != nil {
			logger.Warn("failed to record AI usage event", "event", r.event, "error_type", ErrorType(err))
		}
		cancel()
	}
}

type UsageAuditStats struct {
	DroppedQueueFull uint64
	DroppedStopped   uint64
	DroppedShutdown  uint64
}

func (s UsageAuditStats) Dropped() uint64 {
	return s.DroppedQueueFull + s.DroppedStopped + s.DroppedShutdown
}

// usageAuditWriter decouples metadata persistence from the request path. A
// single worker preserves event order and keeps capacity-row contention to one
// writer per process instead of one per model/tool call.
type usageAuditWriter struct {
	store  conversationstore.UsageAuditStore
	logger *slog.Logger
	queue  chan usageAuditRecord
	stop   chan struct{}
	done   chan struct{}
	start  sync.Once
	close  sync.Once
	// enqueueMu makes the stopped transition an acceptance barrier: after Close
	// takes it, no sender can leave work behind a worker that has exited.
	enqueueMu          sync.Mutex
	space              chan struct{}
	stopped            atomic.Bool
	droppedQueueFull   atomic.Uint64
	droppedStopped     atomic.Uint64
	droppedShutdown    atomic.Uint64
	persistenceTimeout time.Duration
	shutdownTimeout    time.Duration
	workerCtx          context.Context
	workerCancel       context.CancelFunc
	shutdownCtx        context.Context
	shutdownCancel     context.CancelFunc
}

func newUsageAuditWriter(store conversationstore.UsageAuditStore, logger *slog.Logger, queueSize int) *usageAuditWriter {
	if logger == nil {
		logger = slog.Default()
	}
	if queueSize <= 0 {
		queueSize = usageAuditQueueSize
	}
	workerCtx, workerCancel := context.WithCancel(context.Background())
	return &usageAuditWriter{
		store:              store,
		logger:             logger,
		queue:              make(chan usageAuditRecord, queueSize),
		stop:               make(chan struct{}),
		done:               make(chan struct{}),
		space:              make(chan struct{}, 1),
		persistenceTimeout: usageAuditPersistenceTimeout,
		shutdownTimeout:    usageAuditShutdownTimeout,
		workerCtx:          workerCtx,
		workerCancel:       workerCancel,
	}
}

func (w *usageAuditWriter) Start() {
	if w == nil {
		return
	}
	w.start.Do(func() { go w.run() })
}

func (w *usageAuditWriter) Enqueue(record usageAuditRecord) bool {
	if w == nil {
		return false
	}
	w.Start()
	w.enqueueMu.Lock()
	defer w.enqueueMu.Unlock()
	if w.stopped.Load() {
		w.recordDrop(record, "writer_stopped", &w.droppedStopped)
		return false
	}
	select {
	case w.queue <- record:
		return true
	default:
		w.recordDrop(record, "queue_full", &w.droppedQueueFull)
		return false
	}
}

func (w *usageAuditWriter) recordDrop(record usageAuditRecord, reason string, counter *atomic.Uint64) {
	reasonTotal := counter.Add(1)
	total := w.Dropped()
	if reasonTotal == 1 || reasonTotal%100 == 0 {
		w.logger.Warn("usage audit record dropped", "event", record.event, "reason", reason, "reason_total", reasonTotal, "dropped_total", total)
	}
}

// Flush blocks until every record enqueued before the call has been processed.
// Once Close begins, Flush treats the barrier as settled and returns nil
// early: the bounded shutdown drain, not this barrier, decides the fate of
// records still queued.
func (w *usageAuditWriter) Flush(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.Start()
	ack := make(chan struct{})
	enqueued := false
	for !enqueued {
		w.enqueueMu.Lock()
		if w.stopped.Load() {
			w.enqueueMu.Unlock()
			return nil
		}
		select {
		case w.queue <- usageAuditRecord{flushed: ack}:
			w.enqueueMu.Unlock()
			enqueued = true
		case <-w.done:
			w.enqueueMu.Unlock()
			return nil
		default:
			w.enqueueMu.Unlock()
		}
		if !enqueued {
			// The queue is full. Wait for the worker to free a slot instead of
			// holding enqueueMu across a blocking send, which would stall the
			// model/tool Enqueue hot path and delay Close.
			select {
			case <-w.space:
			case <-w.stop:
				// Close is draining; records enqueued before this call are
				// covered by its bounded drain.
				return nil
			case <-w.done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	select {
	case <-ack:
		return nil
	case <-w.done:
		// The worker drained or stopped before reaching the barrier.
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting work, drains queued records within a bounded budget,
// and waits for the worker to exit.
func (w *usageAuditWriter) Close() {
	if w == nil {
		return
	}
	// A writer may be closed after a failed Init without ever handling an event;
	// start the worker so it can observe the stop signal and exit.
	w.Start()
	w.close.Do(func() {
		w.shutdownCtx, w.shutdownCancel = context.WithTimeout(context.Background(), w.shutdownTimeout)
		context.AfterFunc(w.shutdownCtx, w.workerCancel)
		w.stopped.Store(true)
		w.enqueueMu.Lock()
		close(w.stop)
		w.enqueueMu.Unlock()
	})
	<-w.done
	w.workerCancel()
	if w.shutdownCancel != nil {
		w.shutdownCancel()
	}
}

func (w *usageAuditWriter) Dropped() uint64 {
	if w == nil {
		return 0
	}
	return w.Stats().Dropped()
}

func (w *usageAuditWriter) Stats() UsageAuditStats {
	if w == nil {
		return UsageAuditStats{}
	}
	return UsageAuditStats{
		DroppedQueueFull: w.droppedQueueFull.Load(),
		DroppedStopped:   w.droppedStopped.Load(),
		DroppedShutdown:  w.droppedShutdown.Load(),
	}
}

func (w *usageAuditWriter) run() {
	defer close(w.done)
	for {
		// Prefer shutdown over a busy queue so Stop cannot be starved by a
		// constant stream of events.
		select {
		case <-w.stop:
			w.drain(w.shutdownCtx)
			return
		default:
		}
		select {
		case <-w.stop:
			w.drain(w.shutdownCtx)
			return
		case record := <-w.queue:
			w.handle(record, w.workerCtx)
		}
	}
}

func (w *usageAuditWriter) drain(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			w.dropQueuedAtShutdown()
			return
		}
		select {
		case <-ctx.Done():
			w.dropQueuedAtShutdown()
			return
		case record := <-w.queue:
			w.handle(record, ctx)
		default:
			return
		}
	}
}

func (w *usageAuditWriter) dropQueuedAtShutdown() {
	for {
		select {
		case record := <-w.queue:
			if record.flushed != nil {
				close(record.flushed)
				continue
			}
			w.recordDrop(record, "shutdown_deadline", &w.droppedShutdown)
		default:
			return
		}
	}
}

func (w *usageAuditWriter) handle(record usageAuditRecord, base context.Context) {
	// Dequeuing freed a queue slot; wake at most one Flush waiter.
	select {
	case w.space <- struct{}{}:
	default:
	}
	if record.flushed != nil {
		close(record.flushed)
		return
	}
	record.persist(base, w.store, w.logger, w.persistenceTimeout)
}
