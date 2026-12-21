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
	stdctx "context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/config/app"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/counter"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/discovery"
	"github.com/apache/dubbo-admin/pkg/core/lock"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
	"github.com/apache/dubbo-admin/pkg/core/versioning"
	"github.com/apache/dubbo-admin/pkg/mcp/availability"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type mcpServiceTestRouter struct {
	stores map[coremodel.ResourceKind]store.ResourceStore
}

func (r mcpServiceTestRouter) ResourceRoute(resource coremodel.Resource) (store.ResourceStore, error) {
	return r.ResourceKindRoute(resource.ResourceKind())
}

func (r mcpServiceTestRouter) ResourceKindRoute(kind coremodel.ResourceKind) (store.ResourceStore, error) {
	resourceStore, ok := r.stores[kind]
	if !ok {
		return nil, errors.New("resource store not configured")
	}
	return resourceStore, nil
}

type mcpServiceTestContext struct {
	stores          map[coremodel.ResourceKind]store.ResourceStore
	resourceManager manager.ResourceManager
	syncState       *discovery.SyncState
	live            *availability.LiveServiceIndex
}

var _ consolectx.Context = (*mcpServiceTestContext)(nil)

func (c *mcpServiceTestContext) MCPAvailability() *availability.LiveServiceIndex { return c.live }

func (c *mcpServiceTestContext) ResourceManager() manager.ResourceManager {
	return c.resourceManager
}

func (*mcpServiceTestContext) CounterManager() counter.CounterManager {
	return nil
}

func (*mcpServiceTestContext) Config() app.AdminConfig {
	return app.AdminConfig{}
}

func (*mcpServiceTestContext) AppContext() stdctx.Context {
	return stdctx.Background()
}

func (*mcpServiceTestContext) LockManager() lock.Lock {
	return nil
}

func (*mcpServiceTestContext) RuleVersioning() *versioning.Service {
	return nil
}

func (c *mcpServiceTestContext) DiscoverySyncState(string) discovery.SyncState {
	if c.syncState != nil {
		return *c.syncState
	}
	return discovery.SyncState{InitialSyncComplete: true, Healthy: true}
}

func newMCPServiceTestContext(t *testing.T, unavailable bool) (*mcpServiceTestContext, *meshresource.MCPServerResource) {
	t.Helper()
	kinds := []coremodel.ResourceKind{
		meshresource.MCPServerKind,
		meshresource.MCPCredentialKind,
		meshresource.ServiceProviderMetadataKind,
		meshresource.RPCInstanceKind,
		meshresource.RPCInstanceMetadataKind,
	}
	stores := make(map[coremodel.ResourceKind]store.ResourceStore, len(kinds))
	for _, kind := range kinds {
		resourceStore := memory.NewMemoryResourceStore(kind)
		require.NoError(t, resourceStore.Init(nil))
		stores[kind] = resourceStore
	}
	resources := manager.NewResourceManager(mcpServiceTestRouter{stores: stores}, nil)

	provider := meshresource.NewServiceProviderMetadataResourceWithAttributes("provider-1", "mesh-1")
	provider.Spec = &meshproto.ServiceProviderMetadata{
		ServiceName:     "com.example.OrderService",
		ProviderAppName: "orders-app",
		Methods: []*meshproto.Method{
			{Name: "run", ReturnType: "void"},
			{Name: "getOrder", ParameterTypes: []string{"java.lang.String"}, ReturnType: "void"},
			{Name: "getMember", ParameterTypes: []string{"java.lang.String"}, ReturnType: "void"},
		},
	}
	require.NoError(t, stores[meshresource.ServiceProviderMetadataKind].Add(provider))

	instance := meshresource.NewRPCInstanceResourceWithAttributes("instance-1", "mesh-1")
	instance.Spec = &meshproto.RPCInstance{
		AppName:   "orders-app",
		Revision:  "r1",
		Protocol:  "tri",
		Endpoints: []*meshproto.Endpoint{{Protocol: "tri"}},
	}
	if unavailable {
		instance.Spec.UnregisterTime = "down"
	}
	require.NoError(t, stores[meshresource.RPCInstanceKind].Add(instance))

	metadata := meshresource.NewRPCInstanceMetadataResourceWithAttributes("orders-app@r1", "mesh-1")
	metadata.Spec = &meshproto.RPCInstanceMetadata{App: "orders-app", Revision: "r1", Services: map[string]*meshproto.ServiceInfo{
		"com.example.OrderService:tri": {Name: "com.example.OrderService", Protocol: "tri"},
	}}
	require.NoError(t, stores[meshresource.RPCInstanceMetadataKind].Add(metadata))

	server := meshresource.NewMCPServerResourceWithAttributes("server-1", "mesh-1")
	server.Spec = &meshproto.MCPServer{
		Draft: &meshproto.MCPServerSnapshot{
			Description: "orders tools",
			Tools: []*meshproto.MCPToolBinding{{
				ToolId:      "00000000-0000-0000-0000-000000000001",
				ToolName:    "run",
				Description: "Run the order operation",
				Operation: &meshproto.MCPOperation{
					ServiceName: "com.example.OrderService",
					MethodName:  "run",
					Protocol:    "dubbo",
				},
			}},
		},
		Published: &meshproto.MCPPublishedSnapshot{
			Revision: 7,
			Snapshot: &meshproto.MCPServerSnapshot{Description: "published"},
		},
	}
	require.NoError(t, stores[meshresource.MCPServerKind].Add(server))
	return &mcpServiceTestContext{resourceManager: resources, stores: stores}, server
}

