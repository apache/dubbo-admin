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
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	auditcfg "github.com/apache/dubbo-admin/pkg/config/audit"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

func testEvent(id string, at time.Time) AuditEvent {
	return AuditEvent{ID: id, OccurredAt: at.UTC().Truncate(time.Millisecond), Actor: "local:admin", ActorType: ActorTypeLocal, Module: "traffic", Action: "update", Mesh: "mesh", ResourceKind: "ConditionRoute", ResourceName: id, Status: StatusSuccess}
}

func TestMemoryRepositoryRingAndQuery(t *testing.T) {
	repo := NewMemoryRepository(2)
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		err := repo.Append(context.Background(), testEvent(string(rune('a'+i)), now.Add(time.Duration(i)*time.Millisecond)))
		require.NoError(t, err)
	}
	page, err := repo.List(context.Background(), AuditQuery{PageSize: 100})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Equal(t, "c", page.List[0].ID)
	require.Equal(t, "b", page.List[1].ID)
	_, err = repo.Get(context.Background(), "a")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestServiceFlushAndConcurrentRecord(t *testing.T) {
	cfg := auditcfg.Default()
	cfg.QueueSize = 256
	svc := NewService(NewMemoryRepository(512), *cfg)
	var wg sync.WaitGroup
	errs := make(chan error, 160)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if err := svc.Record(context.Background(), AuditEvent{Actor: "agent:test", ActorType: ActorTypeAgent, Module: "mcp", Action: "invoke", Status: StatusSuccess}); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	require.Empty(t, errs)
	require.NoError(t, svc.Flush(context.Background()))
	page, err := svc.List(context.Background(), AuditQuery{PageSize: 100})
	require.NoError(t, err)
	require.Equal(t, int64(160), page.Total)
	require.NoError(t, svc.Close(context.Background()))
}

func TestSnapshotSanitization(t *testing.T) {
	e := AuditEvent{Actor: "local:admin", ActorType: ActorTypeLocal, Module: "testing", Action: "invoke", Status: StatusSuccess, AfterSnapshot: `{"password":"secret","token":"abc","value":"ok"}`}
	sanitize(&e, 8192)
	require.NotContains(t, e.AfterSnapshot, "secret")
	require.NotContains(t, e.AfterSnapshot, "abc")
	require.Contains(t, e.AfterSnapshot, "[REDACTED]")
}

func TestMemoryContract(t *testing.T) { repositoryContract(t, NewMemoryRepository(100)) }

