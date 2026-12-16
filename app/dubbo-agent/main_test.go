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

package main

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	wire "github.com/apache/dubbo-admin/api/workload/v2"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func TestAgentCommand(t *testing.T) {
	controller := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != workload.SyncPath || r.Header.Get("Authorization") != "Bearer pod" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("{\"bindings\":[]}"))
	}))
	defer controller.Close()
	dir := t.TempDir()
	socket, ca, token := filepath.Join(dir, "agent.sock"), filepath.Join(dir, "ca.crt"), filepath.Join(dir, "token")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: controller.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("pod"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan error, 1)
	args := []string{"-endpoint", controller.URL, "-token", token, "-ca", ca}
	go func() { done <- run(ctx, args, socket) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := &wire.SyncRequest{Application: "inventory", Port: 50051, Started: true, Ready: true,
		Providers: []*wire.Contract{{InterfaceName: "org.demo.Inventory", Protocol: "tri"}}}
	if _, err := wire.NewWorkloadClient(conn).Sync(ctx, req, grpc.WaitForReady(true)); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"ready"}, socket); err != nil {
		t.Fatal(err)
	}
}

func TestRejectMixedRegistries(t *testing.T) {
	args := []string{"-endpoint", "https://control", "-ca", "ca", "-token", "token", "-nacos", "nacos:8848", "-zookeeper", "zk:2181"}
	if err := run(context.Background(), args, ""); err == nil || !strings.Contains(err.Error(), "single external registry") {
		t.Fatal(err)
	}
}
