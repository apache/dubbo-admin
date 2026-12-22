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

package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"dubbo.apache.org/dubbo-go/v3/common/constant"
	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/app"
	configdiscovery "github.com/apache/dubbo-admin/pkg/config/discovery"
	corediscovery "github.com/apache/dubbo-admin/pkg/core/discovery"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
	"github.com/apache/dubbo-admin/pkg/mcp/availability"
	"github.com/apache/dubbo-admin/pkg/mcp/business"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type runtimeTestRouter struct {
	stores map[coremodel.ResourceKind]store.ResourceStore
}

func (r runtimeTestRouter) ResourceRoute(resource coremodel.Resource) (store.ResourceStore, error) {
	return r.ResourceKindRoute(resource.ResourceKind())
}

func (r runtimeTestRouter) ResourceKindRoute(kind coremodel.ResourceKind) (store.ResourceStore, error) {
	resourceStore, ok := r.stores[kind]
	if !ok {
		return nil, errors.New("resource store not configured")
	}
	return resourceStore, nil
}

type runtimeTestContext struct {
	tools           ToolCache
	live            *availability.LiveServiceIndex
	resourceManager manager.ResourceManager
	stores          map[coremodel.ResourceKind]store.ResourceStore
	config          app.AdminConfig
	syncState       corediscovery.SyncState
}

func (c *runtimeTestContext) MCPToolCache() *ToolCache { return &c.tools }

func (c *runtimeTestContext) MCPAvailability() *availability.LiveServiceIndex {
	if c.live == nil {
		c.live = availability.NewLiveServiceIndex(time.Duration(c.config.MCP.InactiveGraceSeconds) * time.Second)
	}
	return c.live
}

func (c *runtimeTestContext) ResourceManager() manager.ResourceManager {
	return c.resourceManager
}

func (c *runtimeTestContext) Config() app.AdminConfig {
	return c.config
}

func (c *runtimeTestContext) DiscoverySyncState(string) corediscovery.SyncState {
	return c.syncState
}

type captureInvoker struct {
	result       any
	mu           sync.Mutex
	calls        int
	args         []any
	registryMode string
}

func (i *captureInvoker) Call(
	_ context.Context,
	_ string,
	_ *configdiscovery.Config,
	registryMode string,
	_ *meshproto.MCPOperation,
	args []any,
	_ time.Duration,
) (any, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.calls++
	i.args = append([]any(nil), args...)
	i.registryMode = registryMode
	if i.result != nil {
		return i.result, nil
	}
	return map[string]any{"ok": true}, nil
}

func (i *captureInvoker) count() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.calls
}

func newRuntimeFixture(t *testing.T, syncState corediscovery.SyncState, withMetadata bool) (*runtimeTestContext, string, *meshresource.MCPCredentialResource) {
	t.Helper()
	return newTypedFixture(t, syncState, withMetadata, "java.lang.String")
}

func newTypedFixture(t *testing.T, syncState corediscovery.SyncState, withMetadata bool, parameterType string) (*runtimeTestContext, string, *meshresource.MCPCredentialResource) {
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
	resources := manager.NewResourceManager(runtimeTestRouter{stores: stores}, nil)

	operation := &meshproto.MCPOperation{
		ServiceName:    "com.example.OrderService",
		MethodName:     "echo",
		ParameterTypes: []string{parameterType},
		Protocol:       "dubbo",
	}
	provider := meshresource.NewServiceProviderMetadataResourceWithAttributes("provider-1", "mesh-1")
	provider.Spec = &meshproto.ServiceProviderMetadata{
		ServiceName: "com.example.OrderService",
		Methods: []*meshproto.Method{{
			Name:           "echo",
			ParameterTypes: []string{parameterType},
			ReturnType:     "void",
		}},
	}
	contract, err := business.ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{provider})
	require.NoError(t, err)
	tool := &meshproto.MCPToolBinding{
		ToolId:            "tool-1",
		ToolName:          "echo",
		Description:       "Echo a value",
		Operation:         operation,
		Parameters:        contract.Parameters,
		InputSchema:       contract.InputSchema,
		InputFingerprint:  contract.InputFingerprint,
		OutputFingerprint: contract.OutputFingerprint,
		RelatedTypes:      contract.RelatedTypes,
		ReturnType:        contract.ReturnType,
	}
	server := meshresource.NewMCPServerResourceWithAttributes("server-1", "mesh-1")
	server.Spec = &meshproto.MCPServer{
		Published: &meshproto.MCPPublishedSnapshot{
			Revision: 1,
			Snapshot: &meshproto.MCPServerSnapshot{
				RequiredOauthScopes: []string{"orders:read"},
				Tools:               []*meshproto.MCPToolBinding{tool},
			},
		},
	}
	require.NoError(t, stores[meshresource.MCPServerKind].Add(server))

	secret := "secret-value"
	digest := sha256.Sum256([]byte(secret))
	credential := meshresource.NewMCPCredentialResourceWithAttributes("credential-1", "mesh-1")
	credential.Spec = &meshproto.MCPCredential{
		ServerId:   "server-1",
		SecretHash: "sha256:" + hex.EncodeToString(digest[:]),
		Status:     "active",
	}
	require.NoError(t, stores[meshresource.MCPCredentialKind].Add(credential))

	if withMetadata {
		require.NoError(t, stores[meshresource.ServiceProviderMetadataKind].Add(provider))
		instance := meshresource.NewRPCInstanceResourceWithAttributes("instance-1", "mesh-1")
		available := true
		instance.Spec = &meshproto.RPCInstance{
			AppName:   "orders-app",
			Revision:  "r1",
			Available: &available,
		}
		require.NoError(t, stores[meshresource.RPCInstanceKind].Add(instance))
		metadata := meshresource.NewRPCInstanceMetadataResourceWithAttributes("orders-app@r1", "mesh-1")
		metadata.Spec = &meshproto.RPCInstanceMetadata{
			App:      "orders-app",
			Revision: "r1",
			Services: map[string]*meshproto.ServiceInfo{
				"com.example.OrderService:dubbo": {
					Name:     "com.example.OrderService",
					Protocol: "dubbo",
				},
			},
		}
		require.NoError(t, stores[meshresource.RPCInstanceMetadataKind].Add(metadata))
	}

	return &runtimeTestContext{
		resourceManager: resources,
		stores:          stores,
		config: app.AdminConfig{
			MCP: &app.MCPConfig{Enabled: true},
			Discovery: []*configdiscovery.Config{{
				ID:   "mesh-1",
				Type: configdiscovery.Mock,
			}},
		},
		syncState: syncState,
	}, "mcp_credential-1." + secret, credential
}

