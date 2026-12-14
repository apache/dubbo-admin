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

package handler

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	"github.com/gin-gonic/gin"
)

func TestPlatformReviewPermissions(t *testing.T) {
	calls := make(chan controller.Operation, 10)
	controllerServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req controller.Operation
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		calls <- req
		w.Write([]byte("{}"))
	}))
	defer controllerServer.Close()
	dir := t.TempDir()
	target := app.PlatformTarget{ID: "a", Namespace: "apps", Endpoint: controllerServer.URL, TokenFile: filepath.Join(dir, "token"), CAFile: filepath.Join(dir, "ca"),
		Approvers: []string{"org:b"}, Publishers: []string{"org:a"}, Rollbackers: []string{"org:c"}, Readers: []string{"org:reader"}}
	if err := os.WriteFile(target.CAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: controllerServer.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target.TokenFile, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	group := engine.Group("/")
	group.Use(func(c *gin.Context) {
		auth.PutPrincipalInContext(c, auth.Principal{Subject: c.GetHeader("Test-Subject")})
	})
	if err := RegisterPlatform(group, []app.PlatformTarget{target}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		subject, path, data string
		allow               bool
	}{
		{"org:a", "publish", "{}", false},
		{"org:a", "submit", "{}", true},
		{"org:a", "submit", `{"rollback":0}`, false},
		{"org:c", "submit", `{"rollback":0}`, true},
		{"org:reader", "review", `{"actor":"org:a","approve":true}`, false},
		{"org:b", "review", `{"actor":"org:a","reviewer":"org:c","approve":true}`, false},
		{"org:b", "review", `{"actor":"org:b","approve":true}`, false},
		{"org:b", "review", `{"actor":"org:revoked","approve":true}`, false},
		{"org:b", "review", `{"actor":"org:a","rollback":true,"approve":true}`, false},
		{"org:b", "review", `{"actor":"org:a","approve":true}`, true},
		{"org:b", "review", `{"actor":"org:c","rollback":true,"approve":true}`, true},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/targets/a/services/blue/"+tc.path, strings.NewReader(tc.data))
		r.Header.Set("Test-Subject", tc.subject)
		r.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(w, r)
		if !tc.allow {
			if w.Code != http.StatusForbidden || len(calls) != 0 {
				t.Fatalf("allowed %+v (HTTP %d)", tc, w.Code)
			}
		} else {
			if w.Code != 200 || len(calls) != 1 {
				t.Fatalf("denied %+v (HTTP %d)", tc, w.Code)
			}
			req := <-calls
			if req.Actor != tc.subject || req.Cluster != "a" || req.Namespace != "apps" || req.Name != "blue" {
				t.Fatal(req)
			}
		}
	}
	target.Approvers = []string{"org:a"}
	if target.Validate() == nil {
		t.Fatal("unreviewable target accepted")
	}
}

func TestLinkedTraditionalRoles(t *testing.T) {
	cfg := app.AdminConfig{
		Discovery: []*discovery.Config{{ID: "old"}, {ID: "zk"}, {ID: "independent"}},
		Platform: []app.PlatformTarget{
			{ID: "east", Traditional: "old", Zookeeper: "zk", Readers: []string{"org:read"}, Publishers: []string{"org:write"}, Rollbackers: []string{"org:undo"}},
			{ID: "west", Publishers: []string{"org:remote"}},
		},
	}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		auth.PutPrincipalInContext(c, auth.Principal{Subject: "org:" + c.GetHeader("Test-Subject")})
	}, TraditionalAccess(cfg))
	for _, path := range []string{"/configurator", "/configurator/versions/1/rollback", "/metadata", "/promQL/query"} {
		engine.Any("/api/v1"+path, func(c *gin.Context) { c.Status(200) })
	}
	for _, tc := range []struct {
		subject, method, path string
		want                  int
	}{
		{"read", "GET", "configurator?mesh=old", 200},
		{"read", "GET", "configurator?mesh=zk", 200},
		{"read", "POST", "configurator?mesh=zk", 403},
		{"write", "POST", "configurator?mesh=zk", 200},
		{"remote", "GET", "configurator?mesh=zk", 403},
		{"read", "POST", "configurator?mesh=old", 403},
		{"write", "POST", "configurator?mesh=old", 200},
		{"write", "POST", "configurator/versions/1/rollback?mesh=old", 403},
		{"undo", "POST", "configurator/versions/1/rollback?mesh=old", 200},
		{"remote", "GET", "configurator?mesh=old", 403},
		{"remote", "GET", "configurator", 403},
		{"remote", "GET", "promQL/query?mesh=independent", 403},
		{"remote", "POST", "configurator?mesh=independent", 200},
		{"remote", "POST", "configurator?mesh=independent&mesh=old", 403},
		{"remote", "POST", "configurator?mesh=west", 403},
		{"remote", "GET", "metadata?mesh=west", 200},
		{"remote", "GET", "metadata?mesh=east", 403},
		{"write", "POST", "configurator", 403},
		{"write", "POST", "configurator?mesh=unknown", 403},
	} {
		r := httptest.NewRequest(tc.method, "/api/v1/"+tc.path, nil)
		r.Header.Set("Test-Subject", tc.subject)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
}
