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
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/apache/dubbo-admin/api/workload/v2"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

type fakeNaming struct {
	registered, withdrawn atomic.Int32
}

func (n *fakeNaming) RegisterInstance(v vo.RegisterInstanceParam) (bool, error) {
	if v.Metadata["dubbo.apache.org/pod-uid"] != "uid1" || v.ServiceName != "inventory" || v.Port != 50051 || !v.Ephemeral {
		return false, nil
	}
	n.registered.Add(1)
	return true, nil
}
func (n *fakeNaming) DeregisterInstance(v vo.DeregisterInstanceParam) (bool, error) {
	n.withdrawn.Add(1)
	return true, nil
}
func TestWorkloadSocketAndRotatingIdentity(t *testing.T) {
	var rotated, unavailable atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unavailable.Load() {
			w.WriteHeader(503)
			return
		}
		expected := "before"
		if rotated.Load() {
			expected = "after"
		}
		if r.Header.Get("Authorization") != "Bearer "+expected || r.URL.Path != SyncPath {
			w.WriteHeader(403)
			return
		}
		var d Declaration
		if err := Decode(r.Body, &d); err != nil || d.Application != "inventory" {
			w.WriteHeader(400)
			return
		}
		if d.Served != nil && d.Served.Successful != 9007199254740993 {
			t.Error("v2 truncated int64 diagnostics")
			w.WriteHeader(400)
			return
		}
		if rotated.Load() {
			_, _ = w.Write([]byte(`{"bindings":[], "metadataProtocol":"revision-v1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"bindings":[]}`))
	}))
	defer server.Close()
	dir, err := os.MkdirTemp("", "uds-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket, ca, token := filepath.Join(dir, "a"), filepath.Join(dir, "ca"), filepath.Join(dir, "token")
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	write(token, []byte("before"))
	agent, err := NewAgent(server.URL, token, ca)
	if err != nil {
		t.Fatal(err)
	}
	naming := new(fakeNaming)
	agent.Registration = &Registration{Client: naming, UID: "uid1", IP: "10.20.1.1", Group: "DEFAULT_GROUP"}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	done := make(chan error, 1)
	go func() { done <- agent.Serve(ctx, socket) }()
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
	call := func(data string, expect codes.Code) {
		t.Helper()
		in := new(structpb.Struct)
		if err := in.UnmarshalJSON([]byte(data)); err != nil {
			t.Fatal(err)
		}
		out := new(structpb.Struct)
		err := conn.Invoke(ctx, "/dubbo.platform.v1.Workload/Sync", in, out, grpc.WaitForReady(true))
		if err == nil && out.Fields["revisionSupport"].GetBoolValue() != rotated.Load() {
			t.Fatal("agent did not negotiate revision support with controller")
		}
		if status.Code(err) != expect {
			t.Fatalf("got %v, expected %v", err, expect)
		}
	}
	const ready = `{"application":"inventory","port":50051,"providers":[{"interface":"org.demo.Inventory","protocol":"tri","group":"","version":""}],"started":true,"ready":true,"references":[]}`
	call(`{"application":"inventory","port":50051,"ip":"10.0.0.5"}`, codes.InvalidArgument)
	call(ready, codes.OK)
	client := wire.NewWorkloadClient(conn)
	req := &wire.SyncRequest{Application: "inventory", Port: 50051, Started: true, Ready: true,
		Served:    &wire.Calls{Successful: 9007199254740993},
		Providers: []*wire.Contract{{InterfaceName: "org.demo.Inventory", Protocol: "tri"}}}
	if out, err := client.Sync(ctx, req); err != nil || !out.GetComplete() || out.MetadataProtocol != "" || len(out.Bindings) != 0 {
		t.Fatalf("unexpected v2 response with old controller %v, %v", out, err)
	}
	if _, err := client.Sync(ctx, &wire.SyncRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid v2 declaration accepted %v", err)
	}
	if err := CheckReady(ctx, socket); err != nil || naming.registered.Load() != 1 {
		t.Fatal("not ready or registered twice", err)
	}
	unavailable.Store(true)
	call(ready, codes.Unavailable)
	if !agent.Ready() || naming.withdrawn.Load() != 0 {
		t.Fatal("short outage revoked an active lease")
	}
	unavailable.Store(false)
	rotated.Store(true)
	if _, err := client.Sync(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected v2 identity rejection %v", err)
	}
	call(ready, codes.PermissionDenied)
	if agent.Ready() || naming.withdrawn.Load() != 1 {
		t.Fatal("revoked identity remained ready or registered")
	}
	write(token, []byte("after\n"))
	call(ready, codes.OK)
	if out, err := client.Sync(ctx, req); err != nil || out.GetMetadataProtocol() != RevisionProtocol {
		t.Fatalf("v2 failed to negotiate after rotation %v, %v", out, err)
	}
	if !agent.Ready() {
		t.Fatal("token rotation did not recover")
	}
	call(`{"application":"inventory","port":50051,"stopping":true,"providers":[],"references":[]}`, codes.OK)
	if agent.Ready() || naming.withdrawn.Load() != naming.registered.Load() {
		t.Fatal("registration leak")
	}
}

func TestRevisionRequiresReadyProvider(t *testing.T) {
	const start = `{"application":"inventory","port":50051,"providers":[{"interface":"org.demo.Inventory","protocol":"tri"}],"started":true,`
	const incarnation = `"incarnation":"b15f6a0d-fc31-4153-801d-fb3af963cbb0",`
	const rev = `"metadataRevision":"391fa766d3b4118fce61a86c03a37555"}`
	for _, body := range []string{start + rev, start + incarnation + rev, start + `"ready":true,` + rev, start + incarnation + `"ready":true,"metadataRevision":"0"}`} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Fatal("invalid revision accepted", body)
		}
	}
	if _, err := Parse([]byte(start + incarnation + `"ready":true,` + rev)); err != nil {
		t.Fatal(err)
	}
}

func TestMappingCandidatesRequireAReferencedInterfaceAndCanonicalApplications(t *testing.T) {
	const prefix = `{"application":"cart","port":50051,"started":true,"references":[{"interface":"demo.Inventory","protocol":"tri"}],"mappingCandidates":`
	for _, input := range []string{`{"demo.Other":["inventory"]}`, `{"demo.Inventory":[]}`, `{"demo.Inventory":["stock","blue"]}`, `{"demo.Inventory":["blue","blue"]}`, `{"demo.Inventory":["tri://untrusted:50051"]}`} {
		if _, err := Parse([]byte(prefix + input + "}")); err == nil {
			t.Fatalf("accepted bad mapping %s", input)
		}
	}
	if _, err := Parse([]byte(prefix + `{"demo.Inventory":["blue","stock"]}}`)); err != nil {
		t.Fatal(err)
	}
}