func postMCP(t *testing.T, engine http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postMCPTo(t, engine, "/mcp/mesh-1/server-1", token, body)
}

func postMCPTo(t *testing.T, engine http.Handler, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://example.test"+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	return recorder
}

func initializeMessage() string {
	return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
}

func listToolsMessage() string {
	return `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
}

func decodeJSON(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

func TestStatelessBusinessEndpoint(t *testing.T) {
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{}))
	init := postMCP(t, engine, token, initializeMessage())
	require.Equal(t, http.StatusOK, init.Code)
	require.Empty(t, init.Header().Get("Mcp-Session-Id"))

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		req := httptest.NewRequest(method, "/mcp/mesh-1/server-1", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Mcp-Session-Id", "previous-session")
		resp := httptest.NewRecorder()
		engine.ServeHTTP(resp, req)
		require.Equal(t, http.StatusMethodNotAllowed, resp.Code, method)
		require.Equal(t, http.MethodPost, resp.Header().Get("Allow"))
	}
	require.Equal(t, http.StatusOK, postMCP(t, engine, token, listToolsMessage()).Code)
}

func TestBusinessEndpointAuthenticatesAndScopesAPIKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{
		InitialSyncComplete: true,
		Healthy:             true,
	}, true)
	handler := NewHandler(ctx, ctx.config.MCP, Options{
		Invoker: &captureInvoker{},
		OAuthVerifier: func(context.Context, string, string) (OAuthClaims, error) {
			return OAuthClaims{}, errors.New("OAuth must not handle mcp_ tokens")
		},
	})
	engine := gin.New()
	RegisterRoutes(engine, handler)

	initialize := postMCP(t, engine, token, initializeMessage())
	require.Equal(t, http.StatusOK, initialize.Code)
	require.Equal(t, "dubbo-admin", decodeJSON(t, initialize)["result"].(map[string]any)["serverInfo"].(map[string]any)["name"])

	list := postMCP(t, engine, token, listToolsMessage())
	require.Equal(t, http.StatusOK, list.Code)
	tools := decodeJSON(t, list)["result"].(map[string]any)["tools"].([]any)
	require.Len(t, tools, 1)
	require.Equal(t, "echo", tools[0].(map[string]any)["name"])

	wrongMesh := httptest.NewRequest(http.MethodPost, "http://example.test/mcp/mesh-2/server-1", strings.NewReader(initializeMessage()))
	wrongMesh.Header.Set("Authorization", "Bearer "+token)
	wrongMesh.Header.Set("Content-Type", "application/json")
	wrongMeshResponse := httptest.NewRecorder()
	engine.ServeHTTP(wrongMeshResponse, wrongMesh)
	require.Equal(t, http.StatusUnauthorized, wrongMeshResponse.Code)
	require.Equal(t, "Bearer", wrongMeshResponse.Header().Get("WWW-Authenticate"))
}

func TestBusinessEndpointNeverFallsBackBetweenTokenVerifiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{}, true)
	ctx.config.MCP.PublicBaseURL = "https://mcp.example"
	oauthCalls := 0
	handler := NewHandler(ctx, ctx.config.MCP, Options{
		Invoker: &captureInvoker{},
		OAuthVerifier: func(context.Context, string, string) (OAuthClaims, error) {
			oauthCalls++
			return OAuthClaims{}, errors.New("invalid token")
		},
	})
	engine := gin.New()
	RegisterRoutes(engine, handler)

	mcpToken := "mcp_credential-1.wrong"
	require.Equal(t, http.StatusUnauthorized, postMCP(t, engine, mcpToken, initializeMessage()).Code)
	require.Zero(t, oauthCalls)

	require.Equal(t, http.StatusUnauthorized, postMCP(t, engine, "oauth-token", initializeMessage()).Code)
	require.Equal(t, 1, oauthCalls)

	require.Equal(t, http.StatusOK, postMCP(t, engine, token, initializeMessage()).Code)
}

func TestAnonymousMCPResponsesHidePublicationStateAndIgnoreForwardedHeaders(t *testing.T) {
	ctx, _, _ := newRuntimeFixture(t, corediscovery.SyncState{}, false)
	ctx.config.MCP.PublicBaseURL = "https://mcp.example:8443/"
	ctx.config.MCP.OAuthIssuer = "https://id.example"
	draft := meshresource.NewMCPServerResourceWithAttributes("draft", "mesh-1")
	draft.Spec.Draft = &meshproto.MCPServerSnapshot{Description: "unpublished"}
	require.NoError(t, ctx.ResourceManager().Add(draft))
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: &captureInvoker{}}))
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://untrusted.example"+path, nil)
		req.Header.Set("X-Forwarded-Proto", "http")
		req.Header.Set("X-Forwarded-Host", "untrusted.example")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		return response
	}
	for _, id := range []string{"server-1", "draft", "missing"} {
		path := "/mcp/mesh-1/" + id
		metadataPath := "/.well-known/oauth-protected-resource" + path
		response := request(http.MethodPost, path)
		require.Equal(t, http.StatusUnauthorized, response.Code)
		require.Equal(t, "Unauthorized\n", response.Body.String())
		require.Equal(t, `Bearer resource_metadata="https://mcp.example:8443`+metadataPath+`"`, response.Header().Get("WWW-Authenticate"))
		badKey := postMCPTo(t, engine, path, "mcp_credential-1.invalid", initializeMessage())
		require.Equal(t, response.Code, badKey.Code)
		require.Equal(t, response.Body.String(), badKey.Body.String())
		require.Equal(t, response.Header().Get("WWW-Authenticate"), badKey.Header().Get("WWW-Authenticate"))

		metadata := request(http.MethodGet, metadataPath)
		require.Equal(t, http.StatusOK, metadata.Code)
		require.Equal(t, map[string]any{
			"resource":                 "https://mcp.example:8443" + path,
			"authorization_servers":    []any{"https://id.example"},
			"bearer_methods_supported": []any{"header"},
		}, decodeJSON(t, metadata))
	}
}

type unavailableStore struct {
	store.ResourceStore
	reads int
}

func (s *unavailableStore) GetByKey(string) (any, bool, error) {
	s.reads++
	return nil, false, errors.New("private database table not found")
}

func TestMCPStoreFailuresStayPrivate(t *testing.T) {
	for _, kind := range []coremodel.ResourceKind{meshresource.MCPServerKind, meshresource.MCPCredentialKind} {
		ctx, apiKey, _ := newRuntimeFixture(t, corediscovery.SyncState{}, false)
		failed := &unavailableStore{}
		ctx.stores[kind] = failed
		engine := gin.New()
		RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: &captureInvoker{}}))
		anonymous := postMCP(t, engine, "", initializeMessage())
		require.Equal(t, http.StatusUnauthorized, anonymous.Code)
		require.Equal(t, "Bearer", anonymous.Header().Get("WWW-Authenticate"))
		require.Zero(t, failed.reads)
		if kind == meshresource.MCPServerKind {
			require.Equal(t, http.StatusUnauthorized, postMCP(t, engine, "mcp_credential-1.invalid", initializeMessage()).Code)
		}
		resp := postMCP(t, engine, apiKey, initializeMessage())
		require.Equal(t, http.StatusServiceUnavailable, resp.Code)
		require.Equal(t, "MCP server is unavailable\n", resp.Body.String())
	}
}

func TestBusinessEndpointKeepsToolDuringReturnTypeRollout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const nonStringMap = "java.util.Map<java.lang.Integer,java.lang.String>"
	cases := []struct {
		name          string
		parameterType string
		returnType    string
		types         []*meshproto.Type
		wantCallable  bool
	}{
		{name: "supported return change", parameterType: "java.lang.String", returnType: "java.lang.String", wantCallable: true},
		{
			name:          "unsupported return schema",
			parameterType: "java.lang.String",
			returnType:    nonStringMap,
			types:         []*meshproto.Type{{Type: nonStringMap, Items: []string{"java.lang.Integer", "java.lang.String"}}},
			wantCallable:  true,
		},
		{name: "missing return definition", parameterType: "java.lang.String", returnType: "com.example.Reply", wantCallable: true},
		{name: "input changed", parameterType: "int", returnType: nonStringMap},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{
				InitialSyncComplete: true,
				Healthy:             true,
			}, true)
			provider := meshresource.NewServiceProviderMetadataResourceWithAttributes("provider-new", "mesh-1")
			provider.Spec = &meshproto.ServiceProviderMetadata{
				ServiceName: "com.example.OrderService",
				Methods: []*meshproto.Method{{
					Name:           "echo",
					ParameterTypes: []string{tc.parameterType},
					ReturnType:     tc.returnType,
				}},
				Types: tc.types,
			}
			require.NoError(t, ctx.stores[meshresource.ServiceProviderMetadataKind].Add(provider))
			invoker := &captureInvoker{}
			engine := gin.New()
			RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker}))

			list := postMCP(t, engine, token, listToolsMessage())
			require.Equal(t, http.StatusOK, list.Code)
			tools := decodeJSON(t, list)["result"].(map[string]any)["tools"].([]any)
			call := postMCP(t, engine, token,
				`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":"value"}}}`)
			require.Equal(t, http.StatusOK, call.Code)
			if !tc.wantCallable {
				require.Empty(t, tools)
				require.Zero(t, invoker.count())
				return
			}
			require.Len(t, tools, 1)
			require.Equal(t, "echo", tools[0].(map[string]any)["name"])
			require.NotEqual(t, true, decodeJSON(t, call)["result"].(map[string]any)["isError"])
			require.Equal(t, 1, invoker.count())
		})
	}
}