func TestCreateMCPServerValidatesNameBeforeStorage(t *testing.T) {
	ctx, _ := newMCPServiceTestContext(t, false)
	create := func(name string) (*meshresource.MCPServerResource, error) {
		return CreateMCPServer(ctx, &model.MCPServerCreateReq{
			Mesh: "mesh-1", Name: name, Draft: &meshproto.MCPServerSnapshot{Description: "Orders"},
		})
	}
	for _, name := range []string{"", ".", "..", "-abc", "a/b", "a%2Fb", "a b", " a", "a\n", "a?b", "a#b", strings.Repeat("a", 129)} {
		_, err := create(name)
		var invalid bizerror.Error
		require.ErrorAs(t, err, &invalid, name)
		require.Equal(t, bizerror.InvalidArgument, invalid.Code(), name)
	}
	servers, err := ListMCPServers(ctx, "mesh-1")
	require.NoError(t, err)
	require.Len(t, servers, 1) // Only the initial fixture.
	for _, name := range []string{"1", "Orders.v1_A-2", strings.Repeat("a", 128)} {
		server, err := create(name)
		require.NoError(t, err)
		require.Equal(t, name, server.Name)
	}
}

func TestMCPValidationResult(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		result, err := mcpValidationResult(nil, "")
		require.NoError(t, err)
		require.True(t, result.Valid)
		require.Empty(t, result.Errors)
		require.NotNil(t, result.Errors)
		require.Empty(t, result.Warnings)
		require.NotNil(t, result.Warnings)
	})

	t.Run("invalid draft", func(t *testing.T) {
		result, err := mcpValidationResult(
			bizerror.New(bizerror.InvalidArgument, "tool description is required"),
			"tool-1",
		)
		require.NoError(t, err)
		require.False(t, result.Valid)
		require.Equal(t, "InvalidArgument", result.Errors[0].Code)
		require.Equal(t, "tool description is required", result.Errors[0].Message)
		require.Equal(t, "tool-1", result.Errors[0].ToolID)
	})

	t.Run("infrastructure failure", func(t *testing.T) {
		failure := errors.New("store unavailable")
		result, err := mcpValidationResult(failure, "tool-1")
		require.Nil(t, result)
		require.ErrorIs(t, err, failure)
	})
}

