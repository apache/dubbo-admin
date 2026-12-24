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
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	"dubbo.apache.org/dubbo-go/v3/common/constant"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/common/util/genericinvoke"
	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	"github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/mcp/availability"
	"github.com/apache/dubbo-admin/pkg/mcp/business"
	"github.com/apache/dubbo-admin/pkg/mcp/invocation"
	"github.com/apache/dubbo-admin/pkg/mcp/repository"
)

const defaultToolTimeout = 30 * time.Second

var errUnauthorized = errors.New("unauthorized")

type MCPPrincipal struct {
	Kind     string
	Subject  string
	Mesh     string
	ServerID string
	Scopes   []string
}

type OAuthClaims struct {
	Subject string
	Scopes  []string
}

// OAuthVerifier must verify that the signed access token is intended for resource.
type OAuthVerifier func(ctx context.Context, token, resource string) (OAuthClaims, error)

type Invoker interface {
	Call(
		context.Context,
		string,
		*discovery.Config,
		string,
		*meshproto.MCPOperation,
		[]any,
		time.Duration,
	) (any, error)
}

type Options struct {
	Now           func() time.Time
	Invoker       Invoker
	OAuthVerifier OAuthVerifier
}

// Context contains only the dependencies required by the business endpoint.
type Context interface {
	Config() app.AdminConfig
	ResourceManager() manager.ResourceManager
}

// ToolCache belongs to one Console context. Handlers sharing that context
// must agree on confirmed input conflicts even when discovery goes away.
type ToolCache struct {
	mu      sync.Mutex
	entries map[string]*serverTools
}

type serverTools struct {
	uid      string
	revision int64
	tools    map[string]*toolEntry
}

func (s *serverTools) matches(server *v1alpha1.MCPServerResource) bool {
	return s != nil && s.uid == string(server.UID) && s.revision == server.Spec.Published.Revision
}

// Resolve one binding at a time without holding a lock across different
// tools, resource reads, or RPC. The generation only orders observations.
// Reuse still requires matching binding and provider content.
type toolEntry struct {
	mu         sync.Mutex
	generation uint64
	digest     string
	compiled   *compiledTool
}

func (c *ToolCache) get(key string) *serverTools {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.entries[key]
}

// Revisions are ordered only within one server UID. If a concurrent
// lookup installed a different server, reread the store before replacing it.
func (c *ToolCache) observe(key string, previous *serverTools, server *v1alpha1.MCPServerResource) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.entries[key]
	if current != nil && server != nil && current.uid == string(server.UID) {
		if current.revision >= server.Spec.Published.Revision {
			// A newer publication won the race with this store read.
			// Retry only when the cache actually changed during the read.
			return current.matches(server) || current == previous
		}
	} else if current != previous {
		return false
	}
	if server == nil || len(server.Spec.Published.Snapshot.Tools) == 0 {
		delete(c.entries, key)
		return true
	}
	if c.entries == nil {
		c.entries = make(map[string]*serverTools)
	}
	c.entries[key] = &serverTools{
		uid:      string(server.UID),
		revision: server.Spec.Published.Revision,
		tools:    make(map[string]*toolEntry),
	}
	return true
}

func (c *ToolCache) entry(server *v1alpha1.MCPServerResource, toolID string) *toolEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.entries[server.ResourceKey()]
	if !current.matches(server) {
		// A fresh entry here would lose confirmed conflicts after a republish.
		return nil
	}
	if current.tools[toolID] == nil {
		current.tools[toolID] = &toolEntry{}
	}
	return current.tools[toolID]
}

type Handler struct {
	ctx          Context
	cfg          *app.MCPConfig
	invoker      Invoker
	now          func() time.Time
	oauthVerify  OAuthVerifier
	availability *availability.LiveServiceIndex
	cache        *ToolCache
}

type compiledTool struct {
	resolveErr error
	published  *meshproto.MCPToolBinding
	contract   *business.ResolvedContract
}

