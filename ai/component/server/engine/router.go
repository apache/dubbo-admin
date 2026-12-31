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

package engine

import (
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"dubbo-admin-ai/component/agent"
	"dubbo-admin-ai/component/server/engine/session"
	"dubbo-admin-ai/security"
	conversationstore "dubbo-admin-ai/store"

	"github.com/gin-gonic/gin"
)

type Router struct {
	engine        *gin.Engine
	handler       *AgentHandler
	sessionMgr    *session.Manager
	authenticator security.Authenticator
}

func NewRouter(agent agent.Agent, store conversationstore.Store, maintenance conversationstore.MaintenanceStore, authenticator security.Authenticator, middleware ...gin.HandlerFunc) (*Router, error) {
	return NewRouterWithCORS(agent, store, maintenance, authenticator, nil, middleware...)
}

func NewRouterWithCORS(agent agent.Agent, store conversationstore.Store, maintenance conversationstore.MaintenanceStore, authenticator security.Authenticator, corsOrigins []string, middleware ...gin.HandlerFunc) (*Router, error) {
	return NewRouterWithLifecycle(agent, store, maintenance, authenticator, corsOrigins, conversationstore.DefaultLifecyclePolicy(), middleware...)
}

func NewRouterWithLifecycle(agent agent.Agent, store conversationstore.Store, maintenance conversationstore.MaintenanceStore, authenticator security.Authenticator, corsOrigins []string, lifecycle conversationstore.LifecyclePolicy, middleware ...gin.HandlerFunc) (*Router, error) {
	if authenticator == nil {
		return nil, fmt.Errorf("authenticator is required")
	}
	if store == nil {
		return nil, fmt.Errorf("conversation store is required")
	}
	if maintenance == nil {
		return nil, fmt.Errorf("maintenance store is required")
	}
	// The Memory component owns the cleanup worker. The HTTP manager only owns
	// request-facing session operations.
	sessionMgr := session.NewManagerWithLifecycle(store, nil, security.OwnershipPolicy{}, lifecycle)
	handler := NewAgentHandler(agent, sessionMgr, store)
	handler.SetInteractionLease(lifecycle.InteractionLease)

	engine := gin.New()
	// Gin's built-in trailing-slash redirect logs the full URL, including query
	// values, in debug mode before middleware runs. Disable it and perform the
	// redirect in middleware that records only route metadata.
	engine.RedirectTrailingSlash = false
	engine.Use(accessLogMiddleware(), gin.Recovery(), trailingSlashRedirectMiddleware(newRouteMatcher(engine)))
	router := &Router{
		engine:        engine,
		handler:       handler,
		sessionMgr:    sessionMgr,
		authenticator: authenticator,
	}

	router.setupRoutes(corsOrigins, middleware...)
	return router, nil
}

const trailingSlashRouteKey = "dubbo-admin-ai.trailing-slash-route"

func accessLogMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			if recorded, ok := c.Get(trailingSlashRouteKey); ok {
				route, _ = recorded.(string)
			}
		}
		if route == "" {
			route = "unmatched"
		}
		fmt.Fprintf(gin.DefaultWriter, "[GIN] %s | %3d | %13v | %-7s %s\n",
			started.Format("2006/01/02 - 15:04:05"), c.Writer.Status(), time.Since(started), c.Request.Method, route)
	}
}

var (
	redirectSafePrefix    = regexp.MustCompile("[^a-zA-Z0-9/-]+")
	redirectRepeatedSlash = regexp.MustCompile("/{2,}")
)

type compiledRoute struct {
	pattern  string
	segments []string
	dynamic  bool
}

// routeMatcher lazily snapshots the engine's routes on the first request.
// Routes must be registered before serving; the component adds /health after
// NewRouter returns, so construction-time caching would miss it.
type routeMatcher struct {
	engine *gin.Engine
	once   sync.Once
	routes map[string][]compiledRoute
}

func newRouteMatcher(engine *gin.Engine) *routeMatcher {
	return &routeMatcher{engine: engine}
}

func (m *routeMatcher) load() map[string][]compiledRoute {
	m.once.Do(func() {
		m.routes = make(map[string][]compiledRoute)
		for _, route := range m.engine.Routes() {
			segments := splitRoutePath(route.Path)
			dynamic := false
			for _, segment := range segments {
				if strings.HasPrefix(segment, ":") || strings.HasPrefix(segment, "*") {
					dynamic = true
					break
				}
			}
			m.routes[route.Method] = append(m.routes[route.Method], compiledRoute{
				pattern:  route.Path,
				segments: segments,
				dynamic:  dynamic,
			})
		}
	})
	return m.routes
}

func (m *routeMatcher) match(method, path string) (string, bool) {
	routes := m.load()[method]
	for _, route := range routes {
		if route.pattern == path {
			return route.pattern, true
		}
	}
	var pathSegments []string
	for _, route := range routes {
		if !route.dynamic {
			continue
		}
		if pathSegments == nil {
			pathSegments = splitRoutePath(path)
		}
		if routeSegmentsMatch(route.segments, pathSegments) {
			return route.pattern, true
		}
	}
	return "", false
}