func repositoryContract(t *testing.T, repo Repository) {
	t.Helper()
	ctx := context.Background()
	base := time.Date(2026, 5, 1, 12, 0, 0, 123000000, time.FixedZone("test", 8*3600))
	actor := strings.Repeat("p", 64) + ":" + strings.Repeat("名", 255)
	for i := range 30 {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		e := testEvent(id, base.Add(time.Duration(i/3)*time.Millisecond))
		e.Actor, e.ActorType = actor, ActorTypeOIDC
		e.ResourceName = "blue_%'规则"
		e.AfterSnapshot = `{"enabled":true}`
		if i%3 == 0 {
			e.Mesh = "MESH"
		}
		require.NoError(t, repo.Append(ctx, e))
	}
	start, end := base.Add(time.Millisecond), base.Add(6*time.Millisecond+1)
	q := AuditQuery{Actor: actor, Action: "update", Module: "traffic", Mesh: "mesh", Status: "success", ResourceKind: "ConditionRoute", ResourceName: "blue_%'规则", StartTime: &start, EndTime: &end, PageSize: 5}
	var ids []string
	for offset := 0; offset < 15; offset += 5 {
		q.PageOffset = offset
		page, err := repo.List(ctx, q)
		require.NoError(t, err)
		require.Equal(t, int64(12), page.Total)
		for _, e := range page.List {
			require.Empty(t, e.AfterSnapshot)
			ids = append(ids, e.ID[34:])
		}
	}
	require.Equal(t, []string{"20", "19", "17", "16", "14", "13", "11", "10", "08", "07", "05", "04"}, ids)
	detail, err := repo.Get(ctx, "00000000-0000-4000-8000-000000000020")
	require.NoError(t, err)
	require.Equal(t, actor, detail.Actor)
	require.Equal(t, base.UTC().Add(6*time.Millisecond), detail.OccurredAt)
	require.JSONEq(t, `{"enabled":true}`, detail.AfterSnapshot)
	_, err = repo.Get(ctx, uuid.NewString())
	require.ErrorIs(t, err, ErrNotFound)
	for _, expected := range []int{4, 4, 4, 3, 0} {
		n, err := repo.DeleteBefore(ctx, base.Add(5*time.Millisecond), 4)
		require.NoError(t, err)
		require.Equal(t, expected, n)
	}
	page, err := repo.List(ctx, AuditQuery{PageSize: 100})
	require.NoError(t, err)
	require.Len(t, page.List, 15)
	for _, e := range page.List {
		require.False(t, e.OccurredAt.Before(base.Add(5*time.Millisecond)))
	}
	for _, expected := range []int{5, 5, 3, 0} {
		n, err := repo.TrimTo(ctx, 2, 5)
		require.NoError(t, err)
		require.Equal(t, expected, n)
	}
	page, err = repo.List(ctx, AuditQuery{PageSize: 100})
	require.NoError(t, err)
	require.Len(t, page.List, 2)
	require.True(t, strings.HasSuffix(page.List[0].ID, "29"))
	require.True(t, strings.HasSuffix(page.List[1].ID, "28"))
	t.Log("UTC milliseconds, all filters, tied timestamps, 12 matches across 3 pages, detail and missing ID OK; expiry batches 4/4/4/3; capacity batches 5/5/3")
}

type blockedRepository struct {
	Repository
	entered chan struct{}
	release chan struct{}
}

func (r *blockedRepository) Append(ctx context.Context, e AuditEvent) error {
	select {
	case r.entered <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.release:
		return r.Repository.Append(ctx, e)
	}
}

func TestQueueBackpressureAndShutdown(t *testing.T) {
	ctx := context.Background()
	cfg := auditcfg.Default()
	cfg.QueueSize = 1
	repo := &blockedRepository{NewMemoryRepository(3), make(chan struct{}, 1), make(chan struct{})}
	s := NewService(repo, *cfg)
	e := testEvent("", time.Time{})
	require.NoError(t, s.Record(ctx, e))
	<-repo.entered
	require.NoError(t, s.Record(ctx, e))
	require.ErrorIs(t, s.Record(ctx, e), ErrQueueFull)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, s.Flush(canceled), context.Canceled)
	close(repo.release)
	require.NoError(t, s.Close(ctx))
	require.NoError(t, s.Flush(ctx))
	require.ErrorIs(t, s.Record(ctx, e), ErrUnavailable)
	page, err := s.List(ctx, AuditQuery{})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
}

func TestSnapshotBounds(t *testing.T) {
	require.JSONEq(t, `{"truncated":true}`, snapshot(strings.Repeat("a", 110000), 256))
	require.JSONEq(t, `{"redacted":true}`, snapshot("not-json", 256))
	require.JSONEq(t, `{"items":[{"api_key":"[REDACTED]","SeCreT":"[REDACTED]","script":"[REDACTED]"}]}`,
		snapshot(`{"items":[{"api_key":"a","SeCreT":"b","script":"c"}]}`, 256))
	require.Equal(t, "名", bounded("名称", 4))
}