func TestMCPProtocolValidation(t *testing.T) {
	t.Run("confirmed incompatibility is an error and preserves published snapshot", func(t *testing.T) {
		ctx, server := newMCPServiceTestContext(t, false)

		_, err := PublishMCPServer(ctx, "mesh-1", "server-1", &model.MCPPublishReq{
			ExpectedResourceVersion: server.ResourceVersion,
		})
		require.Error(t, err)
		var validationError bizerror.Error
		require.ErrorAs(t, err, &validationError)
		require.Equal(t, bizerror.InvalidArgument, validationError.Code())

		stored, err := GetMCPServerInMesh(ctx, "mesh-1", "server-1")
		require.NoError(t, err)
		require.Equal(t, server.ResourceVersion, stored.ResourceVersion)
		require.Equal(t, int64(7), stored.Spec.Published.Revision)
		require.Equal(t, "published", stored.Spec.Published.Snapshot.Description)
	})

	t.Run("unavailable provider is a warning and remains publishable", func(t *testing.T) {
		ctx, server := newMCPServiceTestContext(t, true)
		ctx.live = availability.NewLiveServiceIndex(0)
		validation, err := ValidateMCPServer(ctx, "mesh-1", "server-1")
		require.NoError(t, err)
		require.True(t, validation.Valid)
		require.Empty(t, validation.Errors)
		require.Len(t, validation.Warnings, 1)
		require.Equal(t, "NoAvailableProvider", validation.Warnings[0].Code)
		beforePublish := time.Now()

		published, err := PublishMCPServer(ctx, "mesh-1", "server-1", &model.MCPPublishReq{
			ExpectedResourceVersion: server.ResourceVersion,
		})
		require.NoError(t, err)
		require.NotEqual(t, server.ResourceVersion, published.ResourceVersion)
		require.Equal(t, int64(8), published.Spec.Published.Revision)
		require.Equal(t, validation.Warnings, published.Warnings)
		tools := published.Spec.Published.Snapshot.Tools
		firstRequest := availability.Snapshot{Now: time.Now().Add(time.Minute + time.Second), Sync: ctx.DiscoverySyncState(server.Mesh)}
		state := ctx.live.ToolStates(server.Mesh, tools, firstRequest)[tools[0].ToolId]
		require.False(t, state.InactiveSince.Before(beforePublish), "validation must not start the grace period")
		require.False(t, ctx.live.Visible(state, firstRequest.Now), "publication starts the grace period before the first request")
	})

	t.Run("missing revision metadata leaves protocol evidence incomplete", func(t *testing.T) {
		ctx, server := newMCPServiceTestContext(t, false)
		metadata := ctx.stores[meshresource.RPCInstanceMetadataKind]
		require.NoError(t, metadata.Delete(metadata.List()[0]))
		validation, err := ValidateMCPServer(ctx, server.Mesh, server.Name)
		require.NoError(t, err)
		require.True(t, validation.Valid)
		require.Len(t, validation.Warnings, 1)
		require.Equal(t, "ProtocolEvidenceIncomplete", validation.Warnings[0].Code)
		published, err := PublishMCPServer(ctx, server.Mesh, server.Name, &model.MCPPublishReq{
			ExpectedResourceVersion: server.ResourceVersion,
		})
		require.NoError(t, err)
		require.Equal(t, validation.Warnings, published.Warnings)
	})

	t.Run("initial synchronization and discovery outage are warnings", func(t *testing.T) {
		for _, state := range []discovery.SyncState{
			{InitialSyncComplete: false, Healthy: true},
			{InitialSyncComplete: true, Healthy: false},
		} {
			ctx, server := newMCPServiceTestContext(t, false)
			ctx.syncState = &state
			validation, err := ValidateMCPServer(ctx, "mesh-1", "server-1")
			require.NoError(t, err)
			require.True(t, validation.Valid)
			require.Equal(t, "DiscoveryIncomplete", validation.Warnings[0].Code)

			published, err := PublishMCPServer(ctx, "mesh-1", "server-1", &model.MCPPublishReq{
				ExpectedResourceVersion: server.ResourceVersion,
			})
			require.NoError(t, err)
			require.Equal(t, validation.Warnings, published.Warnings)
		}
	})
}

func TestMCPCredentialViewDoesNotExposeSecretHash(t *testing.T) {
	credential := meshresource.NewMCPCredentialResourceWithAttributes("credential-1", "mesh-1")
	credential.ResourceVersion = "3"
	credential.Spec = &meshproto.MCPCredential{
		ServerId: "server-1", DisplayName: "automation", SecretHash: "sha256:sensitive",
		Status: "active",
	}
	view := credentialView(credential)
	data, err := json.Marshal(MCPCredentialToken{Credential: view, Token: "mcp_one-time"})
	require.NoError(t, err)
	require.NotContains(t, string(data), "sha256:sensitive")
	require.NotContains(t, string(data), "secretHash")
	require.Contains(t, string(data), `"resourceVersion":"3"`)
}

