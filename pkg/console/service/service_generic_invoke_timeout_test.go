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

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dubbocommon "dubbo.apache.org/dubbo-go/v3/common"
	dubboconstant "dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/global"
	protocolbase "dubbo.apache.org/dubbo-go/v3/protocol/base"
	protocolresult "dubbo.apache.org/dubbo-go/v3/protocol/result"
	tri "dubbo.apache.org/dubbo-go/v3/protocol/triple/triple_protocol"
	hessian "github.com/apache/dubbo-go-hessian2"
)

type delayedRealGenericInvoker struct {
	protocolbase.BaseInvoker
	attempts atomic.Int32
	mu       sync.Mutex
	delay    time.Duration
	release  chan struct{}
}

func newDelayedRealGenericInvoker(url *dubbocommon.URL) *delayedRealGenericInvoker {
	return &delayedRealGenericInvoker{
		BaseInvoker: *protocolbase.NewBaseInvoker(url),
	}
}

func (inv *delayedRealGenericInvoker) configure(delay time.Duration) (release func()) {
	ch := make(chan struct{})
	inv.mu.Lock()
	inv.delay = delay
	inv.release = ch
	inv.mu.Unlock()
	inv.attempts.Store(0)

	var once sync.Once
	return func() {
		once.Do(func() { close(ch) })
	}
}

func (inv *delayedRealGenericInvoker) Invoke(ctx context.Context, _ protocolbase.Invocation) protocolresult.Result {
	inv.attempts.Add(1)
	inv.mu.Lock()
	delay := inv.delay
	release := inv.release
	inv.mu.Unlock()

	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-release:
		case <-ctx.Done():
			return &protocolresult.RPCResult{Err: ctx.Err()}
		}
	}
	return &protocolresult.RPCResult{Rest: "ok"}
}

func reserveLocalTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve local TCP port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("close reserved listener: %v", err)
	}
	return port
}

func waitForLocalTCPReady(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server at %s did not become ready in time", addr)
}

func exportDelayedGenericServer(t *testing.T, protoName, serviceName string) (string, *delayedRealGenericInvoker) {
	t.Helper()
	port := reserveLocalTCPPort(t)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	rawURL := fmt.Sprintf(
		"%s://%s/%s?interface=%s&serialization=%s",
		protoName,
		addr,
		serviceName,
		serviceName,
		dubboconstant.Hessian2Serialization,
	)
	url, err := dubbocommon.NewURL(rawURL)
	if err != nil {
		t.Fatalf("build server url %s: %v", rawURL, err)
	}
	url.Port = strconv.Itoa(port)
	if protoName == dubboconstant.TriProtocol {
		url.SetParam(dubboconstant.IDLMode, dubboconstant.NONIDL)
		url.SetAttribute(dubboconstant.TripleConfigKey, global.DefaultTripleConfig())
		url.SetAttribute(dubboconstant.ServiceInfoKey, &dubbocommon.ServiceInfo{
			InterfaceName: serviceName,
			Methods: []dubbocommon.MethodInfo{{
				Name: dubboconstant.Generic,
				Type: dubboconstant.CallUnary,
				ReqInitFunc: func() any {
					methodName := ""
					return []any{&methodName, &[]string{}, &[]hessian.Object{}}
				},
			}},
		})
	}

	invoker := newDelayedRealGenericInvoker(url)
	exporter := extension.GetProtocol(protoName).Export(invoker)
	t.Cleanup(func() {
		exporter.UnExport()
	})
	waitForLocalTCPReady(t, addr)
	return fmt.Sprintf("%s://%s", protoName, addr), invoker
}

func isGenericInvokeTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if tri.IsWireError(err) && tri.CodeOf(err) == tri.CodeDeadlineExceeded {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline")
}

func TestInvokeGenericServiceRPCRealProtocolTimeout(t *testing.T) {
	const serviceName = "example.DelayedGenericService"

	for _, protoName := range []string{dubboconstant.DubboProtocol, dubboconstant.TriProtocol} {
		protoName := protoName
		t.Run(protoName, func(t *testing.T) {
			serverURL, invoker := exportDelayedGenericServer(t, protoName, serviceName)

			baseInvocation := genericInvocation{
				URL:            serverURL,
				Protocol:       protoName,
				Serialization:  dubboconstant.Hessian2Serialization,
				ServiceName:    serviceName,
				MethodName:     "delay",
				ParameterTypes: []string{"java.lang.String"},
				Args:           []hessian.Object{"ping"},
			}

			// Warm up connection once so short-timeout subtests measure RPC timeout rather than initial dial setup.
			releaseWarmup := invoker.configure(0)
			defer releaseWarmup()
			warmupInv := baseInvocation
			warmupInv.Timeout = 2 * time.Second
			got, err := invokeGenericServiceRPC(context.Background(), warmupInv)
			if err != nil || got != "ok" {
				t.Fatalf("%s warmup invoke failed: got=%#v err=%v", protoName, got, err)
			}

			t.Run("below-3s-times-out-without-retry", func(t *testing.T) {
				release := invoker.configure(800 * time.Millisecond)
				defer release()

				inv := baseInvocation
				inv.Timeout = 100 * time.Millisecond
				startedAt := time.Now()
				_, err := invokeGenericServiceRPC(context.Background(), inv)
				elapsed := time.Since(startedAt)

				if !isGenericInvokeTimeoutErr(err) {
					t.Fatalf("expected %s timeout error, got %v", protoName, err)
				}
				if elapsed >= 2*time.Second {
					t.Fatalf("expected %s timeout well below 3s fallback, took %v", protoName, elapsed)
				}
				if attempts := invoker.attempts.Load(); attempts != 1 {
					t.Fatalf("expected fail-fast single attempt, got %d attempts", attempts)
				}
			})

			t.Run("timeout-attachment-cannot-override-timeoutMs", func(t *testing.T) {
				release := invoker.configure(800 * time.Millisecond)
				defer release()

				ctx := context.WithValue(context.Background(), dubboconstant.AttachmentKey, map[string]any{
					"timeout": "5s",
					"Timeout": "5s",
					"traceId": "keep-me",
				})
				inv := baseInvocation
				inv.Timeout = 100 * time.Millisecond
				startedAt := time.Now()
				_, err := invokeGenericServiceRPC(ctx, inv)
				elapsed := time.Since(startedAt)

				if !isGenericInvokeTimeoutErr(err) {
					t.Fatalf("expected %s timeout error despite timeout attachment, got %v", protoName, err)
				}
				if elapsed >= 2*time.Second {
					t.Fatalf("expected %s timeout well below 5s attachment override, took %v", protoName, elapsed)
				}
				if attempts := invoker.attempts.Load(); attempts != 1 {
					t.Fatalf("expected fail-fast single attempt, got %d attempts", attempts)
				}
			})

			t.Run("above-3s-succeeds-beyond-sdk-default", func(t *testing.T) {
				release := invoker.configure(3200 * time.Millisecond)
				defer release()

				inv := baseInvocation
				inv.Timeout = 5 * time.Second
				got, err := invokeGenericServiceRPC(context.Background(), inv)
				if err != nil {
					t.Fatalf("expected %s call >3s to succeed with 5s timeout, got %v", protoName, err)
				}
				if got != "ok" {
					t.Fatalf("expected result \"ok\", got %#v", got)
				}
				if attempts := invoker.attempts.Load(); attempts != 1 {
					t.Fatalf("expected single attempt, got %d attempts", attempts)
				}
			})
		})
	}
}