func TestUnknownAvailabilityKeepsToolListedButDoesNotExecute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{}, false)
	invoker := &captureInvoker{}
	handler := NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker})
	engine := gin.New()
	RegisterRoutes(engine, handler)

	list := postMCP(t, engine, token, listToolsMessage())
	require.Equal(t, http.StatusOK, list.Code)
	tools := decodeJSON(t, list)["result"].(map[string]any)["tools"].([]any)
	require.Len(t, tools, 1)

	call := postMCP(t, engine, token,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":"value"}}}`)
	require.Equal(t, http.StatusOK, call.Code)
	result := decodeJSON(t, call)["result"].(map[string]any)
	require.Equal(t, true, result["isError"])
	require.Contains(t, result["content"].([]any)[0].(map[string]any)["text"], "not-executed")
	require.Zero(t, invoker.count())
}

func TestToolCallUsesPublishedBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{
		InitialSyncComplete: true,
		Healthy:             true,
	}, true)
	invoker := &captureInvoker{}
	handler := NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker})
	engine := gin.New()
	RegisterRoutes(engine, handler)

	call := postMCP(t, engine, token,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":"value"}}}`)
	require.Equal(t, http.StatusOK, call.Code)
	result := decodeJSON(t, call)["result"].(map[string]any)
	require.NotEqual(t, true, result["isError"])
	require.Equal(t, `{"ok":true}`, result["content"].([]any)[0].(map[string]any)["text"])
	require.Equal(t, 1, invoker.count())
	require.Equal(t, []any{"value"}, invoker.args)
}

func TestToolCallUsesCurrentRegistrationMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{
		InitialSyncComplete: true,
		Healthy:             true,
	}, true)
	invoker := &captureInvoker{}
	engine := gin.New()
	now := time.Unix(100, 0)
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker, Now: func() time.Time { return now }}))

	addRegistration := func(mesh, protocol string) *meshresource.RPCInstanceMetadataResource {
		registration := meshresource.NewRPCInstanceMetadataResourceWithAttributes("interface:orders:"+protocol, mesh)
		available := true
		registration.Spec = &meshproto.RPCInstanceMetadata{
			InstanceName: "orders-provider",
			Available:    &available,
			Services: map[string]*meshproto.ServiceInfo{
				"orders": {Name: "com.example.OrderService", Protocol: protocol},
			},
		}
		require.NoError(t, ctx.stores[meshresource.RPCInstanceMetadataKind].Add(registration))
		return registration
	}
	call := func(expectedMode string) {
		t.Helper()
		before := invoker.count()
		response := postMCP(t, engine, token, callEcho)
		require.Equal(t, before+1, invoker.count())
		require.Equal(t, http.StatusOK, response.Code)
		result := decodeJSON(t, response)["result"].(map[string]any)
		require.NotEqual(t, true, result["isError"])
		invoker.mu.Lock()
		defer invoker.mu.Unlock()
		require.Equal(t, expectedMode, invoker.registryMode)
	}

	addRegistration("mesh-2", "dubbo")
	addRegistration("mesh-1", "tri")
	call(constant.RegistryTypeService)
	registration := addRegistration("mesh-1", "dubbo")
	call(constant.RegistryTypeInterface)
	// ZooKeeper can deliver the new address to the SDK before Admin has
	// replaced its snapshot. The first visible call must use the same directory.
	instances := ctx.stores[meshresource.RPCInstanceKind]
	app := instances.List()[0]
	require.NoError(t, instances.Delete(app))
	require.NoError(t, ctx.stores[meshresource.RPCInstanceMetadataKind].Delete(registration))
	require.Equal(t, []string{"echo"}, listedToolNames(t, engine, token))
	now = now.Add(61 * time.Second)
	require.Empty(t, listedToolNames(t, engine, token))
	ctx.syncState.Healthy = false
	require.Equal(t, []string{"echo"}, listedToolNames(t, engine, token))
	call(constant.RegistryTypeInterface)

	// Current application evidence supersedes the old mode, even during a relist.
	require.NoError(t, instances.Add(app))
	call(constant.RegistryTypeService)
	ctx.syncState.Healthy = true
	call(constant.RegistryTypeService)
}

func TestMetadataDigestIgnoresResourceVersionAndOrdering(t *testing.T) {
	id := availability.Identity{Mesh: "mesh-1", ServiceName: "com.example.OrderService"}
	states := map[string]availability.Result{"first": {Identity: id}, "second": {Identity: id}}
	digest := func(resources ...*meshresource.ServiceProviderMetadataResource) string {
		t.Helper()
		groups := groupProviders(states, resources)
		require.Len(t, groups, 1)
		hash, err := groups[id].digest()
		require.NoError(t, err)
		return hash
	}
	first := meshresource.NewServiceProviderMetadataResourceWithAttributes("provider-a", "mesh-1")
	first.ResourceVersion = "1"
	first.Spec = &meshproto.ServiceProviderMetadata{
		ServiceName: "com.example.OrderService",
		Methods:     []*meshproto.Method{{Name: "echo", ReturnType: "void"}},
	}
	second := first.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	second.ResourceVersion = "2"
	second.Name = "provider-b"
	digestA := digest(first, second)
	second.ResourceVersion = "3"
	unrelated := second.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	unrelated.Spec.Group = "other"
	require.Equal(t, digestA, digest(second, unrelated, first))
	second.Spec.Methods[0].ReturnType = "java.lang.String"
	require.NotEqual(t, digestA, digest(first, second))
}

