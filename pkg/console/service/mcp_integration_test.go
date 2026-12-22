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
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/app"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
	"github.com/apache/dubbo-admin/pkg/mcp/repository"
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
	checkMCPServiceRuntime(t, a, b, nil)
}

func TestPostgresMCPServiceRuntimeLifecycle(t *testing.T) {
	dsn := os.Getenv("DUBBO_ADMIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set DUBBO_ADMIN_TEST_POSTGRES_DSN to a disposable PostgreSQL database")
	}
	a, _ := newSQLMCPReplica(t, postgres.Open(dsn), storecfg.Postgres)
	b, pool := newSQLMCPReplica(t, postgres.Open(dsn), storecfg.Postgres)
	checkMCPServiceRuntime(t, a, b, pool)
}

func newSQLMCPReplica(t *testing.T, dialector gorm.Dialector, backend storecfg.Type) (*mcpServiceTestContext, *dbcommon.ConnectionPool) {
	t.Helper()
	ctx, _ := newMCPServiceTestContext(t, false)
	pool, err := dbcommon.NewConnectionPool(dialector, backend, t.Name(), dbcommon.DefaultConnectionPoolConfig())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	for _, kind := range []coremodel.ResourceKind{meshresource.MCPServerKind, meshresource.MCPCredentialKind} {
		s := dbcommon.NewGormStore(kind, t.Name(), pool)
		require.NoError(t, s.Init(nil))
		ctx.stores[kind] = s
	}
	return ctx, pool
}

func checkMCPServiceRuntime(t *testing.T, a, b *mcpServiceTestContext, pool *dbcommon.ConnectionPool) {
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
	var oldKey *MCPCredentialToken
	issue := func() {
		oldKey, err = CreateMCPCredential(a, mesh, name, request)
		require.NoError(t, err)
	}
	if pool == nil {
		issue()
	} else {
		// Replica A issues a key just after B reads its startup snapshot.
		kind := meshresource.MCPCredentialKind
		query := pool.GetDB().Callback().Query()
		require.NoError(t, query.After("gorm:query").Register("test:issue_during_backfill", func(tx *gorm.DB) {
			if tx.Statement.Table == dbcommon.TableNameForKind(kind.ToString()) && oldKey == nil {
				issue()
			}
		}))
		require.NoError(t, dbcommon.NewGormStore(kind, t.Name(), pool).Init(nil))
		require.NoError(t, query.Remove("test:issue_during_backfill"))
		require.NotNil(t, oldKey)
		keys, err := ListMCPCredentials(b, mesh, name)
		require.NoError(t, err)
		require.Len(t, keys, 2)

		// A previous release may already have lost this index. Cascading
		// deletion must still remove the credential from its primary table.
		require.NoError(t, pool.GetDB().Where("resource_kind = ? AND resource_key = ?",
			kind.ToString(), coremodel.BuildResourceKey(mesh, oldKey.Credential.ID)).Delete(&dbcommon.ResourceIndexModel{}).Error)
	}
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
	_, exists, err := b.ResourceManager().GetByKey(meshresource.MCPCredentialKind, coremodel.BuildResourceKey(mesh, oldKey.Credential.ID))
	require.NoError(t, err)
	require.False(t, exists)
	list(mesh, oldKey.Token, http.StatusUnauthorized)
	keys, err := ListMCPCredentials(b, mesh, name)
	require.NoError(t, err)
	require.Empty(t, keys)
	fresh, err := CreateMCPCredential(b, mesh, name, request)
	require.NoError(t, err)
	list(mesh, fresh.Token, http.StatusOK)
	list(otherMesh, otherKey.Token, http.StatusOK)
}

