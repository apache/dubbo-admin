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
	"slices"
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
	engine.Use(accessLogMiddleware(), gin.Recovery())
	router := &Router{
		engine:        engine,
		handler:       handler,
		sessionMgr:    sessionMgr,
		authenticator: authenticator,
	}

	router.setupRoutes(corsOrigins, middleware...)
	return router, nil
}

func accessLogMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		started := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		fmt.Fprintf(gin.DefaultWriter, "[GIN] %s | %3d | %13v | %-7s %s\n",
			started.Format("2006/01/02 - 15:04:05"), c.Writer.Status(), time.Since(started), c.Request.Method, route)
	}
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
			c.Header("Access-Control-Expose-Headers", "X-Trace-ID, X-Interaction-ID, WWW-Authenticate")
		}

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}

		c.Next()
	}
}
