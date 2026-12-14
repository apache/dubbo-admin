/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package workload

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	health "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

type Agent struct {
	health.UnimplementedHealthServer
	url        string
	tokenFile  string
	client     *http.Client
	readyUntil atomic.Int64
	mu         sync.Mutex
	// The Pod owns its ephemeral registration in the selected registry.
	Registration interface {
		Publish(Declaration) error
		Withdraw() error
	}
	Dual bool
}

func NewAgent(endpoint, tokenFile, caFile string) (*Agent, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("controller must be an HTTPS origin")
	}
	data, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("invalid workload CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, IdleConnTimeout: 30 * time.Second}
	return &Agent{url: endpoint + SyncPath, tokenFile: tokenFile, client: &http.Client{Transport: transport,
		Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (a *Agent) Sync(ctx context.Context, in *structpb.Struct) (*structpb.Struct, error) {
	data, err := in.MarshalJSON()
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid declaration")
	}
	result, err := a.exchange(ctx, data)
	if err != nil {
		return nil, err
	}
	out := new(structpb.Struct)
	if out.UnmarshalJSON(result.raw) != nil {
		return nil, status.Error(codes.DataLoss, "invalid controller response")
	}
	// Only an upgraded agent AND controller may enable the new declaration field.
	// Older versions reject unknown fields during strict declaration decoding.
	if result.MetadataProtocol == RevisionProtocol {
		out.Fields["revisionSupport"] = structpb.NewBoolValue(true)
	}
	return out, nil
}

type syncResult struct {
	Snapshot
	raw []byte // Preserve additional controller fields for legacy callers.
}

// Both protocol versions share authorization, lifecycle, and registration state.
func (a *Agent) exchange(ctx context.Context, data []byte) (*syncResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, err := Parse(data)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if !d.Started || (!d.Ready && len(d.Providers) > 0) || d.Stopping {
		a.readyUntil.Store(0)
	}
	if a.Registration != nil && !d.Ready {
		if err := a.Registration.Withdraw(); err != nil {
			return nil, status.Error(codes.Unavailable, "registration removal failed")
		}
	}
	token, err := os.ReadFile(a.tokenFile)
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return nil, status.Error(codes.Unauthenticated, "workload identity unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url, bytes.NewReader(data))
	if err != nil {
		return nil, status.Error(codes.Internal, "invalid controller request")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "workload controller unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			a.readyUntil.Store(0)
			if a.Registration != nil {
				_ = a.Registration.Withdraw()
			}
			return nil, status.Error(codes.PermissionDenied, "workload identity or scope rejected")
		}
		return nil, status.Errorf(codes.Unavailable, "workload controller returned %d", resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	var snapshot Snapshot
	if err != nil || len(data) > MaxBytes || json.Unmarshal(data, &snapshot) != nil || snapshot.Bindings == nil {
		return nil, status.Error(codes.DataLoss, "invalid controller response")
	}
	if d.Ready && a.Registration != nil {
		if err := a.Registration.Publish(d); err != nil && !a.Dual {
			a.readyUntil.Store(0)
			return nil, status.Error(codes.Unavailable, "registration failed")
		}
	}
	if d.Started && (d.Ready || len(d.Providers) == 0) && !d.Stopping {
		a.readyUntil.Store(time.Now().Add(30 * time.Second).UnixNano())
	}
	return &syncResult{snapshot, data}, nil
}

type workloadService interface {
	Sync(context.Context, *structpb.Struct) (*structpb.Struct, error)
}

func (a *Agent) Serve(ctx context.Context, socket string, options ...grpc.ServerOption) error {
	if !filepath.IsAbs(socket) {
		return fmt.Errorf("absolute agent socket path required")
	}
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("agent socket path occupied")
		}
		if err := os.Remove(socket); err != nil {
			return err
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	// Only the application and this agent mount the dedicated emptyDir.
	if err := os.Chmod(socket, 0666); err != nil {
		return err
	}
	srv := grpc.NewServer(append(options, grpc.MaxRecvMsgSize(MaxBytes), grpc.MaxSendMsgSize(MaxBytes))...)
	health.RegisterHealthServer(srv, a)
	registerV2(srv, a)
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: "dubbo.platform.v1.Workload", HandlerType: (*workloadService)(nil),
		Methods: []grpc.MethodDesc{{MethodName: "Sync", Handler: func(s any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
			in := new(structpb.Struct)
			if err := dec(in); err != nil {
				return nil, err
			}
			if interceptor == nil {
				return s.(workloadService).Sync(ctx, in)
			}
			info := &grpc.UnaryServerInfo{Server: s, FullMethod: "/dubbo.platform.v1.Workload/Sync"}
			return interceptor(ctx, in, info, func(ctx context.Context, request any) (any, error) {
				return s.(workloadService).Sync(ctx, request.(*structpb.Struct))
			})
		}}},
	}, a)
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				srv.Stop()
				return
			case <-done:
				return
			case <-ticker.C:
				if a.Registration != nil && !a.Ready() {
					a.mu.Lock()
					if !a.Ready() {
						_ = a.Registration.Withdraw()
					}
					a.mu.Unlock()
				}
			}
		}
	}()
	defer a.client.CloseIdleConnections()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.Registration != nil {
			_ = a.Registration.Withdraw()
		}
	}()
	return srv.Serve(listener)
}

func (a *Agent) Ready() bool { return a.readyUntil.Load() > time.Now().UnixNano() }

func (a *Agent) Check(context.Context, *health.HealthCheckRequest) (*health.HealthCheckResponse, error) {
	state := health.HealthCheckResponse_NOT_SERVING
	if a.Ready() {
		state = health.HealthCheckResponse_SERVING
	}
	return &health.HealthCheckResponse{Status: state}, nil
}

func CheckReady(ctx context.Context, socket string) error {
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reply, err := health.NewHealthClient(conn).Check(ctx, &health.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if reply.Status != health.HealthCheckResponse_SERVING {
		return fmt.Errorf("waiting for Dubbo application readiness")
	}
	return nil
}
