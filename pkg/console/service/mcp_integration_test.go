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
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/app"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	mcpruntime "github.com/apache/dubbo-admin/pkg/mcp/runtime"
	"github.com/apache/dubbo-admin/pkg/store/dbcommon"
)

// Interleave the replacement immediately after the service has read its
// parent, before the store starts the dependent write.
type replacingParentManager struct {
	manager.ResourceManager
	manager.ConditionalResourceManager
	manager.DependentResourceManager
	replace func()
}

func (m replacingParentManager) AddWithParent(parent, child coremodel.Resource) error {
	m.replace()
	return m.DependentResourceManager.AddWithParent(parent, child)
}

func TestMCPServiceRuntimeLifecycle(t *testing.T) {
	a, _ := newMCPServiceTestContext(t, false)
	b := &mcpServiceTestContext{resourceManager: manager.NewResourceManager(mcpServiceTestRouter{stores: a.stores}, nil)}
	checkMCPServiceRuntime(t, a, b)
}

func TestPostgresMCPServiceRuntimeLifecycle(t *testing.T) {
	dsn := os.Getenv("DUBBO_ADMIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set DUBBO_ADMIN_TEST_POSTGRES_DSN to a disposable PostgreSQL database")
	}
	replica := func() *mcpServiceTestContext {
		ctx, _ := newMCPServiceTestContext(t, false)
		pool, err := dbcommon.NewConnectionPool(postgres.Open(dsn), storecfg.Postgres, t.Name(), dbcommon.DefaultConnectionPoolConfig())
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		for _, kind := range []coremodel.ResourceKind{meshresource.MCPServerKind, meshresource.MCPCredentialKind} {
			s := dbcommon.NewGormStore(kind, t.Name(), pool)
			require.NoError(t, s.Init(nil))
			ctx.stores[kind] = s
		}
		return ctx
	}
	checkMCPServiceRuntime(t, replica(), replica())
}

func checkMCPServiceRuntime(t *testing.T, a, b *mcpServiceTestContext) {
	t.Helper()
	const mesh = "mesh-1"
	name := "orders-" + uuid.NewString()
	create := func() *meshresource.MCPServerResource {
		server, err := CreateMCPServer(b, &model.MCPServerCreateReq{Mesh: mesh, Name: name, Draft: &meshproto.MCPServerSnapshot{Description: "Orders"}})
		require.NoError(t, err)
		edited, _, err := CreateMCPTool(b, mesh, name, &model.MCPToolReq{ExpectedResourceVersion: server.ResourceVersion, Tool: orderTool("getOrder", "orderId")})
		require.NoError(t, err)
		return edited
	}
	server := create()
	t.Cleanup(func() {
		if current, err := GetMCPServerInMesh(b, mesh, name); err == nil {
			require.NoError(t, DeleteMCPServer(b, mesh, name, current.ResourceVersion))
		}
	})
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, ctx := range []*mcpServiceTestContext{a, b} {
		go func(ctx *mcpServiceTestContext) {
			<-start
			_, err := PublishMCPServer(ctx, mesh, name, &model.MCPPublishReq{ExpectedResourceVersion: server.ResourceVersion})
			results <- err
		}(ctx)
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, store.ErrorResourceConflict("", "", ""))
	current, err := GetMCPServerInMesh(b, mesh, name)
	require.NoError(t, err)
	require.Equal(t, int64(1), current.Spec.Published.Revision)
	engine := gin.New()
	mcpruntime.RegisterRoutes(engine, mcpruntime.NewHandler(b, &app.MCPConfig{Enabled: true}, mcpruntime.Options{}))
	list := func(target, key string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp/"+target+"/"+name, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, want, w.Code)
		if want == http.StatusOK && target != mesh {
			require.Contains(t, w.Body.String(), `"tools":[]`)
			return
		}
		if want == http.StatusOK {
			require.Contains(t, w.Body.String(), "orderId")
			require.Contains(t, w.Body.String(), "Lookup ID")
			require.NotContains(t, w.Body.String(), "arg0")
		}
	}

	// A same-name server in another mesh owns an independent publication and key.
	const otherMesh = "mesh-2"
	other, err := CreateMCPServer(b, &model.MCPServerCreateReq{Mesh: otherMesh, Name: name, Draft: &meshproto.MCPServerSnapshot{Description: "Empty"}})
	require.NoError(t, err)
	t.Cleanup(func() {
		if s, err := GetMCPServerInMesh(b, otherMesh, name); err == nil {
			require.NoError(t, DeleteMCPServer(b, otherMesh, name, s.ResourceVersion))
		}
	})
	_, err = PublishMCPServer(b, otherMesh, name, &model.MCPPublishReq{ExpectedResourceVersion: other.ResourceVersion})
	require.NoError(t, err)
	request := &model.MCPCredentialCreateReq{DisplayName: "support"}
	otherKey, err := CreateMCPCredential(b, otherMesh, name, request)
	require.NoError(t, err)
	list(otherMesh, otherKey.Token, http.StatusOK)
	list(mesh, otherKey.Token, http.StatusUnauthorized)
	key, err := CreateMCPCredential(a, mesh, name, request)
	require.NoError(t, err)
	list(mesh, key.Token, http.StatusOK)
	list(otherMesh, key.Token, http.StatusUnauthorized)
	_, err = RevokeMCPCredential(a, otherMesh, name, key.Credential.ID, key.Credential.ResourceVersion)
	require.Error(t, err)
	list(mesh, key.Token, http.StatusOK)
	_, err = RevokeMCPCredential(a, mesh, name, key.Credential.ID, key.Credential.ResourceVersion)
	require.NoError(t, err)
	list(mesh, key.Token, http.StatusUnauthorized)
	oldKey, err := CreateMCPCredential(a, mesh, name, request)
	require.NoError(t, err)
	list(mesh, oldKey.Token, http.StatusOK)
	rm := a.resourceManager
	a.resourceManager = replacingParentManager{
		ResourceManager: rm, ConditionalResourceManager: rm.(manager.ConditionalResourceManager),
		DependentResourceManager: rm.(manager.DependentResourceManager),
		replace: func() {
			require.NoError(t, DeleteMCPServer(b, mesh, name, current.ResourceVersion))
			other := create()
			require.NotEqual(t, current.UID, other.UID)
			published, err := PublishMCPServer(b, mesh, name, &model.MCPPublishReq{ExpectedResourceVersion: other.ResourceVersion})
			require.NoError(t, err)
			require.Equal(t, []model.MCPValidationIssue{}, published.Warnings)
		},
	}
	stale, err := CreateMCPCredential(a, mesh, name, request)
	require.ErrorIs(t, err, store.ErrorResourceConflict("", "", ""))
	require.Nil(t, stale)
	list(mesh, oldKey.Token, http.StatusUnauthorized)
	keys, err := ListMCPCredentials(b, mesh, name)
	require.NoError(t, err)
	require.Empty(t, keys)
	fresh, err := CreateMCPCredential(b, mesh, name, request)
	require.NoError(t, err)
	list(mesh, fresh.Token, http.StatusOK)
	list(otherMesh, otherKey.Token, http.StatusOK)
}