func NewHandler(ctx Context, cfg *app.MCPConfig, options Options) *Handler {
	if cfg == nil {
		cfg = &app.MCPConfig{}
	}
	invoker := options.Invoker
	if invoker == nil {
		invoker = invocation.NewClient()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	oauthVerify := options.OAuthVerifier
	if oauthVerify == nil {
		oauthVerify = newOIDCVerifier(cfg, now)
	}
	var live *availability.LiveServiceIndex
	if source, ok := ctx.(availability.IndexSource); ok {
		live = source.MCPAvailability()
	}
	if live == nil {
		live = availability.NewLiveServiceIndex(time.Duration(cfg.InactiveGraceSeconds) * time.Second)
	}
	var cache *ToolCache
	if source, ok := ctx.(interface{ MCPToolCache() *ToolCache }); ok {
		cache = source.MCPToolCache()
	}
	if cache == nil {
		cache = &ToolCache{}
	}
	return &Handler{
		ctx:          ctx,
		cfg:          cfg,
		invoker:      invoker,
		now:          now,
		oauthVerify:  oauthVerify,
		availability: live,
		cache:        cache,
	}
}

// RegisterRoutes exposes published business tools and their OAuth resource metadata.
func RegisterRoutes(engine *gin.Engine, handler *Handler) {
	if engine == nil || handler == nil {
		return
	}
	business := engine.Group("/mcp")
	business.POST("/:mesh/:serverId", func(c *gin.Context) {
		handler.ServeHTTP(c.Param("mesh"), c.Param("serverId"), c.Writer, c.Request)
	})
	// Stateless endpoints have neither a standalone SSE stream nor a session to delete.
	postOnly := func(c *gin.Context) {
		c.Header("Allow", http.MethodPost)
		c.Status(http.StatusMethodNotAllowed)
	}
	business.GET("/:mesh/:serverId", postOnly)
	business.DELETE("/:mesh/:serverId", postOnly)
	metadata := engine.Group("/.well-known/oauth-protected-resource/mcp")
	metadata.GET("/:mesh/:serverId", func(c *gin.Context) {
		handler.ServeProtectedResourceMetadata(c.Param("mesh"), c.Param("serverId"), c.Writer, c.Request)
	})
}

func (h *Handler) ServeHTTP(mesh, serverID string, w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(mesh) == "" || strings.TrimSpace(serverID) == "" {
		http.Error(w, "mesh and serverId are required", http.StatusBadRequest)
		return
	}
	server, principal, err := h.authenticatedServer(r, mesh, serverID)
	if errors.Is(err, errUnauthorized) {
		w.Header().Set("WWW-Authenticate", h.challenge(mesh, serverID))
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if err != nil {
		if !errors.Is(err, errOIDCUnavailable) {
			logger.Sugar().Errorw("MCP request authorization unavailable", "mesh", mesh, "server_id", serverID, "error", err)
		}
		http.Error(w, "MCP server is unavailable", http.StatusServiceUnavailable)
		return
	}
	if principal.Kind == "oauth" {
		required := server.Spec.Published.Snapshot.RequiredOauthScopes
		for _, scope := range required {
			if !slices.Contains(principal.Scopes, scope) {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`%s, error="insufficient_scope", scope=%q`,
					h.challenge(mesh, serverID), strings.Join(required, " ")))
				http.Error(w, "Insufficient scope", http.StatusForbidden)
				return
			}
		}
	}
	r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal))

	mcpServer, err := h.buildServer(server)
	if err != nil {
		logger.Sugar().Errorw("MCP server build failed", "mesh", mesh, "server_id", serverID, "error", err)
		http.Error(w, "MCP server is unavailable", http.StatusServiceUnavailable)
		return
	}
	logger.Sugar().Infow("MCP business request",
		"principal_type", principal.Kind,
		"principal", principal.Subject,
		"mesh", mesh,
		"server_id", serverID,
	)
	stream := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpServer
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})
	stream.ServeHTTP(w, r)
}