func TestCompileToolRechecksBindingAfterRecreation(t *testing.T) {
	ctx, _, _ := newRuntimeFixture(t, corediscovery.SyncState{}, true)
	handler := NewHandler(ctx, ctx.config.MCP, Options{Invoker: &captureInvoker{}})
	provider := ctx.stores[meshresource.ServiceProviderMetadataKind].List()[0].(*meshresource.ServiceProviderMetadataResource)
	provider.Spec.Methods = append(provider.Spec.Methods, &meshproto.Method{Name: "alternate", ParameterTypes: []string{"java.lang.String"}, ReturnType: "void"})
	metadata := []*meshresource.ServiceProviderMetadataResource{provider}
	server, err := handler.publishedServer("mesh-1", "server-1")
	require.NoError(t, err)
	original := server.Spec.Published.Snapshot.Tools[0]
	compile := func(tool *meshproto.MCPToolBinding) *compiledTool {
		t.Helper()
		result, err := handler.compileTool(server, tool, &providerGroup{definitions: metadata}, ctx.syncState)
		require.NoError(t, err)
		return result
	}
	first := compile(original)
	require.Same(t, first, compile(original))
	replacement := business.CloneTool(original)
	replacement.Operation.MethodName = "alternate"
	contract, err := business.ResolveOperation(server.Mesh, replacement.Operation, nil, metadata)
	require.NoError(t, err)
	replacement.InputFingerprint = contract.InputFingerprint
	replacement.OutputFingerprint = contract.OutputFingerprint
	second := compile(replacement)
	require.Equal(t, "alternate", second.contract.Operation.MethodName)
	require.Equal(t, "echo", first.contract.Operation.MethodName)
	require.Same(t, second, compile(replacement))
	require.Len(t, handler.cache.entries, 1)
}

func TestToolCacheDropsReplacedPublications(t *testing.T) {
	ctx, _, _ := newRuntimeFixture(t, corediscovery.SyncState{Healthy: true, InitialSyncComplete: true}, true)
	h := NewHandler(ctx, ctx.config.MCP, Options{})
	servers := ctx.resourceManager.(manager.ConditionalResourceManager)
	load := func() *meshresource.MCPServerResource {
		t.Helper()
		server, err := h.publishedServer("mesh-1", "server-1")
		require.NoError(t, err)
		return server
	}
	build := func(server *meshresource.MCPServerResource) {
		t.Helper()
		_, err := h.buildServer(server)
		require.NoError(t, err)
	}
	original := load()
	build(original)
	previous := h.cache.get(original.ResourceKey())
	replacement := meshresource.NewMCPServerResourceWithAttributes(original.Name, original.Mesh)
	replacement.Spec = original.Spec
	require.NoError(t, servers.CompareAndDelete(original, original.ResourceVersion))
	require.NoError(t, ctx.resourceManager.Add(replacement))
	current := load()
	require.NotEqual(t, original.UID, current.UID)
	// An old request resumes after we read the replacement, before it
	// compiles its first tool. Only the replacement may populate the cache.
	h.cache.observe(original.ResourceKey(), previous, nil)
	build(original)
	build(current)
	require.Len(t, h.cache.entries, 1)
	active := h.cache.get(current.ResourceKey())
	require.True(t, active.matches(current))
	require.Len(t, active.tools, 1)

	current.Spec.Published.Revision++
	current.Spec.Published.Snapshot.Tools = nil
	require.NoError(t, servers.CompareAndSwap(current, current.ResourceVersion))
	build(load())
	build(original)
	require.Empty(t, h.cache.entries)
}

func TestInactiveGraceUsesRuntimeConfig(t *testing.T) {
	for _, tt := range []struct {
		seconds int32
		grace   time.Duration
	}{{0, time.Minute}, {2, 2 * time.Second}} {
		ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, false)
		ctx.config.MCP.InactiveGraceSeconds = tt.seconds
		now := time.Unix(1000, 0)
		engine := gin.New()
		RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: &captureInvoker{}, Now: func() time.Time { return now }}))
		list := func() []any {
			t.Helper()
			response := postMCP(t, engine, token, listToolsMessage())
			require.Equal(t, http.StatusOK, response.Code)
			return decodeJSON(t, response)["result"].(map[string]any)["tools"].([]any)
		}
		require.Len(t, list(), 1)
		now = now.Add(tt.grace)
		require.Len(t, list(), 1)
		now = now.Add(time.Second)
		require.Empty(t, list())
	}
}

func TestToolCallEncodesHessianResultWithoutRetry(t *testing.T) {
	for _, tt := range []struct {
		value    any
		expected string
		failed   bool
	}{
		{[]any{map[any]any{"order": map[any]any{"id": int64(42)}}}, `[{"order":{"id":42}}]`, false},
		{map[any]any{"1": "one", 1: "two"}, "invocation completed but result encoding failed", true},
	} {
		ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
		invoker := &captureInvoker{result: tt.value}
		engine := gin.New()
		RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker}))
		response := postMCP(t, engine, token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":"value"}}}`)
		require.Equal(t, http.StatusOK, response.Code)
		result := decodeJSON(t, response)["result"].(map[string]any)
		require.Equal(t, tt.failed, result["isError"] == true)
		require.Contains(t, result["content"].([]any)[0].(map[string]any)["text"], tt.expected)
		require.Equal(t, 1, invoker.count())
	}
}

