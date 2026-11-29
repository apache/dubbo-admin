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

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"dubbo-admin-ai/runtime"
)

func TestServerStartFailsBeforeBindingWhenJWKSIsUnavailable(t *testing.T) {
	var calls atomic.Int32
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer jwks.Close()
	component, err := NewServerComponent(ServerSpec{
		Port: 18880, Host: "127.0.0.1", ReadTimeout: 1, WriteTimeout: 1,
		Auth: AuthSpec{Enabled: true, JWKSURL: jwks.URL, Issuer: "admin", Audience: "ai", TenantID: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := component.(*ServerComponent)
	if err := server.Init(runtime.NewRuntime()); err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err == nil || !strings.Contains(err.Error(), "preload Admin JWKS") {
		t.Fatalf("Start() error = %v", err)
	}
	if server.srv != nil {
		t.Fatal("HTTP server was created before JWKS preload succeeded")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("JWKS calls = %d, want 1", got)
	}
}