func trailingSlashRedirectMiddleware(matcher *routeMatcher) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodConnect {
			c.Next()
			return
		}
		target, route, ok := trailingSlashRedirectTarget(matcher, c.Request.Method, c.Request.URL.Path)
		if !ok {
			c.Next()
			return
		}
		location := *c.Request.URL
		location.Path = redirectLocationPath(c, target)
		location.RawPath = ""
		code := http.StatusMovedPermanently
		if c.Request.Method != http.MethodGet {
			code = http.StatusTemporaryRedirect
		}
		c.Set(trailingSlashRouteKey, route)
		c.Redirect(code, location.String())
		c.Abort()
	}
}

// redirectLocationPath mirrors Gin's redirectTrailingSlash URL construction,
// including its X-Forwarded-Prefix sanitization, without Gin's debug logging.
// The sanitized prefix is trimmed and joined onto target so the result is
// always a single-slash site-local path. An empty sanitized prefix (for
// example "...", "???" or "/") falls back to target instead of producing a
// protocol-relative "//host/..." redirect.
func redirectLocationPath(c *gin.Context, target string) string {
	prefix := path.Clean(c.Request.Header.Get("X-Forwarded-Prefix"))
	if prefix == "." {
		return target
	}
	prefix = redirectSafePrefix.ReplaceAllString(prefix, "")
	prefix = redirectRepeatedSlash.ReplaceAllString(prefix, "/")
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return target
	}
	return "/" + prefix + target
}

func trailingSlashRedirectTarget(matcher *routeMatcher, method, path string) (string, string, bool) {
	if path == "" || path == "/" {
		return "", "", false
	}
	var alternate string
	if strings.HasSuffix(path, "/") {
		alternate = strings.TrimSuffix(path, "/")
		if alternate == "" {
			alternate = "/"
		}
	} else {
		alternate = path + "/"
	}
	if _, matched := matcher.match(method, path); matched {
		return "", "", false
	}
	route, matched := matcher.match(method, alternate)
	if !matched {
		return "", "", false
	}
	return alternate, route, true
}

func routeSegmentsMatch(pattern, pathSegments []string) bool {
	for i, segment := range pattern {
		if strings.HasPrefix(segment, "*") {
			return i < len(pathSegments)
		}
		if i >= len(pathSegments) {
			return false
		}
		if strings.HasPrefix(segment, ":") && len(segment) > 1 {
			if pathSegments[i] == "" {
				return false
			}
			continue
		}
		if segment != pathSegments[i] {
			return false
		}
	}
	return len(pattern) == len(pathSegments)
}

func splitRoutePath(path string) []string {
	return strings.Split(strings.TrimPrefix(path, "/"), "/")
}

func (r *Router) setupRoutes(corsOrigins []string, middleware ...gin.HandlerFunc) {
	// Add CORS middleware
	r.engine.Use(corsMiddleware(corsOrigins))

	// API v1 group
	v1 := r.engine.Group("/api/v1/ai")
	v1.Use(middleware...)
	v1.Use(authenticationMiddleware(r.authenticator))
	{
		// Chat endpoints
		v1.POST("/chat/stream", r.handler.StreamChat) // Streaming chat
		v1.GET("/memories", r.handler.ListMemories)
		v1.GET("/memory-options", r.handler.GetMemoryOptions)
		v1.POST("/memories", r.handler.SaveMemory)
		v1.PUT("/memories/:memoryId", r.handler.SaveMemory)
		v1.DELETE("/memories/:memoryId", r.handler.DeleteMemory)
		v1.POST("/memories/clear", r.handler.ClearMemories)
		v1.GET("/memory-settings", r.handler.GetMemorySettings)
		v1.PUT("/memory-settings", r.handler.ChangeMemorySettings)

		// Session management
		v1.POST("/sessions", r.handler.CreateSession)              // Create session
		v1.GET("/sessions", r.handler.ListSessions)                // List sessions
		v1.GET("/sessions/:sessionId", r.handler.GetSession)       // Get session info
		v1.DELETE("/sessions/:sessionId", r.handler.DeleteSession) // Delete session
	}
}

func authenticationMiddleware(authenticator security.Authenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		access, err := authenticator.Authenticate(c.Request)
		if err != nil || access.Validate() != nil || access.IsSystem() {
			c.AbortWithStatusJSON(http.StatusUnauthorized, NewAPIErrorResponse("AUTHENTICATION_REQUIRED", "Authentication required"))
			return
		}
		c.Request = c.Request.WithContext(security.WithAccessContext(c.Request.Context(), access))
		c.Next()
	}
}

// GetEngine returns the Gin engine
func (r *Router) GetEngine() *gin.Engine {
	return r.engine
}

// Close stops the session manager cleanup loop without closing the shared
// Store, whose lifetime is owned by the Memory component.
func (r *Router) Close() error {
	if r == nil || r.sessionMgr == nil {
		return nil
	}
	return r.sessionMgr.Close()
}

// corsMiddleware provides CORS middleware
func corsMiddleware(allowedOrigins []string) gin.HandlerFunc {
	allowedOrigins = append([]string(nil), allowedOrigins...)
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if slices.Contains(allowedOrigins, "*") {
			c.Header("Access-Control-Allow-Origin", "*")
		} else if origin != "" && slices.Contains(allowedOrigins, origin) {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
		}
		if c.Writer.Header().Get("Access-Control-Allow-Origin") != "" {
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Origin, Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, Idempotency-Key, traceparent, tracestate, baggage")
			c.Header("Access-Control-Expose-Headers", "X-Trace-ID, X-Interaction-ID, X-Chat-Message-ID, X-Chat-Completed-Turns, WWW-Authenticate")
		}

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}

		c.Next()
	}
}