func listedToolNames(t *testing.T, engine *gin.Engine, token string) []string {
	t.Helper()
	res := postMCP(t, engine, token, listToolsMessage())
	require.Equal(t, http.StatusOK, res.Code)
	var names []string
	for _, tool := range decodeJSON(t, res)["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	return names
}

const callEcho = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":"value"}}}`

func TestInactiveToolsShareGraceAndRejectCachedCalls(t *testing.T) {
	ctx, key, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
	now := time.Unix(100, 0)
	invoker := &captureInvoker{}
	engine := func() *gin.Engine {
		router := gin.New()
		RegisterRoutes(router, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker, Now: func() time.Time { return now }}))
		return router
	}
	a, b := engine(), engine()
	instances := ctx.stores[meshresource.RPCInstanceKind]
	instance := instances.List()[0]
	require.NoError(t, instances.Delete(instance))
	require.Equal(t, []string{"echo"}, listedToolNames(t, a, key))
	now = now.Add(30 * time.Second)
	require.Equal(t, []string{"echo"}, listedToolNames(t, b, key))
	now = now.Add(31 * time.Second)
	for _, router := range []*gin.Engine{a, b} {
		require.Empty(t, listedToolNames(t, router, key))
		call := postMCP(t, router, key, callEcho)
		require.Contains(t, call.Body.String(), "not-executed")
		require.Equal(t, true, decodeJSON(t, call)["result"].(map[string]any)["isError"])
		missing := postMCP(t, router, key, strings.Replace(callEcho, "echo", "missing", 1))
		require.Contains(t, missing.Body.String(), "unknown tool")
		require.Equal(t, float64(-32602), decodeJSON(t, missing)["error"].(map[string]any)["code"])
	}
	// Overlapping discovery events in the mesh must not give this
	// continuously inactive tool another grace period on either handler.
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	ctx.stores[meshresource.ServiceProviderMetadataKind] = changingMetadataStore{
		ResourceStore: providers, afterRead: func() { ctx.syncState.Generation += 2 },
	}
	require.Empty(t, listedToolNames(t, a, key))
	ctx.stores[meshresource.ServiceProviderMetadataKind] = providers
	require.Empty(t, listedToolNames(t, b, key))
	require.Contains(t, postMCP(t, b, key, callEcho).Body.String(), "not-executed")
	require.Zero(t, invoker.count())
	require.NoError(t, instances.Add(instance))
	require.Equal(t, []string{"echo"}, listedToolNames(t, b, key))
	require.NotContains(t, postMCP(t, a, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 1, invoker.count())
	require.NoError(t, instances.Delete(instance))
	require.Equal(t, []string{"echo"}, listedToolNames(t, a, key))
}

func TestContractConflictSurvivesDiscoveryOutage(t *testing.T) {
	ctx, key, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
	iv := &captureInvoker{}
	h := NewHandler(ctx, ctx.config.MCP, Options{Invoker: iv})
	engine := gin.New()
	RegisterRoutes(engine, h)
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	original := providers.List()[0].(*meshresource.ServiceProviderMetadataResource)
	server, err := h.publishedServer("mesh-1", "server-1")
	require.NoError(t, err)
	sibling := business.CloneTool(server.Spec.Published.Snapshot.Tools[0])
	sibling.ToolId = "tool-2"
	sibling.ToolName = "other"
	sibling.Operation.ServiceName = "com.example.OtherService"
	other := meshresource.NewServiceProviderMetadataResourceWithAttributes("other", "mesh-1")
	other.Spec = &meshproto.ServiceProviderMetadata{ServiceName: sibling.Operation.ServiceName, Methods: original.Spec.Methods}
	require.NoError(t, providers.Add(other))
	contract, err := business.ResolveOperation(server.Mesh, sibling.Operation, nil, []*meshresource.ServiceProviderMetadataResource{other})
	require.NoError(t, err)
	sibling.InputFingerprint = contract.InputFingerprint
	server.Spec.Published.Snapshot.Tools = append(server.Spec.Published.Snapshot.Tools, sibling)
	require.NoError(t, ctx.resourceManager.(manager.ConditionalResourceManager).CompareAndSwap(server, server.ResourceVersion))
	require.ElementsMatch(t, []string{"other", "echo"}, listedToolNames(t, engine, key))
	changed := original.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	changed.Spec.Methods[0].ParameterTypes = []string{"int"}
	require.NoError(t, providers.Update(changed))
	require.Equal(t, []string{"other"}, listedToolNames(t, engine, key))
	ctx.syncState.Healthy = false
	require.Equal(t, []string{"other"}, listedToolNames(t, engine, key))
	require.NoError(t, providers.Delete(changed))
	second := gin.New()
	RegisterRoutes(second, NewHandler(ctx, ctx.config.MCP, Options{Invoker: iv}))
	require.Equal(t, []string{"other"}, listedToolNames(t, second, key), "a different handler must honor the confirmed conflict")
	require.Equal(t, []string{"other"}, listedToolNames(t, engine, key))
	require.Contains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Zero(t, iv.count())
	require.NoError(t, providers.Add(original))
	require.Equal(t, []string{"other"}, listedToolNames(t, engine, key), "unsynchronized evidence cannot clear a conflict")
	require.Contains(t, postMCP(t, second, key, callEcho).Body.String(), "not-executed")
	require.Zero(t, iv.count())
	ctx.syncState.Healthy = true
	require.ElementsMatch(t, []string{"echo", "other"}, listedToolNames(t, second, key))
	require.ElementsMatch(t, []string{"echo", "other"}, listedToolNames(t, engine, key))
	require.NotContains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 1, iv.count())

	// A conflict in one published revision must not disable a new one.
	require.NoError(t, providers.Update(changed))
	require.Equal(t, []string{"other"}, listedToolNames(t, engine, key))
	ctx.syncState.Healthy = false
	require.NoError(t, providers.Delete(changed))
	server.Spec.Published.Revision++
	require.NoError(t, ctx.resourceManager.(manager.ConditionalResourceManager).CompareAndSwap(server, server.ResourceVersion))
	require.ElementsMatch(t, []string{"echo", "other"}, listedToolNames(t, engine, key))
	require.Contains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 1, iv.count())
}

