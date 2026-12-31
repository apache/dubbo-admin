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

package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	grpcpb "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/reflection"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	appcfg "github.com/apache/dubbo-admin/pkg/config/app"
	auditcfg "github.com/apache/dubbo-admin/pkg/config/audit"
	consolecfg "github.com/apache/dubbo-admin/pkg/config/console"
	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
	logcfg "github.com/apache/dubbo-admin/pkg/config/log"
	versioningcfg "github.com/apache/dubbo-admin/pkg/config/versioning"
	"github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/core/audit"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/versioning"
	memory "github.com/apache/dubbo-admin/pkg/store/memory"
)

type auditContext struct {
	*routerRuleAPITestContext
	recorder audit.AuditService
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dubbo-admin-router-test-logs-")
	if err != nil {
		panic(err)
	}
	// gRPC's global logger is not mutex-protected. Initialize it before the
	// test server starts so channelz logging cannot race with lazy Warnf init.
	cfg := logcfg.DefaultLogConfig()
	cfg.OutputPath = filepath.Join(dir, "dubbo-admin.log")
	logger.Init(cfg)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func newAuditServer(t *testing.T, svc audit.AuditService, port int64) (*gin.Engine, *http.Cookie) {
	t.Helper()
	stores := map[coremodel.ResourceKind]store.ResourceStore{}
	for _, kind := range []coremodel.ResourceKind{
		mesh.AffinityRouteKind, mesh.ScriptRouteKind, mesh.RuleVersionKind,
		mesh.ConditionRouteKind, mesh.TagRouteKind, mesh.DynamicConfigKind,
		mesh.InstanceKind, mesh.RPCInstanceKind, mesh.ServiceProviderMetadataKind,
	} {
		s := memory.NewMemoryResourceStore(kind)
		require.NoError(t, s.Init(nil))
		stores[kind] = s
	}
	instance := mesh.NewInstanceResourceWithAttributes("instance", "mesh")
	instance.Spec.Name = "instance"
	instance.Spec.AppName = "app"
	instance.Spec.Ip = "127.0.0.1"
	instance.Spec.RpcPort = port
	require.NoError(t, stores[mesh.InstanceKind].Add(instance))
	rpc := mesh.NewRPCInstanceResourceWithAttributes(mesh.BuildInstanceResName("app", "127.0.0.1", port), "mesh")
	rpc.Spec.AppName = "app"
	rpc.Spec.Ip = "127.0.0.1"
	rpc.Spec.Endpoints = []*meshproto.Endpoint{{Protocol: "tri", Port: port}}
	require.NoError(t, stores[mesh.RPCInstanceKind].Add(rpc))
	provider := mesh.NewServiceProviderMetadataResourceWithAttributes("provider", "mesh")
	provider.Spec.ServiceName = "grpc.testing.TestService"
	provider.Spec.ProviderAppName = "app"
	provider.Spec.Parameters = map[string]string{"IDL-mode": "IDL"}
	provider.Spec.Methods = []*meshproto.Method{{Name: "UnaryCall", ParameterTypes: []string{"grpc.testing.SimpleRequest"}, ReturnType: "grpc.testing.SimpleResponse"}}
	require.NoError(t, stores[mesh.ServiceProviderMetadataKind].Add(provider))

	storeRouter := &routerRuleAPITestStoreRouter{stores: stores}
	rm := manager.NewResourceManager(storeRouter, &routerRuleAPITestGovernorRouter{governor: &routerRuleAPITestGovernor{stores: stores}})
	ctx := &routerRuleAPITestContext{
		rm: rm,
		config: appcfg.AdminConfig{
			Console: &consolecfg.Config{Auth: &configauth.Config{
				Methods: []string{configauth.MethodPassword}, User: "admin", Password: "secret",
				ExpirationTime: 3600, Providers: map[string]configauth.ProviderConfig{},
			}},
			RuleVersioning: &versioningcfg.Config{MaxVersionsPerRule: 5},
		},
		versioning: versioning.NewService(5, versioning.NewResourceStoreAdapter(stores[mesh.RuleVersionKind])),
	}
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("audit-router-test-secret"))))
	r.Use(auth.SessionMiddleware())
	require.NoError(t, InitRouter(r, auditContext{ctx, svc}))
	login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader("user=admin&password=secret"))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, login)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotEmpty(t, rec.Result().Cookies())
	return r, rec.Result().Cookies()[0]
}