type countingMetadataStore struct {
	store.ResourceStore
	reads     int
	rows      int
	afterRead func()
}

func (s *countingMetadataStore) ListByIndexes(conditions []index.IndexCondition) ([]coremodel.Resource, error) {
	s.reads++
	items, err := s.ResourceStore.ListByIndexes(conditions)
	s.rows += len(items)
	if s.afterRead != nil {
		s.afterRead()
	}
	return items, err
}

func orderTool(method, alias string) *meshproto.MCPToolBinding {
	tool := &meshproto.MCPToolBinding{
		ToolName: "query_order", Description: "Look up an order",
		Operation: &meshproto.MCPOperation{ServiceName: "com.example.OrderService", MethodName: method, Protocol: "tri", ParameterTypes: []string{"java.lang.String"}},
	}
	if alias != "" {
		tool.Parameters = []*meshproto.MCPParameterBinding{{Position: 0, Alias: alias, Description: "Lookup ID"}}
	}
	return tool
}

func TestMCPToolBindingsSurviveFirstPublishAndRebind(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, true)
	updated, tool, err := CreateMCPTool(ctx, server.Mesh, server.Name, &model.MCPToolReq{
		ExpectedResourceVersion: server.ResourceVersion, Tool: orderTool("getOrder", "orderId"),
	})
	require.NoError(t, err)
	require.Equal(t, "orderId", tool.Parameters[0].Alias)
	require.Equal(t, "Lookup ID", tool.Parameters[0].Description)

	unrelated := meshresource.NewServiceProviderMetadataResourceWithAttributes("unrelated", server.Mesh)
	unrelated.Spec = &meshproto.ServiceProviderMetadata{ServiceName: "com.example.OtherService"}
	require.NoError(t, ctx.stores[meshresource.ServiceProviderMetadataKind].Add(unrelated))
	counts := &countingMetadataStore{ResourceStore: ctx.stores[meshresource.ServiceProviderMetadataKind]}
	ctx.stores[meshresource.ServiceProviderMetadataKind] = counts
	validation, err := ValidateMCPServer(ctx, server.Mesh, server.Name)
	require.NoError(t, err)
	require.True(t, validation.Valid)
	require.Equal(t, 1, counts.reads)
	published, err := PublishMCPServer(ctx, server.Mesh, server.Name, &model.MCPPublishReq{ExpectedResourceVersion: updated.ResourceVersion})
	require.NoError(t, err)
	require.Equal(t, 2, counts.reads)
	require.Equal(t, 2, counts.rows, "two methods of one service should not load unrelated definitions")
	props := published.Spec.Published.Snapshot.Tools[1].InputSchema.AsMap()["properties"].(map[string]any)
	require.Contains(t, props, "orderId")
	require.Equal(t, "Lookup ID", props["orderId"].(map[string]any)["description"])
	require.NotContains(t, props, "arg0")

	updated, rebound, err := UpdateMCPTool(ctx, server.Mesh, server.Name, tool.ToolId, &model.MCPToolReq{
		ExpectedResourceVersion: published.ResourceVersion, Tool: orderTool("getMember", "userId"),
	})
	require.NoError(t, err)
	require.Equal(t, tool.ToolId, rebound.ToolId)
	require.Equal(t, "userId", rebound.Parameters[0].Alias)
	require.Equal(t, "orderId", updated.Spec.Published.Snapshot.Tools[1].Parameters[0].Alias)
	_, defaulted, err := UpdateMCPTool(ctx, server.Mesh, server.Name, tool.ToolId, &model.MCPToolReq{
		ExpectedResourceVersion: updated.ResourceVersion, Tool: orderTool("getOrder", ""),
	})
	require.NoError(t, err)
	require.Equal(t, "arg0", defaulted.Parameters[0].Alias)
}