type changingMetadataStore struct {
	store.ResourceStore
	afterRead func()
}

func (s changingMetadataStore) ListByIndexes(conditions []index.IndexCondition) ([]coremodel.Resource, error) {
	items, err := s.ResourceStore.ListByIndexes(conditions)
	s.afterRead()
	return items, err
}

func TestContractRecoveryRequiresStableProviderRead(t *testing.T) {
	ctx, key, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
	invoker := &captureInvoker{}
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker}))
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	good := providers.List()[0].(*meshresource.ServiceProviderMetadataResource)
	broken := good.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	broken.Spec.Methods[0].ParameterTypes = []string{"int"}
	require.NoError(t, providers.Update(broken))
	require.Empty(t, listedToolNames(t, engine, key))

	require.NoError(t, providers.Update(good))
	ctx.stores[meshresource.ServiceProviderMetadataKind] = changingMetadataStore{
		ResourceStore: providers,
		afterRead: func() {
			// Discovery replaces the compatible definition during the read.
			require.NoError(t, providers.Update(broken))
			ctx.syncState.Generation += 2
		},
	}
	response := postMCP(t, engine, key, callEcho)
	require.Zero(t, invoker.count(), "a mixed discovery snapshot must not clear a confirmed conflict")
	require.Contains(t, response.Body.String(), "not-executed")
	ctx.stores[meshresource.ServiceProviderMetadataKind] = providers
	require.NoError(t, providers.Update(good))
	require.Equal(t, []string{"echo"}, listedToolNames(t, engine, key))
}

func TestDelayedCallAfterProviderChange(t *testing.T) {
	for _, change := range []string{"removed", "return type", "another method"} {
		t.Run(change, func(t *testing.T) {
			ctx, key, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true, Generation: 2}, true)
			invoker := &captureInvoker{}
			delayed, current := gin.New(), gin.New()
			RegisterRoutes(current, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker}))
			providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
			original := providers.List()[0].(*meshresource.ServiceProviderMetadataResource)
			read := false
			ctx.stores[meshresource.ServiceProviderMetadataKind] = changingMetadataStore{
				ResourceStore: providers, afterRead: func() { read = true },
			}
			// Let a second handler list the new definition after the call has
			// read its snapshot, but before either handler has cached the tool.
			RegisterRoutes(delayed, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker, Now: func() time.Time {
				if !read {
					return time.Now()
				}
				read = false
				ctx.stores[meshresource.ServiceProviderMetadataKind] = providers
				ctx.syncState.Generation += 2
				if change == "removed" {
					require.NoError(t, providers.Delete(original))
					require.Empty(t, listedToolNames(t, current, key))
					return time.Now()
				}
				updated := original.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
				if change == "return type" {
					updated.Spec.Methods[0].ReturnType = "java.lang.String"
				} else {
					updated.Spec.Methods = append(updated.Spec.Methods, &meshproto.Method{Name: "other", ReturnType: "void"})
				}
				require.NoError(t, providers.Update(updated))
				require.Equal(t, []string{"echo"}, listedToolNames(t, current, key))
				return time.Now()
			}}))
			response := postMCP(t, delayed, key, callEcho)
			require.Equal(t, uint64(4), ctx.syncState.Generation)
			if change == "removed" {
				require.Zero(t, invoker.count())
				require.Contains(t, response.Body.String(), "not-executed")
				ctx.syncState.Generation += 2
				require.NoError(t, providers.Add(original))
				response = postMCP(t, current, key, callEcho)
			}
			require.NotContains(t, response.Body.String(), "not-executed")
			require.Equal(t, 1, invoker.count())
		})
	}
}

func TestOlderDiscoveryReadCannotClearNewerConflict(t *testing.T) {
	state := corediscovery.SyncState{InitialSyncComplete: true, Healthy: true, Generation: 4}
	ctx, _, _ := newRuntimeFixture(t, state, true)
	first := NewHandler(ctx, ctx.config.MCP, Options{})
	second := NewHandler(ctx, ctx.config.MCP, Options{})
	server, err := first.publishedServer("mesh-1", "server-1")
	require.NoError(t, err)
	tool := server.Spec.Published.Snapshot.Tools[0]
	original := ctx.stores[meshresource.ServiceProviderMetadataKind].List()[0].(*meshresource.ServiceProviderMetadataResource)
	broken := original.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	broken.Spec.Methods[0].ParameterTypes = []string{"int"}
	_, err = first.compileTool(server, tool, &providerGroup{definitions: []*meshresource.ServiceProviderMetadataResource{broken}}, state)
	require.Error(t, err)

	// An older request resumes after another handler saw the conflict.
	state.Generation = 2
	_, err = second.compileTool(server, tool, &providerGroup{definitions: []*meshresource.ServiceProviderMetadataResource{original}}, state)
	require.Error(t, err)
	// A delayed request for the previous server with the same name and
	// tool ID must not evict the current server's confirmed conflict.
	deleted := server.DeepCopyObject().(*meshresource.MCPServerResource)
	deleted.UID = "previous-server"
	_, err = second.compileTool(deleted, tool, &providerGroup{definitions: []*meshresource.ServiceProviderMetadataResource{original}}, state)
	require.ErrorContains(t, err, "superseded")
	_, err = first.compileTool(server, tool, &providerGroup{}, corediscovery.SyncState{})
	require.Error(t, err)
	require.NotErrorIs(t, err, business.ErrNoProviderDefinition)
	state.Generation = 6
	metadata := []*meshresource.ServiceProviderMetadataResource{original}
	current, err := second.compileTool(server, tool, &providerGroup{definitions: metadata}, state)
	require.NoError(t, err)

	// An older handler may reuse an identical healthy binding, but not
	// after a newer handler observes the loss of its last definition.
	state.Generation = 4
	older, err := first.compileTool(server, tool, &providerGroup{definitions: metadata}, state)
	require.NoError(t, err)
	require.Same(t, current, older)
	state.Generation = 8
	_, err = second.compileTool(server, tool, &providerGroup{}, state)
	require.ErrorIs(t, err, business.ErrNoProviderDefinition)
	state.Generation = 6
	_, err = first.compileTool(server, tool, &providerGroup{definitions: metadata}, state)
	require.ErrorIs(t, err, business.ErrNoProviderDefinition)
}