func (h *Handler) authenticatedServer(r *http.Request, mesh, serverID string) (*v1alpha1.MCPServerResource, MCPPrincipal, error) {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return nil, MCPPrincipal{}, errUnauthorized
	}
	token := fields[1]
	if encoded, ok := strings.CutPrefix(token, "mcp_"); ok {
		credentialID, secret, ok := strings.Cut(encoded, ".")
		if !ok || credentialID == "" || secret == "" {
			return nil, MCPPrincipal{}, errUnauthorized
		}
		// Read the snapshot before the authoritative key check so a concurrent
		// delete/recreate cannot pair an old key with a new server. Never expose
		// the lookup result until the key has been validated.
		server, lookupErr := h.publishedServer(mesh, serverID)
		principal, err := h.authenticateAPIKey(mesh, serverID, credentialID, secret)
		if err != nil {
			return nil, MCPPrincipal{}, err
		}
		return server, principal, lookupErr
	}
	if h.oauthVerify == nil || h.cfg.PublicBaseURL == "" {
		return nil, MCPPrincipal{}, errUnauthorized
	}
	claims, err := h.oauthVerify(r.Context(), token, h.endpointURL(mesh, serverID))
	if errors.Is(err, errOIDCUnavailable) {
		return nil, MCPPrincipal{}, err
	}
	if err != nil || strings.TrimSpace(claims.Subject) == "" {
		return nil, MCPPrincipal{}, errUnauthorized
	}
	server, err := h.publishedServer(mesh, serverID)
	return server, MCPPrincipal{
		Kind: "oauth", Subject: claims.Subject, Mesh: mesh, ServerID: serverID,
		Scopes: append([]string(nil), claims.Scopes...),
	}, err
}

func (h *Handler) authenticateAPIKey(mesh, serverID, credentialID, secret string) (MCPPrincipal, error) {
	repo, err := repository.NewCredentials(h.ctx.ResourceManager())
	if err != nil {
		return MCPPrincipal{}, err
	}
	if _, err = repo.Authenticate(mesh, serverID, credentialID, secret, h.now()); err != nil {
		if errors.Is(err, repository.ErrInvalidCredential) {
			return MCPPrincipal{}, errUnauthorized
		}
		return MCPPrincipal{}, err
	}
	return MCPPrincipal{
		Kind: "api-key", Subject: credentialID, Mesh: mesh, ServerID: serverID,
	}, nil
}

func (h *Handler) buildServer(resource *v1alpha1.MCPServerResource) (*mcp.Server, error) {
	mesh, serverID, published := resource.Mesh, resource.Name, resource.Spec.Published
	if published == nil || published.Snapshot == nil {
		return nil, errors.New("published MCP snapshot is missing")
	}
	source, _ := h.ctx.(availability.SyncStateSource)
	snapshot, err := availability.ReadSnapshot(h.ctx.ResourceManager(), source, mesh, published.Snapshot.Tools...)
	if err != nil {
		return nil, err
	}
	snapshot.Now = h.now()
	states := h.availability.ToolStates(mesh, published.Snapshot.Tools, snapshot)
	providers := groupProviders(states, snapshot.Providers)
	hidden := make(map[string]string)
	server := mcp.NewServer(&mcp.Implementation{Name: "dubbo-admin", Version: "1.0.0"}, &mcp.ServerOptions{
		GetSessionID: func() string { return "" },
		Capabilities: &mcp.ServerCapabilities{
			Tools: &mcp.ToolCapabilities{ListChanged: false},
		},
	})
	for _, publishedTool := range published.Snapshot.Tools {
		if publishedTool == nil || publishedTool.Operation == nil {
			continue
		}
		operation := publishedTool.Operation
		state := states[publishedTool.ToolId]
		if !h.availability.Visible(state, snapshot.Now) {
			hidden[publishedTool.ToolName] = operation.Protocol
			continue
		}
		identity := state.Identity
		compiled, err := h.compileTool(resource, publishedTool, providers[identity], snapshot.Sync)
		if err != nil {
			// Missing evidence can be temporary. A concrete contract conflict
			// cannot be cleared just because the registry becomes unhealthy.
			if !errors.Is(err, business.ErrNoProviderDefinition) || (state.State == availability.Active && !snapshot.Unstable) {
				hidden[publishedTool.ToolName] = operation.Protocol
				logger.Sugar().Warnw("MCP tool disabled after contract validation",
					"mesh", mesh, "server_id", serverID, "tool_id", publishedTool.ToolId, "error", err)
				continue
			}
			compiled = &compiledTool{published: publishedTool}
		}
		// The SDK owns the current addresses, including during a registry relist.
		registryMode := constant.RegistryTypeService
		if state.PreferInterface && state.State != availability.Inactive {
			registryMode = constant.RegistryTypeInterface
		}
		h.addTool(server, mesh, registryMode, compiled)
	}
	if len(hidden) > 0 {
		server.AddReceivingMiddleware(unavailableTools(hidden))
	}
	return server, nil
}