func TestMCPInvalidBindingsLeaveDraftIntact(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, true)
	for _, bindings := range [][]*meshproto.MCPParameterBinding{
		{}, {{Position: 1, Alias: "wrongPosition"}}, {{Alias: " "}}, {{Alias: "a"}, {Alias: "b"}},
	} {
		tool := orderTool("getOrder", "")
		tool.Parameters = bindings
		_, _, err := CreateMCPTool(ctx, server.Mesh, server.Name, &model.MCPToolReq{ExpectedResourceVersion: server.ResourceVersion, Tool: tool})
		require.Error(t, err)
	}
	stored, err := GetMCPServerInMesh(ctx, server.Mesh, server.Name)
	require.NoError(t, err)
	require.Equal(t, server.ResourceVersion, stored.ResourceVersion)
	require.Len(t, stored.Spec.Draft.Tools, 1)
}

func TestMCPDraftDistinguishesOmittedAndEmptyBindings(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, false)
	tool := orderTool("getOrder", "")
	tool.ToolId = server.Spec.Draft.Tools[0].ToolId
	tool.Parameters = []*meshproto.MCPParameterBinding{}
	draft := &meshproto.MCPServerSnapshot{Description: "Orders", Tools: []*meshproto.MCPToolBinding{tool}}
	_, err := CreateMCPServer(ctx, &model.MCPServerCreateReq{Mesh: server.Mesh, Name: "orders", Draft: draft})
	require.ErrorContains(t, err, "parameter binding count")
	req := &model.MCPDraftReq{ExpectedResourceVersion: server.ResourceVersion, Draft: draft}
	_, err = ReplaceMCPDraft(ctx, server.Mesh, server.Name, req)
	require.ErrorContains(t, err, "parameter binding count")
	tool.Parameters = nil
	saved, err := ReplaceMCPDraft(ctx, server.Mesh, server.Name, req)
	require.NoError(t, err)
	require.Equal(t, "arg0", saved.Spec.Draft.Tools[0].Parameters[0].Alias)
	require.Nil(t, tool.Parameters, "the submitted draft must not be modified")
}

func TestMCPPublishRequiresConsistentDiscovery(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, false)
	ctx.syncState = &discovery.SyncState{InitialSyncComplete: true, Healthy: true}
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	reader := &countingMetadataStore{ResourceStore: providers}
	ctx.stores[meshresource.ServiceProviderMetadataKind] = reader
	req := &model.MCPPublishReq{ExpectedResourceVersion: server.ResourceVersion}

	// The old provider only supports tri. Once it disappears, the method
	// definition disappears too. Neither view permits a dubbo publication.
	reader.afterRead = func() {
		reader.afterRead = nil
		require.NoError(t, providers.Delete(providers.List()[0]))
		instances := ctx.stores[meshresource.RPCInstanceKind]
		require.NoError(t, instances.Delete(instances.List()[0]))
		ctx.syncState.Generation += 2
	}
	_, err := PublishMCPServer(ctx, server.Mesh, server.Name, req)
	require.ErrorContains(t, err, "no provider definition")
	require.Equal(t, 2, reader.reads)

	// Continuous changes must not cause unbounded reads or replace the release.
	reader.reads = 0
	reader.afterRead = func() { ctx.syncState.Generation += 2 }
	_, err = PublishMCPServer(ctx, server.Mesh, server.Name, req)
	var failure bizerror.Error
	require.ErrorAs(t, err, &failure)
	require.Equal(t, bizerror.DiscoveryError, failure.Code())
	require.Equal(t, 2, reader.reads)
	stored, err := GetMCPServerInMesh(ctx, server.Mesh, server.Name)
	require.NoError(t, err)
	require.Equal(t, server.ResourceVersion, stored.ResourceVersion)
	require.Equal(t, int64(7), stored.Spec.Published.Revision)
}

