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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	consoleauth "github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/console/model"
	corediscovery "github.com/apache/dubbo-admin/pkg/core/discovery"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

func TestMCPRouteSurface(t *testing.T) {
	routes := func(cfg *app.MCPConfig) []string {
		t.Helper()
		ctx := &routerRuleAPITestContext{config: routerTestContext{}.Config()}
		ctx.config.MCP = cfg
		engine := gin.New()
		require.NoError(t, InitRouter(engine, ctx))
		var paths []string
		for _, route := range engine.Routes() {
			if strings.Contains(route.Path, "/mcp") {
				paths = append(paths, route.Method+" "+route.Path)
			}
		}
		return paths
	}
	require.Empty(t, routes(nil))
	require.Empty(t, routes(&app.MCPConfig{Enabled: false}))

	enabled := routes(&app.MCPConfig{Enabled: true})
	require.Contains(t, enabled, "POST /api/v1/mcp/servers")
	var runtimeRoutes []string
	for _, route := range enabled {
		if !strings.Contains(route, " /api/v1/mcp/servers") {
			runtimeRoutes = append(runtimeRoutes, route)
		}
	}
	require.ElementsMatch(t, []string{
		"POST /mcp/:mesh/:serverId",
		"GET /mcp/:mesh/:serverId",
		"DELETE /mcp/:mesh/:serverId",
		"GET /.well-known/oauth-protected-resource/mcp/:mesh/:serverId",
	}, runtimeRoutes)
}

