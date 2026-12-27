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

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"dubbo-admin-ai/runtime"

	"github.com/firebase/genkit/go/genkit"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func TestSendRequestInjectsTraceContext(t *testing.T) {
	var traceparent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceparent = r.Header.Get("traceparent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer server.Close()

	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{2},
		TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), spanContext)
	client := &HTTPMCPClient{baseURL: server.URL, httpClient: server.Client(), maxRetries: 1}

	if _, err := client.sendRequest(ctx, JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/call"}); err != nil {
		t.Fatalf("sendRequest() error = %v", err)
	}
	if traceparent == "" {
		t.Fatal("outbound MCP request did not include traceparent")
	}
}

func TestMCPBusinessErrorBecomesToolFailureWithoutUpstreamContent(t *testing.T) {
	const diagnostic = "upstream-sensitive-business-diagnostic"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request JSONRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case "tools/list":
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"business_error","description":"business error","inputSchema":{}}]}}`)
		case "tools/call":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":%q}],"isError":true}}`, diagnostic)
		default:
			t.Errorf("unexpected MCP method %q", request.Method)
		}
	}))
	defer server.Close()
	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	registry := genkit.Init(context.Background())
	rt := runtime.NewRuntime()
	rt.SetGenkitRegistry(registry)
	_, err = NewMCPToolManager(rt, host, port, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Call(context.Background(), registry, "business_error", map[string]any{})
	var businessErr *MCPToolBusinessError
	if !errors.As(err, &businessErr) || businessErr.ToolName != "business_error" {
		t.Fatalf("Call() error = %T %v, want MCPToolBusinessError", err, err)
	}
	if strings.Contains(err.Error(), diagnostic) {
		t.Fatalf("business error retained upstream content: %v", err)
	}
}