func TestMCPPublishReportsFreshWarnings(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, false)
	draft := server.Spec.Draft
	draft.Tools[0].Operation.Protocol = "tri"
	current, err := ReplaceMCPDraft(ctx, server.Mesh, server.Name, &model.MCPDraftReq{ExpectedResourceVersion: server.ResourceVersion, Draft: draft})
	require.NoError(t, err)
	valid, err := ValidateMCPServer(ctx, server.Mesh, server.Name)
	require.NoError(t, err)
	require.True(t, valid.Valid)
	require.Empty(t, valid.Warnings)
	instances := ctx.stores[meshresource.RPCInstanceKind]
	instance := instances.List()[0].(*meshresource.RPCInstanceResource)
	require.NoError(t, instances.Delete(instance))
	published, err := PublishMCPServer(ctx, server.Mesh, server.Name, &model.MCPPublishReq{ExpectedResourceVersion: current.ResourceVersion})
	require.NoError(t, err)
	payload, err := json.Marshal(model.NewSuccessResp(published))
	require.NoError(t, err)
	var response struct {
		Data struct {
			Warnings []model.MCPValidationIssue
			Metadata struct{ ResourceVersion string }
			Spec     struct{ Published struct{ Revision int64 } }
		}
	}
	require.NoError(t, json.Unmarshal(payload, &response))
	require.Equal(t, published.ResourceVersion, response.Data.Metadata.ResourceVersion)
	require.Equal(t, int64(8), response.Data.Spec.Published.Revision)
	require.Len(t, response.Data.Warnings, 1)
	warning := response.Data.Warnings[0]
	require.Equal(t, "NoAvailableProvider", warning.Code)
	require.NotEmpty(t, warning.Message)
	require.Equal(t, draft.Tools[0].ToolId, warning.ToolID)
	stored, err := GetMCPServerInMesh(ctx, server.Mesh, server.Name)
	require.NoError(t, err)
	data, err := json.Marshal(stored)
	require.NoError(t, err)
	require.NotContains(t, string(data), "warnings")
}

func TestMCPServerValidationIdentifiesBrokenTool(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, true)
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	require.NoError(t, providers.Delete(providers.List()[0]))
	validation, err := ValidateMCPServer(ctx, server.Mesh, server.Name)
	require.NoError(t, err)
	require.False(t, validation.Valid)
	require.Len(t, validation.Errors, 1)
	require.Equal(t, server.Spec.Draft.Tools[0].ToolId, validation.Errors[0].ToolID)
}

func TestMCPStaleVersionPrecedesDraftAndToolValidation(t *testing.T) {
	ctx, server := newMCPServiceTestContext(t, false)
	mesh, name, stale := server.Mesh, server.Name, server.ResourceVersion
	current, err := ReplaceMCPDraft(ctx, mesh, name, &model.MCPDraftReq{ExpectedResourceVersion: stale, Draft: server.Spec.Draft})
	require.NoError(t, err)
	require.NotEqual(t, stale, current.ResourceVersion)
	counts := &countingMetadataStore{ResourceStore: ctx.stores[meshresource.ServiceProviderMetadataKind]}
	ctx.stores[meshresource.ServiceProviderMetadataKind] = counts
	conflict := store.ErrorResourceConflict("", "", "")
	// The current draft cannot be published with the live provider's protocol.
	// That error belongs to the current editor, not the stale requester.
	_, err = PublishMCPServer(ctx, mesh, name, &model.MCPPublishReq{ExpectedResourceVersion: stale})
	assert.ErrorIs(t, err, conflict)
	_, err = ReplaceMCPDraft(ctx, mesh, name, &model.MCPDraftReq{ExpectedResourceVersion: stale, Draft: &meshproto.MCPServerSnapshot{}})
	assert.ErrorIs(t, err, conflict)
	edit := &model.MCPToolReq{ExpectedResourceVersion: stale, Tool: orderTool("missing", "orderId")}
	_, _, err = CreateMCPTool(ctx, mesh, name, edit)
	assert.ErrorIs(t, err, conflict)
	_, _, err = UpdateMCPTool(ctx, mesh, name, "removed", edit)
	assert.ErrorIs(t, err, conflict)
	_, err = DeleteMCPTool(ctx, mesh, name, "removed", stale)
	assert.ErrorIs(t, err, conflict)
	require.Zero(t, counts.reads)
	stored, err := GetMCPServerInMesh(ctx, mesh, name)
	require.NoError(t, err)
	require.Equal(t, current.ResourceVersion, stored.ResourceVersion)
	require.Equal(t, int64(7), stored.Spec.Published.Revision)
}
