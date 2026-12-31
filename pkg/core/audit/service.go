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
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	auditcfg "github.com/apache/dubbo-admin/pkg/config/audit"
	"github.com/apache/dubbo-admin/pkg/core/logger"
)

type Service struct {
	repo                Repository
	cfg                 auditcfg.Config
	timeout             time.Duration
	queue               chan AuditEvent
	cancel              context.CancelFunc
	done                chan struct{}
	mu                  sync.Mutex
	closed              bool
	accepted, completed uint64
	progress            chan struct{}
	failed              atomic.Uint64
}

func NewService(repo Repository, cfg auditcfg.Config) *Service {
	timeout, _ := time.ParseDuration(cfg.WriteTimeout)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		repo: repo, cfg: cfg, timeout: timeout,
		queue: make(chan AuditEvent, cfg.QueueSize), cancel: cancel, done: make(chan struct{}),
	}
	go s.writer(ctx)
	return s
}

// Record acknowledges admission only. The writer owns persistence independently
// of the request lifetime, including requests cancelled by the client.
func (s *Service) Record(_ context.Context, e AuditEvent) error {
	if e.Actor == "" || e.ActorType == "" || e.Module == "" || e.Action == "" ||
		!validActor(e.Actor) || len(e.ActorType) > 32 || len(e.Module) > 64 || len(e.Action) > 64 ||
		len(e.Mesh) > 128 || len(e.ResourceKind) > 128 ||
		(e.Status != StatusSuccess && e.Status != StatusFailure) {
		return ErrInvalid
	}
	for _, v := range []string{e.ActorType, e.Module, e.Action, e.Mesh, e.ResourceKind} {
		if strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return ErrInvalid
		}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	e.ID = id.String()
	e.OccurredAt = time.Now().UTC().Truncate(time.Millisecond)
	sanitize(&e, s.cfg.MaxSnapshotBytes)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrUnavailable
	}
	select {
	case s.queue <- e:
		s.accepted++
		return nil
	default:
		return ErrQueueFull
	}
}

func (s *Service) List(ctx context.Context, q AuditQuery) (*AuditPage, error) {
	if q.PageSize == 0 {
		q.PageSize = 15
	}
	return s.repo.List(ctx, q)
}

func (s *Service) Get(ctx context.Context, id string) (*AuditEvent, error) {
	return s.repo.Get(ctx, id)
}

func (s *Service) writer(ctx context.Context) {
	defer close(s.done)
	for e := range s.queue {
		if ctx.Err() != nil {
			return
		}
		writeCtx, cancel := context.WithTimeout(ctx, s.timeout)
		err := s.repo.Append(writeCtx, e)
		cancel()
		if err != nil {
			n := s.failed.Add(1)
			if n == 1 || n%100 == 0 {
				logger.Warnf("operation audit write failed (total=%d, cause=%T)", n, err)
			}
		}
		s.mu.Lock()
		s.completed++
		if s.progress != nil {
			close(s.progress)
			s.progress = nil
		}
		s.mu.Unlock()
	}
}

// Flush waits for all writes admitted before this call, including an in-flight
// append. Failed attempts count as completed and are reported by the writer.
func (s *Service) Flush(ctx context.Context) error {
	s.mu.Lock()
	target := s.accepted
	for s.completed < target {
		if s.progress == nil {
			s.progress = make(chan struct{})
		}
		ch := s.progress
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			s.mu.Lock()
			complete := s.completed >= target
			s.mu.Unlock()
			if !complete {
				return ErrUnavailable
			}
			return nil
		}
		s.mu.Lock()
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	defer s.cancel()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		pending := s.accepted - s.completed
		s.mu.Unlock()
		logger.Warnf("operation audit drain timed out (pending=%d)", pending)
		return ctx.Err()
	}
}

// cleanup reports whether either policy exhausted its batch budget. Give
// each a turn even when the other has a large backlog.
func (s *Service) cleanup(ctx context.Context, now time.Time) (bool, error) {
	const batchesPerPolicy = 20
	more := false
	before := now.UTC().AddDate(0, 0, -s.cfg.RetentionDays).Truncate(time.Millisecond)
	batch := s.cfg.CleanupBatchSize
	for _, remove := range []func() (int, error){
		func() (int, error) { return s.repo.DeleteBefore(ctx, before, batch) },
		func() (int, error) { return s.repo.TrimTo(ctx, s.cfg.MaxRecords, batch) },
	} {
		for i := range batchesPerPolicy {
			if err := ctx.Err(); err != nil {
				return more, err
			}
			n, err := remove()
			if err != nil {
				return more, err
			}
			if n < batch {
				break
			}
			if i == batchesPerPolicy-1 {
				more = true
			}
		}
	}
	return more, nil
}