func TestMCPManagementRequiresMeshAccess(t *testing.T) {
	servers := memory.NewMemoryResourceStore(meshresource.MCPServerKind)
	require.NoError(t, servers.Init(nil))
	ctx := &routerRuleAPITestContext{
		config: app.AdminConfig{
			Discovery: []*discovery.Config{{ID: "orders"}, {ID: "other"}},
			Platform:  []app.PlatformTarget{{Traditional: "orders", Readers: []string{"local:reader"}, Publishers: []string{"local:owner"}}},
		},
		rm: manager.NewResourceManager(&routerRuleAPITestStoreRouter{stores: map[coremodel.ResourceKind]store.ResourceStore{meshresource.MCPServerKind: servers}}, nil),
	}
	router := gin.New()
	group := router.Group("/api/v1", func(c *gin.Context) {
		if user := c.GetHeader("User"); user != "" {
			consoleauth.PutPrincipalInContext(c, consoleauth.LocalPrincipal(user))
		}
	}, consoleauth.RequireLogin())
	ctx.config.MCP = &app.MCPConfig{Enabled: true}
	registerMCPRoutes(router, group, ctx)
	for _, tt := range []struct {
		user, query string
		status      int
	}{
		{"", "", http.StatusUnauthorized},
		{"reader", "", http.StatusForbidden},
		{"reader", "?mesh=other", http.StatusForbidden},
		{"owner", "?mesh=orders&mesh=other", http.StatusForbidden},
		{"owner", "", http.StatusOK},
	} {
		body := strings.NewReader(`{"mesh":"orders","name":"first","draft":{"description":"Orders"}}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers"+tt.query, body)
		req.Header.Set("User", tt.user)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		require.Equal(t, tt.status, response.Code, tt.user+tt.query)
	}
	require.Len(t, servers.List(), 1)
}

type mcpHTTPContext struct{ *routerRuleAPITestContext }

func (*mcpHTTPContext) DiscoverySyncState(string) corediscovery.SyncState {
	return corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}
}

func TestMCPHTTPPublishWarningsAndVersionConflicts(t *testing.T) {
	stores := make(map[coremodel.ResourceKind]store.ResourceStore)
	for _, kind := range []coremodel.ResourceKind{
		meshresource.MCPServerKind, meshresource.MCPCredentialKind, meshresource.ServiceProviderMetadataKind,
		meshresource.RPCInstanceKind, meshresource.RPCInstanceMetadataKind,
	} {
		s := memory.NewMemoryResourceStore(kind)
		require.NoError(t, s.Init(nil))
		stores[kind] = s
	}
	ctx := &mcpHTTPContext{&routerRuleAPITestContext{
		config: app.AdminConfig{Discovery: []*discovery.Config{{ID: "orders"}}, MCP: &app.MCPConfig{Enabled: true}},
		rm:     manager.NewResourceManager(&routerRuleAPITestStoreRouter{stores: stores}, nil),
	}}
	provider := meshresource.NewServiceProviderMetadataResourceWithAttributes("orders-app", "orders")
	provider.Spec = &meshproto.ServiceProviderMetadata{
		ServiceName: "OrderService",
		Methods:     []*meshproto.Method{{Name: "lookup", ParameterTypes: []string{"java.lang.String"}, ReturnType: "void"}},
	}
	require.NoError(t, stores[meshresource.ServiceProviderMetadataKind].Add(provider))
	router := gin.New()
	group := router.Group("/api/v1", func(c *gin.Context) {
		consoleauth.PutPrincipalInContext(c, consoleauth.LocalPrincipal("owner"))
	}, consoleauth.RequireLogin())
	registerMCPRoutes(router, group, ctx)
	request := func(method, path, body string, status int, code string) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/mcp/servers"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		var resp struct {
			Code string
			Data json.RawMessage
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		if code != "" {
			require.Equal(t, code, resp.Code, w.Body.String())
		}
		return resp.Data
	}

	post := func(path, body string) json.RawMessage {
		t.Helper()
		return request(http.MethodPost, path, body, http.StatusOK, "Success")
	}
	// Reject an unsupported scope spelling rather than publishing without a scope.
	request(http.MethodPost, "", `{"mesh":"orders","name":"support","draft":{"description":"Orders","requiredOauthScopes":["orders.read"]}}`, http.StatusOK, "InvalidArgument")
	var created meshresource.MCPServerResource
	raw := post("", `{"mesh":"orders","name":"support","draft":{"description":"Orders","required_oauth_scopes":["orders.read"]}}`)
	require.NoError(t, json.Unmarshal(raw, &created))
	require.NotEmpty(t, created.ResourceVersion)
	require.Equal(t, []string{"orders.read"}, created.Spec.Draft.RequiredOauthScopes)
	replace := func(field, code string) json.RawMessage {
		return request(http.MethodPut, "/support/draft?mesh=orders", fmt.Sprintf(
			`{"expectedResourceVersion":%q,"draft":{"description":"Orders",%q:["orders.write"]}}`, created.ResourceVersion, field), http.StatusOK, code)
	}
	replace("requiredOauthScopes", "InvalidArgument")
	require.NoError(t, json.Unmarshal(replace("required_oauth_scopes", "Success"), &created))
	require.Equal(t, []string{"orders.write"}, created.Spec.Draft.RequiredOauthScopes)
	const credentials = "/support/credentials?mesh=orders"
	request(http.MethodPost, credentials, `{"displayName":"client","expires_at":"2099-01-01T00:00:00Z"}`, http.StatusOK, "InvalidArgument")
	require.Empty(t, stores[meshresource.MCPCredentialKind].List())
	var issued struct{ Credential model.MCPCredentialView }
	require.NoError(t, json.Unmarshal(post(credentials, `{"displayName":"client","expiresAt":"2099-01-01T00:00:00.75Z"}`), &issued))
	require.Equal(t, "2099-01-01T00:00:00.75Z", issued.Credential.ExpiresAt)

	body := fmt.Sprintf(`{"expectedResourceVersion":%q,"tool":{
		"tool_name":"query_order","description":"Look up an order","read_only_hint":true,"timeout_enabled":true,"timeout_millis":5000,
		"operation":{"service_name":"OrderService","method_name":"lookup","parameter_types":["java.lang.String"],"protocol":"tri"},
		"parameters":[{"position":0,"alias":"orderId","description":"Order to retrieve"}]}}`, created.ResourceVersion)
	request(http.MethodPost, "/support/tools?mesh=orders", strings.Replace(body, "read_only_hint", "readOnlyHint", 1), http.StatusOK, "InvalidArgument")
	var edited struct {
		Server meshresource.MCPServerResource
		Tool   meshproto.MCPToolBinding
	}
	require.NoError(t, json.Unmarshal(post("/support/tools?mesh=orders", body), &edited))
	require.NotEmpty(t, edited.Tool.ToolId)
	require.NotEqual(t, created.ResourceVersion, edited.Server.ResourceVersion)

	edit := strings.Replace(body, created.ResourceVersion, edited.Server.ResourceVersion, 1)
	request(http.MethodPut, "/support/tools/"+edited.Tool.ToolId+"?mesh=orders", strings.Replace(edit, "timeout_millis", "timeoutMillis", 1), http.StatusOK, "InvalidArgument")

	const path = "/support/publish?mesh=orders"
	version := func(v string) string { return fmt.Sprintf(`{"expectedResourceVersion":%q}`, v) }
	request(http.MethodPost, path, version(created.ResourceVersion), http.StatusConflict, "")
	var published model.MCPPublishResult
	require.NoError(t, json.Unmarshal(post(path, version(edited.Server.ResourceVersion)), &published))
	require.NotEmpty(t, published.ResourceVersion)
	require.Equal(t, int64(1), published.Spec.Published.Revision)
	require.Equal(t, []string{"orders.write"}, published.Spec.Published.Snapshot.RequiredOauthScopes)
	require.Len(t, published.Warnings, 1)
	require.Equal(t, "NoAvailableProvider", published.Warnings[0].Code)
	require.Equal(t, edited.Tool.ToolId, published.Warnings[0].ToolID)
	require.NotEmpty(t, published.Warnings[0].Message)
	tool := published.Spec.Published.Snapshot.Tools[0]
	require.True(t, tool.GetReadOnlyHint())
	require.True(t, tool.TimeoutEnabled)
	require.EqualValues(t, 5000, tool.TimeoutMillis)
	binding := tool.Parameters[0]
	require.Equal(t, "orderId", binding.Alias)
	require.Equal(t, "Order to retrieve", binding.Description)

	// Stale requests still report a conflict if the method has disappeared.
	require.NoError(t, stores[meshresource.ServiceProviderMetadataKind].Delete(provider))
	request(http.MethodPost, path, version(edited.Server.ResourceVersion), http.StatusConflict, "")
}
