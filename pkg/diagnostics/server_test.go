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

package diagnostics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	diagnosticsconfig "github.com/apache/dubbo-admin/pkg/config/diagnostics"
	logcfg "github.com/apache/dubbo-admin/pkg/config/log"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

type probeRuntime struct {
	runtime.RuntimeContext
	app              context.Context
	store, discovery runtime.Component
}

func (rt probeRuntime) AppContext() context.Context { return rt.app }

func (rt probeRuntime) GetComponent(typ runtime.ComponentType) (runtime.Component, error) {
	switch typ {
	case runtime.ResourceStore:
		if rt.store != nil {
			return rt.store, nil
		}
	case runtime.ResourceDiscovery:
		if rt.discovery != nil {
			return rt.discovery, nil
		}
	}
	return nil, errors.New("missing component")
}

type probeStore struct {
	runtime.Component
	check func(context.Context) error
}

func (s probeStore) CheckHealth(ctx context.Context) error { return s.check(ctx) }

type probeDiscovery struct {
	runtime.Component
	check func(context.Context) (bool, error)
}

func (d probeDiscovery) IsReady(ctx context.Context) (bool, error) { return d.check(ctx) }

func readyRuntime() probeRuntime {
	return probeRuntime{
		app:       context.Background(),
		store:     probeStore{check: func(context.Context) error { return nil }},
		discovery: probeDiscovery{check: func(context.Context) (bool, error) { return true, nil }},
	}
}

func request(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestPprofRoutes(t *testing.T) {
	cfg := diagnosticsconfig.DefaultDiagnosticsConfig()
	server := diagnosticsServer{config: cfg}
	disabled := server.newMux(readyRuntime(), nil)
	for _, suffix := range []string{"", "/", "/cmdline", "/profile", "/symbol", "/trace", "/heap", "/goroutine"} {
		require.Equal(t, 404, request(disabled, "/debug/pprof"+suffix).Code, suffix)
	}
	cfg.EnablePprof = true
	enabled := server.newMux(readyRuntime(), nil)
	for _, suffix := range []string{"/", "/cmdline", "/symbol", "/goroutine", "/heap"} {
		require.Equal(t, 200, request(enabled, "/debug/pprof"+suffix).Code, suffix)
	}
	for _, mux := range []*http.ServeMux{disabled, enabled} {
		require.Equal(t, 200, request(mux, "/healthy").Code)
		require.Equal(t, 200, request(mux, "/ready").Code)
	}
}

func TestReadinessAndLiveness(t *testing.T) {
	failure := errors.New("private database credentials")
	for _, tc := range []struct {
		name     string
		storeErr error
		synced   bool
		leaseErr error
		status   int
		body     string
	}{
		{"ready", nil, true, nil, 200, "ok"},
		{"initial sync", nil, false, nil, 503, "discovery not synced"},
		{"disconnected", failure, true, nil, 503, "store unavailable"},
		{"both unavailable", failure, false, nil, 503, "store unavailable"},
		{"timeout", context.DeadlineExceeded, true, nil, 503, "store check timed out"},
		{"timeout during sync", context.DeadlineExceeded, false, nil, 503, "store check timed out"},
		{"lease lookup failed", nil, false, failure, 503, "discovery unavailable"},
		{"lease timeout", nil, false, context.DeadlineExceeded, 503, "discovery check timed out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := readyRuntime()
			calls := 0
			rt.store = probeStore{check: func(context.Context) error {
				calls++
				return tc.storeErr
			}}
			rt.discovery = probeDiscovery{check: func(context.Context) (bool, error) {
				calls++
				return tc.synced, tc.leaseErr
			}}
			mux := (&diagnosticsServer{config: diagnosticsconfig.DefaultDiagnosticsConfig()}).newMux(rt, nil)
			require.Equal(t, 200, request(mux, "/healthy").Code)
			require.Zero(t, calls)
			w := request(mux, "/ready")
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.body+"\n", w.Body.String())
			require.Equal(t, "text/plain; charset=utf-8", w.Header().Get("Content-Type"))
		})
	}
}

func TestReadinessDeadlineAndCancellation(t *testing.T) {
	rt := readyRuntime()
	var deadline time.Time
	rt.store = probeStore{check: func(ctx context.Context) error {
		var ok bool
		deadline, ok = ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 500*time.Millisecond)
		<-ctx.Done()
		return ctx.Err()
	}}
	server := diagnosticsServer{config: diagnosticsconfig.DefaultDiagnosticsConfig()}
	mux := server.newMux(rt, nil)
	w := request(mux, "/ready")
	require.Equal(t, 503, w.Code)
	require.Equal(t, "store check timed out\n", w.Body.String())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/ready", nil))
	require.Equal(t, 503, w.Code)

	rt.store = probeStore{check: func(ctx context.Context) error {
		deadline, _ = ctx.Deadline()
		return nil
	}}
	rt.discovery = probeDiscovery{check: func(ctx context.Context) (bool, error) {
		end, ok := ctx.Deadline()
		require.True(t, ok)
		require.Equal(t, deadline, end)
		return true, nil
	}}
	require.Equal(t, 200, request(server.newMux(rt, nil), "/ready").Code)
}

func TestMissingOrInvalidComponent(t *testing.T) {
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	server := diagnosticsServer{config: diagnosticsconfig.DefaultDiagnosticsConfig()}
	for _, rt := range []probeRuntime{
		{app: context.Background(), store: readyRuntime().store},
		{app: context.Background(), discovery: readyRuntime().discovery},
		{app: context.Background(), store: readyRuntime().discovery, discovery: readyRuntime().store},
	} {
		mux := server.newMux(rt, nil)
		require.Equal(t, 503, request(mux, "/ready").Code)
		require.Equal(t, 200, request(mux, "/healthy").Code)
	}
}

func TestProbeRecoveryAndShutdown(t *testing.T) {
	rt := readyRuntime()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.app = ctx
	var synced, connected atomic.Bool
	rt.store = probeStore{check: func(context.Context) error {
		if !connected.Load() {
			return errors.New("disconnected")
		}
		return nil
	}}
	rt.discovery = probeDiscovery{check: func(context.Context) (bool, error) { return synced.Load(), nil }}
	server := diagnosticsServer{config: diagnosticsconfig.DefaultDiagnosticsConfig()}
	stop := make(chan struct{})
	mux := server.newMux(rt, stop)
	require.Equal(t, 503, request(mux, "/ready").Code)
	connected.Store(true)
	require.Equal(t, 503, request(mux, "/ready").Code)
	synced.Store(true)
	require.Equal(t, 200, request(mux, "/ready").Code)
	connected.Store(false)
	require.Equal(t, 503, request(mux, "/ready").Code)
	connected.Store(true)
	require.Equal(t, 200, request(mux, "/ready").Code)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			synced.Store(i%2 == 0)
			if code := request(mux, "/ready").Code; code != 200 && code != 503 {
				t.Errorf("unexpected readiness status %d", code)
			}
		}()
	}
	wg.Wait()
	synced.Store(true)
	close(stop)
	for _, path := range []string{"/ready", "/healthy"} {
		require.Equal(t, 503, request(mux, path).Code)
	}
	cancel()
	for _, path := range []string{"/ready", "/healthy"} {
		require.Equal(t, 503, request(server.newMux(rt, nil), path).Code)
	}
}