func TestMySQLMCPServerIsolationAndCapacity(t *testing.T) {
	dsn := os.Getenv("DUBBO_ADMIN_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set DUBBO_ADMIN_TEST_MYSQL_DSN to a disposable MySQL database with case-insensitive collation")
	}
	ctx, pool := newSQLMCPReplica(t, mysql.Open(dsn), storecfg.MySQL)
	upper := "Prod-" + uuid.NewString()
	lower := strings.ToLower(upper)
	create := func(mesh, name string) *meshresource.MCPServerResource {
		s, err := CreateMCPServer(ctx, &model.MCPServerCreateReq{Mesh: mesh, Name: name, Draft: &meshproto.MCPServerSnapshot{Description: "Orders"}})
		require.NoError(t, err)
		t.Cleanup(func() {
			if current, err := GetMCPServerInMesh(ctx, mesh, name); err == nil {
				require.NoError(t, DeleteMCPServer(ctx, mesh, name, current.ResourceVersion))
			}
		})
		return s
	}
	first := create(upper, "Orders")
	second := create(lower, "inventory")
	var matched int64
	require.NoError(t, pool.GetDB().Model(&dbcommon.ResourceIndexModel{}).Where("resource_kind = ? AND index_name = ? AND index_value = ?",
		meshresource.MCPServerKind.ToString(), index.ByMeshIndex, lower).Count(&matched).Error)
	require.EqualValues(t, 2, matched, "the test needs a case-insensitive collation")
	servers, err := ListMCPServers(ctx, lower)
	require.NoError(t, err)
	require.Len(t, servers, 1)
	require.Equal(t, "inventory", servers[0].Name)
	key, err := CreateMCPCredential(ctx, upper, first.Name, &model.MCPCredentialCreateReq{DisplayName: "agent"})
	require.NoError(t, err)
	credentials, err := repository.NewCredentials(ctx.ResourceManager())
	require.NoError(t, err)
	for _, tc := range []struct{ mesh, server string }{{lower, first.Name}, {upper, "orders"}} {
		listed, err := credentials.List(tc.mesh, tc.server)
		require.NoError(t, err)
		require.Empty(t, listed)
	}
	_, err = RevokeMCPCredential(ctx, lower, first.Name, key.Credential.ID, key.Credential.ResourceVersion)
	require.Error(t, err)
	if id := strings.ToUpper(key.Credential.ID); id != key.Credential.ID {
		_, err = RevokeMCPCredential(ctx, upper, first.Name, id, key.Credential.ResourceVersion)
		require.Error(t, err)
	}
	repo, err := repository.NewServers(ctx.ResourceManager())
	require.NoError(t, err)
	require.Error(t, repo.Delete(lower, first.Name, first.ResourceVersion))
	keys, err := ListMCPCredentials(ctx, upper, first.Name)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, "active", keys[0].Status)

	// "revoked" is longer than "active". Revocation must still fit if the
	// original credential consumed every byte of the TEXT column.
	active, err := credentials.List(upper, first.Name)
	require.NoError(t, err)
	require.Len(t, active, 1)
	row, err := dbcommon.FromResource(active[0])
	require.NoError(t, err)
	active[0].Spec.DisplayName += strings.Repeat("x", math.MaxUint16-len(row.Data))
	require.NoError(t, ctx.ResourceManager().(manager.ConditionalResourceManager).CompareAndSwap(active[0], active[0].ResourceVersion))
	revoked, err := RevokeMCPCredential(ctx, upper, first.Name, active[0].Name, active[0].ResourceVersion)
	require.NoError(t, err)
	require.Equal(t, "revoked", revoked.Status)

	// The draft alone fits in TEXT but duplicating it in the publication does not.
	initial, err := PublishMCPServer(ctx, lower, second.Name, &model.MCPPublishReq{ExpectedResourceVersion: second.ResourceVersion})
	require.NoError(t, err)
	draft := &meshproto.MCPServerSnapshot{Description: strings.Repeat("订", 12000)}
	edited, err := ReplaceMCPDraft(ctx, lower, second.Name, &model.MCPDraftReq{ExpectedResourceVersion: initial.ResourceVersion, Draft: draft})
	require.NoError(t, err)
	check, err := ValidateMCPServer(ctx, lower, second.Name)
	require.NoError(t, err)
	require.False(t, check.Valid)
	require.Len(t, check.Errors, 1)
	require.Contains(t, check.Errors[0].Message, "65535")
	_, err = PublishMCPServer(ctx, lower, second.Name, &model.MCPPublishReq{ExpectedResourceVersion: edited.ResourceVersion})
	require.ErrorContains(t, err, "65535")
	current, err := GetMCPServerInMesh(ctx, lower, second.Name)
	require.NoError(t, err)
	require.Equal(t, edited.ResourceVersion, current.ResourceVersion)
	require.Equal(t, initial.Spec.Published.Revision, current.Spec.Published.Revision)
	require.Equal(t, "Orders", current.Spec.Published.Snapshot.Description)
}