func TestToolCallValidatesExactNumbersBeforeDispatch(t *testing.T) {
	ctx, token, _ := newTypedFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true, "int")
	invoker := &captureInvoker{}
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker}))
	call := func(value string) *httptest.ResponseRecorder {
		return postMCP(t, engine, token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":`+value+`}}}`)
	}
	for _, invalid := range []string{"1.5", "1000000000.00000001", `"123"`, "2147483648"} {
		r := call(invalid)
		require.Equal(t, http.StatusOK, r.Code)
		require.Contains(t, r.Body.String(), "not-executed", invalid)
		require.Zero(t, invoker.count())
	}
	require.NotContains(t, call("1.0e3").Body.String(), "isError")
	require.Equal(t, 1, invoker.count())
	require.Equal(t, []any{int32(1000)}, invoker.args)
}

func TestConflictObservedDuringPublicationSurvivesOutage(t *testing.T) {
	ctx, token, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true, Generation: 2}, true)
	invoker := &captureInvoker{}
	engine := gin.New()
	h := NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker})
	RegisterRoutes(engine, h)

	// A reader starts with an empty cache. Another reader installs v1
	// before the first one sees the newly committed v2.
	servers := ctx.stores[meshresource.MCPServerKind]
	server := servers.List()[0].(*meshresource.MCPServerResource)
	key := server.ResourceKey()
	beforeRead := h.cache.get(key)
	require.Equal(t, []string{"echo"}, listedToolNames(t, engine, token))
	next := server.DeepCopyObject().(*meshresource.MCPServerResource)
	next.Spec.Published.Revision++
	require.NoError(t, ctx.resourceManager.(manager.ConditionalResourceManager).CompareAndSwap(next, server.ResourceVersion))
	h.cache.observe(key, beforeRead, next)

	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	good := providers.List()[0].(*meshresource.ServiceProviderMetadataResource)
	bad := good.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	bad.Spec.Methods[0].ParameterTypes = []string{"int"}
	ctx.syncState.Generation += 2
	require.NoError(t, providers.Update(bad))
	_, err := h.buildServer(next)
	require.NoError(t, err)
	ctx.syncState.Healthy = false
	ctx.syncState.Generation += 2
	require.NoError(t, providers.Update(good))
	require.Empty(t, listedToolNames(t, engine, token))
	require.Contains(t, postMCP(t, engine, token, callEcho).Body.String(), "not-executed")
	require.Zero(t, invoker.count())
	ctx.syncState.Healthy = true
	ctx.syncState.Generation += 2
	require.Equal(t, []string{"echo"}, listedToolNames(t, engine, token))
}

func TestRetiredPublicationCannotBypassConflict(t *testing.T) {
	ctx, key, _ := newRuntimeFixture(t, corediscovery.SyncState{Healthy: true, InitialSyncComplete: true, Generation: 2}, true)
	inv := &captureInvoker{}
	current, delayed := gin.New(), gin.New()
	h := NewHandler(ctx, ctx.config.MCP, Options{Invoker: inv})
	RegisterRoutes(current, h)
	old, err := h.publishedServer("mesh-1", "server-1")
	require.NoError(t, err)
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	good := providers.List()[0].(*meshresource.ServiceProviderMetadataResource)
	bad := good.DeepCopyObject().(*meshresource.ServiceProviderMetadataResource)
	bad.Spec.Methods[0].ParameterTypes = []string{"int"}
	require.NoError(t, providers.Update(bad))
	require.Empty(t, listedToolNames(t, current, key))
	// Pause after the server read, during the credential check. Another
	// replica republishes while this replica still observes the conflict.
	var once sync.Once
	RegisterRoutes(delayed, NewHandler(ctx, ctx.config.MCP, Options{Invoker: inv, Now: func() time.Time {
		once.Do(func() {
			next := old.DeepCopyObject().(*meshresource.MCPServerResource)
			next.Spec.Published.Revision++
			require.NoError(t, ctx.resourceManager.(manager.ConditionalResourceManager).CompareAndSwap(next, old.ResourceVersion))
			require.Empty(t, listedToolNames(t, current, key))
			ctx.syncState.Healthy = false
			ctx.syncState.Generation += 2
			require.NoError(t, providers.Update(good))
			require.Empty(t, listedToolNames(t, current, key))
		})
		return time.Now()
	}}))
	call := postMCP(t, delayed, key, callEcho)
	require.Zero(t, inv.count())
	require.Contains(t, call.Body.String(), "not-executed")
}