// Only intercept calls to names in this authenticated published snapshot.
// The SDK still handles genuinely unknown names and all other MCP methods.
func unavailableTools(hidden map[string]string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok && call.Params != nil {
				if protocol, found := hidden[call.Params.Name]; found {
					return toolError(&invocation.CallError{
						Outcome: invocation.NotExecuted, Protocol: protocol,
						Cause: errors.New("published tool is unavailable"),
					}), nil
				}
			}
			return next(ctx, method, req)
		}
	}
}

func (h *Handler) addTool(server *mcp.Server, mesh, registryMode string, compiled *compiledTool) {
	published := compiled.published
	inputSchema := map[string]any{"type": "object"}
	if published.InputSchema != nil {
		inputSchema = published.InputSchema.AsMap()
	}
	tool := &mcp.Tool{
		Name:        published.ToolName,
		Description: published.Description,
		InputSchema: inputSchema,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    published.ReadOnlyHint != nil && *published.ReadOnlyHint,
			DestructiveHint: published.DestructiveHint,
			IdempotentHint:  published.IdempotentHint != nil && *published.IdempotentHint,
		},
	}
	server.AddTool(tool, func(callCtx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return h.callTool(callCtx, mesh, registryMode, compiled, req)
	})
}

func (h *Handler) callTool(ctx context.Context, mesh, registryMode string, compiled *compiledTool, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	reject := func(cause error) (*mcp.CallToolResult, error) {
		return toolError(&invocation.CallError{
			Outcome: invocation.NotExecuted, Protocol: compiled.published.Operation.Protocol, Cause: cause,
		}), nil
	}
	if compiled.contract == nil {
		return reject(errors.New("discovery evidence is unknown"))
	}
	var raw json.RawMessage
	if req != nil && req.Params != nil {
		raw = req.Params.Arguments
	}
	args, err := business.RestoreJSONArguments(compiled.contract, raw)
	if err != nil {
		return reject(err)
	}
	adminConfig := h.ctx.Config()
	config := adminConfig.FindDiscovery(mesh)
	if config == nil {
		return reject(fmt.Errorf("discovery %q is not configured", mesh))
	}
	timeout := defaultToolTimeout
	if compiled.published.TimeoutEnabled {
		timeout = time.Duration(compiled.published.TimeoutMillis) * time.Millisecond
	}
	value, err := h.invoker.Call(ctx, mesh, config, registryMode, compiled.contract.Operation, args, timeout)
	if err != nil {
		return toolError(err), nil
	}
	data, err := json.Marshal(value)
	var unsupported *json.UnsupportedTypeError
	if errors.As(err, &unsupported) {
		// Keep the normal JSON representation when possible. Hessian POJOs
		// and collections can contain maps with interface-typed keys.
		normalized, normalizeErr := genericinvoke.NormalizeResult(value)
		if normalizeErr != nil {
			err = normalizeErr
		} else {
			data, err = json.Marshal(normalized)
		}
	}
	if err != nil {
		return toolError(fmt.Errorf("invocation completed but result encoding failed: %w", err)), nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
}

func toolError(err error) *mcp.CallToolResult {
	result := &mcp.CallToolResult{}
	result.SetError(err)
	return result
}

func (h *Handler) compileTool(server *v1alpha1.MCPServerResource, published *meshproto.MCPToolBinding, providers *providerGroup, syncState availability.SyncState) (*compiledTool, error) {
	mesh, serverID := server.Mesh, server.Name
	digest, err := providers.digest()
	if err != nil {
		return nil, err
	}
	entry := h.cache.entry(server, published.ToolId)
	if entry == nil {
		return nil, errors.New("published MCP tool has been superseded")
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	cached := entry.compiled
	sameBinding := cached != nil && proto.Equal(cached.published, published)
	older := sameBinding && syncState.Generation < entry.generation
	conflict := sameBinding && cached.resolveErr != nil && !errors.Is(cached.resolveErr, business.ErrNoProviderDefinition)
	if sameBinding {
		entry.generation = max(entry.generation, syncState.Generation)
		if entry.digest == digest || (older && cached.resolveErr != nil) {
			return cached, cached.resolveErr
		}
		if conflict && (!syncState.Healthy || !syncState.InitialSyncComplete) {
			return nil, cached.resolveErr
		}
	}
	// A different digest can be an output-only change. Validate the delayed
	// snapshot too, without letting it replace a newer observation.
	contract, err := business.ResolvePublishedOperation(mesh, published, providers.definitions)
	if conflict && errors.Is(err, business.ErrNoProviderDefinition) {
		return nil, cached.resolveErr
	}
	if err == nil && contract.InputFingerprint != published.InputFingerprint {
		err = errors.New("published input contract drifted")
	}
	compiled := &compiledTool{
		published:  business.CloneTool(published),
		resolveErr: err,
	}
	if err == nil {
		if contract.OutputError != nil || contract.MixedOutput || contract.OutputFingerprint != published.OutputFingerprint {
			logger.Sugar().Warnw("MCP tool output contract varies",
				"mesh", mesh, "server_id", serverID, "tool_id", published.ToolId,
				"mixed_provider_outputs", contract.MixedOutput, "output_error", contract.OutputError)
		}
		// Argument decoding only reads the private copy of the published binding.
		binding := compiled.published
		compiled.contract = &business.ResolvedContract{
			Operation:    binding.Operation,
			Parameters:   binding.Parameters,
			InputSchema:  binding.InputSchema,
			RelatedTypes: binding.RelatedTypes,
		}
	}
	// Record missing definitions even on the first lookup so an older
	// request cannot restore a definition that has since disappeared.
	if !older {
		entry.compiled = compiled
		entry.digest = digest
		entry.generation = syncState.Generation
	}
	return compiled, err
}

// A group lives for one HTTP request. Methods of the same service share
// the definition set and digest, but still resolve their own exact signature.
type providerGroup struct {
	definitions []*v1alpha1.ServiceProviderMetadataResource
	hash        string
}

func groupProviders(states map[string]availability.Result, metadata []*v1alpha1.ServiceProviderMetadataResource) map[availability.Identity]*providerGroup {
	groups := make(map[availability.Identity]*providerGroup, len(states))
	for _, state := range states {
		if groups[state.Identity] == nil {
			groups[state.Identity] = &providerGroup{}
		}
	}
	for _, resource := range metadata {
		if resource == nil || resource.Spec == nil {
			continue
		}
		spec := resource.Spec
		id := availability.Identity{Mesh: resource.Mesh, ServiceName: spec.ServiceName, Group: spec.Group, Version: spec.Version}
		if group := groups[id]; group != nil {
			group.definitions = append(group.definitions, resource)
		}
	}
	return groups
}

func (group *providerGroup) digest() (string, error) {
	if group.hash != "" {
		return group.hash, nil
	}
	slices.SortFunc(group.definitions, func(a, b *v1alpha1.ServiceProviderMetadataResource) int {
		return strings.Compare(a.ResourceKey(), b.ResourceKey())
	})
	hash := sha256.New()
	for _, resource := range group.definitions {
		data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(resource.Spec)
		if err != nil {
			return "", err
		}
		_, _ = hash.Write([]byte(resource.ResourceKey()))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(data)
		_, _ = hash.Write([]byte{0})
	}
	group.hash = hex.EncodeToString(hash.Sum(nil))
	return group.hash, nil
}

func (h *Handler) publishedServer(mesh, serverID string) (*v1alpha1.MCPServerResource, error) {
	key := model.BuildResourceKey(mesh, serverID)
	for {
		previous := h.cache.get(key)
		server, err := repository.GetServer(h.ctx.ResourceManager(), mesh, serverID)
		if err != nil {
			var serviceErr bizerror.Error
			if !errors.As(err, &serviceErr) || serviceErr.Code() != bizerror.NotFoundError {
				return nil, err
			}
		}
		if server == nil || server.Spec == nil || server.Spec.Published == nil || server.Spec.Published.Snapshot == nil {
			h.cache.observe(key, previous, nil)
			return nil, errUnauthorized
		}
		if h.cache.observe(key, previous, server) {
			return server, nil
		}
	}
}

type principalKey struct{}

func PrincipalFromContext(ctx context.Context) (MCPPrincipal, bool) {
	principal, ok := ctx.Value(principalKey{}).(MCPPrincipal)
	return principal, ok
}