func TestActorBounds(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryRepository(1), *auditcfg.Default())
	defer svc.Close(ctx)
	e := testEvent("", time.Time{})
	e.ActorType = ActorTypeOIDC
	e.Actor = strings.Repeat("p", 64) + ":" + strings.Repeat("名", 255)
	require.NoError(t, svc.Record(ctx, e))
	require.NoError(t, svc.Flush(ctx))
	page, err := svc.List(ctx, AuditQuery{Actor: e.Actor})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	for _, invalid := range []string{e.Actor + "a", "a\x00", "a\xff"} {
		e.Actor = invalid
		require.ErrorIs(t, svc.Record(ctx, e), ErrInvalid)
		_, err := svc.List(ctx, AuditQuery{Actor: invalid})
		require.ErrorIs(t, err, ErrInvalid)
	}
}

type shutdownRuntime struct {
	runtime.Runtime
	console *drainingConsole
}

func (r shutdownRuntime) GetComponent(typ runtime.ComponentType) (runtime.Component, error) {
	if typ == runtime.Console {
		return r.console, nil
	}
	return nil, ErrUnavailable
}

type drainingConsole struct {
	runtime.Component
	waiting, drained chan struct{}
}

func (c *drainingConsole) RequestsDrained() <-chan struct{} {
	close(c.waiting)
	return c.drained
}

func TestShutdownWaitsForDeferredRecordBeforeRelease(t *testing.T) {
	ctx := context.Background()
	server := &drainingConsole{waiting: make(chan struct{}), drained: make(chan struct{})}
	svc := NewService(NewMemoryRepository(1), *auditcfg.Default())
	var releases int
	var persisted int64
	c := &component{service: svc, done: make(chan struct{}), release: func() error {
		releases++
		page, err := svc.List(ctx, AuditQuery{})
		if err == nil {
			persisted = page.Total
		}
		return err
	}}
	stop := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- c.Start(shutdownRuntime{console: server}, stop) }()
	close(stop)
	select {
	case <-server.waiting:
	case <-c.done:
		t.Fatal("writer stopped before console drained")
	case <-time.After(3 * time.Second):
		t.Fatal("audit did not start waiting for console")
	}
	// The in-flight handler submits from its defer before Shutdown returns.
	err := svc.Record(ctx, testEvent("", time.Time{}))
	close(server.drained)
	require.NoError(t, err)
	require.NoError(t, <-result)
	require.Equal(t, 1, releases)
	require.Equal(t, int64(1), persisted)
	require.ErrorIs(t, svc.Record(ctx, testEvent("", time.Time{})), ErrUnavailable)
}

func TestRequestDrainTimeout(t *testing.T) {
	server := &drainingConsole{waiting: make(chan struct{}), drained: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		waitForRequests(shutdownRuntime{console: server}, time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		close(server.drained)
		t.Fatal("stalled request prevented shutdown")
	}
}

func TestCleanupReschedulesBothPolicies(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	cfg := auditcfg.Default()
	cfg.MaxRecords, cfg.CleanupBatchSize = 200, 1
	// Scale the 100k limit and 18k hourly inserts down by the batch size.
	for _, expired := range []bool{false, true} {
		repo := NewMemoryRepository(256)
		c := &component{service: NewService(repo, *cfg)}
		defer c.service.Close(ctx)
		if !expired {
			for range cfg.MaxRecords {
				require.NoError(t, repo.Append(ctx, testEvent("", now)))
			}
		}
		for range 3 {
			at := now
			if expired {
				at = now.AddDate(0, 0, -cfg.RetentionDays-1)
			}
			for range 36 {
				require.NoError(t, repo.Append(ctx, testEvent("", at)))
			}
			for _, delay := range []time.Duration{time.Second, time.Hour} {
				more, err := c.runCleanup(ctx, nil, now)
				require.NoError(t, err)
				require.Equal(t, delay, nextCleanup(time.Hour, more, err))
			}
			page, err := c.service.List(ctx, AuditQuery{})
			require.NoError(t, err)
			if expired {
				require.Zero(t, page.Total)
			} else {
				require.Equal(t, cfg.MaxRecords, page.Total)
			}
			now = now.Add(time.Hour)
		}
	}
	require.Equal(t, time.Second, nextCleanup(time.Hour, false, context.DeadlineExceeded))
}
