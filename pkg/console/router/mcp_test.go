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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	consoleauth "github.com/apache/dubbo-admin/pkg/console/auth"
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