func (c auditContext) AuditService() audit.AuditService { return c.recorder }

// Echo a large JSON document through a reflected unary RPC so both request
// and response contain sensitive fields, including nested values.
type auditEcho struct {
	grpcpb.UnimplementedTestServiceServer
}

func (auditEcho) UnaryCall(_ context.Context, req *grpcpb.SimpleRequest) (*grpcpb.SimpleResponse, error) {
	return &grpcpb.SimpleResponse{Username: req.GetResponseStatus().GetMessage()}, nil
}

func auditRouter(t *testing.T, svc audit.AuditService) (*gin.Engine, *http.Cookie) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := int64(listener.Addr().(*net.TCPAddr).Port)
	server := grpc.NewServer()
	grpcpb.RegisterTestServiceServer(server, auditEcho{})
	reflection.Register(server)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return newAuditServer(t, svc, port)
}

type auditHTTP struct {
	t      *testing.T
	server *httptest.Server
	cookie *http.Cookie
	svc    audit.AuditService
	total  int
}

func (h *auditHTTP) call(method, path, body string) (int, routerRuleAPIResponse) {
	h.t.Helper()
	req, err := http.NewRequest(method, h.server.URL+"/api/v1"+path, strings.NewReader(body))
	require.NoError(h.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", fmt.Sprintf("audit-%d", h.total))
	req.AddCookie(h.cookie)
	resp, err := h.server.Client().Do(req)
	require.NoError(h.t, err)
	defer resp.Body.Close()
	var result routerRuleAPIResponse
	data, err := io.ReadAll(resp.Body)
	require.NoError(h.t, err)
	require.NoError(h.t, json.Unmarshal(data, &result), string(data))
	return resp.StatusCode, result
}

func (h *auditHTTP) check(method, path, body, kind, name, action, status string) audit.AuditEvent {
	t := h.t
	t.Helper()
	code, resp := h.call(method, path, body)
	if status == audit.StatusSuccess {
		require.Equal(t, 200, code)
		require.Equal(t, "Success", resp.Code, path)
	} else {
		require.NotEqual(t, "Success", resp.Code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, h.svc.Flush(ctx))
	_, list := h.call("GET", "/audit/logs?pageSize=100", "")
	require.Equal(t, "Success", list.Code)
	var page struct{ List []audit.AuditEvent }
	require.NoError(t, json.Unmarshal(list.Data, &page))
	require.Len(t, page.List, h.total+1)
	var event audit.AuditEvent
	for _, item := range page.List {
		require.Empty(t, item.AfterSnapshot)
		if item.Action != action || item.ResourceName != name {
			continue
		}
		_, detail := h.call("GET", "/audit/logs/"+item.ID, "")
		event = audit.AuditEvent{}
		require.NoError(t, json.Unmarshal(detail.Data, &event))
		if event.RequestID == fmt.Sprintf("audit-%d", h.total) {
			break
		}
	}
	require.Equal(t, fmt.Sprintf("audit-%d", h.total), event.RequestID)
	require.Equal(t, "local:admin", event.Actor)
	require.Equal(t, "local", event.ActorType)
	require.Equal(t, "127.0.0.1", event.ClientIP)
	require.Equal(t, "mesh", event.Mesh)
	require.Equal(t, kind, event.ResourceKind)
	require.Equal(t, status, event.Status)
	require.False(t, event.OccurredAt.IsZero())
	require.NotContains(t, event.BeforeSnapshot, "sensitive-marker")
	require.NotContains(t, event.AfterSnapshot, "sensitive-marker")
	require.LessOrEqual(t, len(event.AfterSnapshot), auditcfg.Default().MaxSnapshotBytes)
	if status == "success" && (action == "update" || action == "rollback") {
		require.Contains(t, event.BeforeSnapshot, fmt.Sprintf(`"enabled":%t`, action == "update"))
		require.Contains(t, event.AfterSnapshot, fmt.Sprintf(`"enabled":%t`, action == "rollback"))
	}
	if status == audit.StatusFailure {
		require.NotEmpty(t, event.ErrorMessage)
		require.NotContains(t, event.ErrorMessage, "sensitive-marker")
		require.Empty(t, event.AfterSnapshot)
	} else {
		require.Empty(t, event.ErrorMessage)
		if action != "create" && action != "invoke" {
			require.NotEmpty(t, event.BeforeSnapshot)
		}
		if action != "delete" {
			require.NotEmpty(t, event.AfterSnapshot)
		}
		if action == "invoke" {
			require.Greater(t, len(resp.Data), 100*1024)
			require.Contains(t, string(resp.Data), "sensitive-marker")
			require.Equal(t, "testing", event.Module)
			require.Contains(t, event.AfterSnapshot, `"output":"[REDACTED]"`)
			t.Logf("RPC bytes in=%d out=%d audit summary=%s", len(body), len(resp.Data), event.AfterSnapshot)
			require.Contains(t, event.AfterSnapshot, `"input":"[REDACTED]"`)
			require.Contains(t, event.AfterSnapshot, "truncated")
		} else {
			require.Equal(t, "traffic", event.Module)
		}
	}
	t.Logf("%s %s HTTP %d %s -> %s/%s %s, list + detail OK", method, path, code, resp.Code, kind, action, status)
	h.total++
	return event
}

func TestAuditEnableDuplicateConditions(t *testing.T) {
	svc := audit.NewService(audit.NewMemoryRepository(4), *auditcfg.Default())
	defer svc.Close(context.Background())
	r, cookie := newAuditServer(t, svc, 0)
	server := httptest.NewServer(r)
	defer server.Close()
	h := auditHTTP{t: t, server: server, cookie: cookie, svc: svc}
	const path = "/instance/config/trafficDisable?mesh=mesh&appName=demo&instanceIP="
	h.check("POST", "/condition-rule/demo.condition-router?mesh=mesh",
		`{"key":"demo","configVersion":"v3.0","scope":"application","enabled":true,"conditions":["=>host!=127.0.0.1","=>host!=127.0.0.2","=>host != 127.0.0.1"]}`,
		"ConditionRoute", "demo.condition-router", "create", "success")
	e := h.check("PUT", path+"127.0.0.1&trafficDisable=false", "", "Instance", "demo@127.0.0.1", "enable", "success")
	require.JSONEq(t, `{"trafficDisable":true}`, e.BeforeSnapshot)
	require.JSONEq(t, `{"trafficDisable":false}`, e.AfterSnapshot)
	_, enabled := h.call("GET", path+"127.0.0.1", "")
	require.JSONEq(t, e.AfterSnapshot, string(enabled.Data))
	_, other := h.call("GET", path+"127.0.0.2", "")
	require.JSONEq(t, `{"trafficDisable":true}`, string(other.Data))
}

func TestAuditOIDCSubject(t *testing.T) {
	svc := audit.NewService(audit.NewMemoryRepository(4), *auditcfg.Default())
	defer svc.Close(context.Background())
	r, _ := newAuditServer(t, svc, 0)
	provider := strings.Repeat("p", 64)
	prefix := provider + ":" + strings.Repeat("s", 254)
	r.GET("/session/:suffix", func(c *gin.Context) {
		session := sessions.Default(c)
		require.NoError(t, auth.PutPrincipal(session, auth.Principal{
			Subject: prefix + c.Param("suffix"), Username: "demo", AuthType: "oidc", Provider: provider,
		}))
		require.NoError(t, session.Save())
	})
	server := httptest.NewServer(r)
	defer server.Close()
	h := auditHTTP{t: t, server: server, svc: svc}
	for _, suffix := range []string{"a", "b"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", "/session/"+suffix, nil))
		require.NotEmpty(t, rec.Result().Cookies())
		h.cookie = rec.Result().Cookies()[0]
		body := fmt.Sprintf(`{"key":%q,"configVersion":"v3.0","scope":"application","enabled":true}`, suffix)
		_, resp := h.call("POST", "/condition-rule/"+suffix+".condition-router?mesh=mesh", body)
		require.Equal(t, "Success", resp.Code)
	}
	require.NoError(t, svc.Flush(context.Background()))
	for _, suffix := range []string{"a", "b"} {
		actor := prefix + suffix
		code, resp := h.call("GET", "/audit/logs?actor="+url.QueryEscape(actor), "")
		require.Equal(t, http.StatusOK, code)
		var page struct{ List []audit.AuditEvent }
		require.NoError(t, json.Unmarshal(resp.Data, &page))
		require.Len(t, page.List, 1)
		require.Equal(t, actor, page.List[0].Actor)
		_, detail := h.call("GET", "/audit/logs/"+page.List[0].ID, "")
		var e audit.AuditEvent
		require.NoError(t, json.Unmarshal(detail.Data, &e))
		require.Equal(t, actor, e.Actor)
		require.Equal(t, "oidc", e.ActorType)
		require.Equal(t, suffix+".condition-router", e.ResourceName)
	}
	code, _ := h.call("GET", "/audit/logs?actor="+url.QueryEscape(prefix+"ab"), "")
	require.Equal(t, http.StatusBadRequest, code)
}

func TestAuditHTTP(t *testing.T) {
	svc := audit.NewService(audit.NewMemoryRepository(100), *auditcfg.Default())
	defer svc.Close(context.Background())
	auditHTTPContract(t, svc)
}

func auditHTTPContract(t *testing.T, svc audit.AuditService) {
	router, cookie := auditRouter(t, svc)
	server := httptest.NewServer(router)
	defer server.Close()
	h := auditHTTP{t: t, server: server, cookie: cookie, svc: svc}
	for _, rule := range []struct{ path, kind, name, extra string }{
		{"condition-rule", "ConditionRoute", "demo.condition-router", `"conditions":["=>host!=127.0.0.1"]`},
		{"configurator", "DynamicConfig", "demo.configurators", `"configs":[{"side":"provider","parameters":{"password":"sensitive-marker"}}]`},
		{"tag-rule", "TagRoute", "demo.tag-router", `"tags":[{"name":"blue","addresses":["127.0.0.1:20880"]}]`},
		{"affinity-rule", "AffinityRoute", "demo.affinity-router", `"affinityAware":{"key":"region","ratio":50}`},
		{"script-rule", "ScriptRoute", "demo.script-router", `"type":"javascript","script":"return sensitive-marker;"`},
	} {
		base := "/" + rule.path + "/" + rule.name
		version := "v3.0"
		if rule.kind == "AffinityRoute" {
			version = "v3.1"
		}
		body := fmt.Sprintf(`{"key":"demo","scope":"application","configVersion":%q,"enabled":true,%s}`, version, rule.extra)
		h.check("POST", base+"?mesh=mesh", body, rule.kind, rule.name, "create", "success")
		h.check("PUT", base+"?mesh=mesh", strings.Replace(body, "true", "false", 1), rule.kind, rule.name, "update", "success")
		h.check("POST", base+"/versions/1/rollback?mesh=mesh", `{"reason":"restore"}`, rule.kind, rule.name, "rollback", "success")
		h.check("DELETE", base+"?mesh=mesh", "", rule.kind, rule.name, "delete", "success")
		for _, op := range []struct{ method, action string }{{"POST", "create"}, {"PUT", "update"}, {"DELETE", "delete"}} {
			h.check(op.method, "/"+rule.path+"/invalid?mesh=mesh", "{}", rule.kind, "invalid", op.action, "failure")
		}
		h.check("POST", base+"/versions/0/rollback?mesh=mesh", "{}", rule.kind, rule.name, "rollback", "failure")
	}
	toggle := "/instance/config/trafficDisable?mesh=mesh&appName=demo&instanceIP=127.0.0.1&trafficDisable="
	for _, v := range []string{"true", "true", "false", "false", "invalid"} {
		action, status := "disable", "success"
		if v == "false" {
			action = "enable"
		} else if v == "invalid" {
			action, status = "toggle", "failure"
		}
		h.check("PUT", toggle+v, "", "Instance", "demo@127.0.0.1", action, status)
	}
	payload := `{"password":"sensitive-marker","auth":{"token":"sensitive-marker","secret":"sensitive-marker"},"data":"` + strings.Repeat("x", 110000) + `"}`
	invoke := fmt.Sprintf(`{"mesh":"mesh","serviceName":"grpc.testing.TestService","instanceName":"instance","methodName":"UnaryCall","signature":"grpc.testing.SimpleRequest->grpc.testing.SimpleResponse","args":[{"responseStatus":{"message":%q}}],"timeoutMs":3000,"attachments":{"password":"sensitive-marker","token":"sensitive-marker","secret":"sensitive-marker"}}`, payload)
	h.check("POST", "/service/generic/invoke", invoke, "Service", "grpc.testing.TestService", "invoke", "success")
	h.check("POST", "/service/generic/invoke", strings.Replace(invoke, "UnaryCall", "", 1), "Service", "grpc.testing.TestService", "invoke", "failure")
	var recorder audit.AuditRecorder = svc
	require.NoError(t, recorder.Record(context.Background(), audit.AuditEvent{Actor: "agent:ops", ActorType: "agent", Module: "mcp", Action: "invoke", Mesh: "mesh", Status: "success"}))
	require.NoError(t, svc.Flush(context.Background()))
	_, resp := h.call("GET", "/audit/logs?module=mcp&actor=agent:ops", "")
	require.Contains(t, string(resp.Data), "agent:ops")
	t.Log("non-HTTP MCP recorder event retrieved through HTTP")
	var page struct{ List []audit.AuditEvent }
	require.NoError(t, json.Unmarshal(resp.Data, &page))
	require.Len(t, page.List, 1)
	status, _ := h.call("GET", "/audit/logs/"+page.List[0].ID+"?mesh=other", "")
	require.Equal(t, http.StatusNotFound, status)
	for _, query := range []string{"?pageOffset=-1", "?pageSize=0", "?pageSize=101", "?status=bad", "?startTime=bad", "?startTime=2026-01-01T00:00:00Z&endTime=2025-01-01T00:00:00Z", "?mesh=a&mesh=b", "/bad"} {
		status, _ := h.call("GET", "/audit/logs"+query, "")
		require.Equal(t, 400, status)
	}
	status, _ = h.call("GET", "/audit/logs/"+uuid.NewString(), "")
	require.Equal(t, 404, status)
}

type failingRepository struct {
	audit.Repository
	timeout  bool
	attempts chan error
}

func (r failingRepository) Append(ctx context.Context, _ audit.AuditEvent) error {
	err := errors.New("injected audit failure")
	if r.timeout {
		<-ctx.Done()
		err = ctx.Err()
	}
	r.attempts <- err
	return err
}

func TestAuditHTTPFailOpen(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		cfg := auditcfg.Default()
		cfg.WriteTimeout = "25ms"
		repo := failingRepository{audit.NewMemoryRepository(1), timeout, make(chan error, 1)}
		svc := audit.NewService(repo, *cfg)
		router, cookie := auditRouter(t, svc)
		server := httptest.NewServer(router)
		h := auditHTTP{t: t, server: server, svc: svc, cookie: cookie}
		code, response := h.call("POST", "/condition-rule/demo.condition-router?mesh=mesh", `{"key":"demo","configVersion":"v3.0","scope":"application","enabled":true}`)
		require.Equal(t, 200, code)
		require.Equal(t, "Success", response.Code)
		require.NoError(t, svc.Flush(context.Background()))
		select {
		case err := <-repo.attempts:
			t.Logf("HTTP 200 Success with %v", err)
		default:
			t.Fatal("no audit write attempted")
		}
		server.Close()
		require.NoError(t, svc.Close(context.Background()))
	}
}

func TestAuditUnavailable(t *testing.T) {
	r, cookie := auditRouter(t, nil)
	server := httptest.NewServer(r)
	defer server.Close()
	h := auditHTTP{t: t, server: server, cookie: cookie}
	for _, path := range []string{"/audit/logs", "/audit/logs/" + uuid.NewString()} {
		code, _ := h.call("GET", path, "")
		require.Equal(t, http.StatusServiceUnavailable, code)
		resp, err := server.Client().Get(server.URL + "/api/v1" + path)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	}
	code, response := h.call("POST", "/condition-rule/demo.condition-router?mesh=mesh", `{"key":"demo","configVersion":"v3.0","scope":"application","enabled":true}`)
	require.Equal(t, 200, code)
	require.Equal(t, "Success", response.Code)
}
