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

package server

import (
	"context"
	"dubbo-admin-ai/component/agent/react"
	"dubbo-admin-ai/component/hooks"
	"dubbo-admin-ai/component/memory"
	"dubbo-admin-ai/component/server/engine"
	"dubbo-admin-ai/config"
	"dubbo-admin-ai/runtime"
	"dubbo-admin-ai/security"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// ServerComponent Server component implementation
type ServerComponent struct {
	memoryProjects []engine.MemoryProject
	rt             *runtime.Runtime
	srv            *http.Server
	router         *engine.Router
	instanceName   string

	port           int
	host           string
	debug          bool
	corsOrigins    []string
	readTimeout    int
	writeTimeout   int
	authentication AuthenticationSpec
	auth           AuthSpec
	jwtVerifier    *engine.JWTVerifier
	features       config.FeatureFlags
}

func NewServerComponent(spec ServerSpec) (runtime.Component, error) {
	spec.Auth.applyDefaults()
	spec.Authentication.applyDefaults()
	return &ServerComponent{
		memoryProjects: spec.MemoryProjects,
		port:           spec.Port,
		host:           normalizeHost(spec.Host),
		debug:          spec.Debug,
		corsOrigins:    spec.CORSOrigins,
		readTimeout:    spec.ReadTimeout,
		writeTimeout:   spec.WriteTimeout,
		auth:           spec.Auth,
		authentication: spec.Authentication,
		features:       spec.Features,
		memoryProjects: spec.MemoryProjects,
	}, nil
}

// NewServerComponentWithAuthentication creates a server with an explicit
// trusted identity configuration.
func NewServerComponentWithAuthentication(
	port int,
	host string,
	debug bool,
	corsOrigins []string,
	readTimeout int,
	writeTimeout int,
	authentication AuthenticationSpec,
) (runtime.Component, error) {
	return NewServerComponent(ServerSpec{
		Port: port, Host: host, Debug: debug, CORSOrigins: corsOrigins,
		ReadTimeout: readTimeout, WriteTimeout: writeTimeout,
		Authentication: authentication,
	})
}

// Name returns the component name
func (s *ServerComponent) Name() string {
	if s.instanceName != "" {
		return s.instanceName
	}
	return "server"
}

func (s *ServerComponent) SetName(name string) {
	s.instanceName = name
}

func (s *ServerComponent) Validate() error {
	if s.host == "" {
		return fmt.Errorf("host is required")
	}
	if s.port <= 0 || s.port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if s.readTimeout <= 0 {
		return fmt.Errorf("read_timeout must be greater than 0")
	}
	if s.writeTimeout <= 0 {
		return fmt.Errorf("write_timeout must be greater than 0")
	}
	if err := s.auth.Validate(); err != nil {
		return err
	}
	if s.auth.Enabled {
		return nil
	}
	if s.authentication.Mode != "static" {
		return fmt.Errorf("unsupported authentication mode %q", s.authentication.Mode)
	}
	if s.authentication.TenantID == "" || s.authentication.UserID == "" {
		return fmt.Errorf("authentication tenant_id and user_id are required")
	}
	if !s.authentication.AllowInsecureStaticAuth && !isLoopbackHost(s.host) {
		return fmt.Errorf("static authentication may only bind to a loopback host unless allow_insecure_static_auth is true")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	host = normalizeHost(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	return host
}

func (s *ServerComponent) Init(rt *runtime.Runtime) error {
	s.rt = rt
	if s.auth.Enabled {
		s.jwtVerifier = engine.NewJWTVerifier(engine.JWTAuthConfig{
			JWKSURL: s.auth.JWKSURL, Issuer: s.auth.Issuer, Audience: s.auth.Audience, TenantID: s.auth.TenantID,
		}, nil)
	}
	rt.GetLogger().Info("Server component initialized",
		"port", s.port,
		"host", s.host)

	return nil
}

func (s *ServerComponent) Start() error {
	// Check if server is already running (idempotent Start)
	if s.srv != nil {
		s.rt.GetLogger().Info("Server already running", "addr", fmt.Sprintf("%s:%d", s.host, s.port))
		return nil
	}
	if s.auth.Enabled {
		if s.jwtVerifier == nil {
			return fmt.Errorf("JWT verifier is not initialized")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := s.jwtVerifier.Preload(ctx)
		cancel()
		if err != nil {
			return fmt.Errorf("preload Admin JWKS: %w", err)
		}
	}

	// Retrieve Agent component from Runtime
	agentComp, err := s.rt.GetComponent("agent")
	if err != nil {
		s.rt.GetLogger().Error("Failed to get agent component", "error", err)
		return fmt.Errorf("failed to get agent component: %w", err)
	}

	agentComponent, ok := agentComp.(*react.AgentComponent)
	if !ok {
		s.rt.GetLogger().Error("Agent component is not an AgentComponent")
		return fmt.Errorf("agent component is not an AgentComponent")
	}

	memoryComp, err := s.rt.GetComponent("memory")
	if err != nil {
		return fmt.Errorf("failed to get memory component: %w", err)
	}
	memoryComponent, ok := memoryComp.(*memory.MemoryComponent)
	if !ok {
		return fmt.Errorf("memory component is not a MemoryComponent")
	}
	if hooksComp, hookErr := s.rt.GetComponent("hooks"); hookErr == nil {
		if configurable, ok := hooksComp.(*hooks.Component); ok {
			configurable.SetUsageAuditFeatures(s.features.UsagePersistence, s.features.AuditEvents)
		}
	}
	conversationStore, err := memoryComponent.GetStore()
	if err != nil {
		return fmt.Errorf("failed to get conversation store: %w", err)
	}
	maintenanceStore, err := memoryComponent.GetMaintenanceStore()
	if err != nil {
		return fmt.Errorf("failed to get conversation maintenance store: %w", err)
	}

	// Configure Gin mode
	if !s.debug {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	var authenticator security.Authenticator
	var authMiddleware []gin.HandlerFunc
	if s.auth.Enabled {
		authenticator = engine.JWTRequestAuthenticator{}
		authMiddleware = append(authMiddleware, s.jwtVerifier.Middleware())
	} else {
		subject := security.Subject{
			TenantID:   s.authentication.TenantID,
			UserID:     s.authentication.UserID,
			Roles:      append([]string(nil), s.authentication.Roles...),
			Scopes:     append([]string(nil), s.authentication.Scopes...),
			AuthMethod: security.AuthMethodStatic,
		}
		authenticator, err = security.NewStaticAuthenticator(subject)
		if err != nil {
			return fmt.Errorf("failed to configure authenticator: %w", err)
		}

		// Create router with AI interface
		if err := adoptLegacySessions(context.Background(), maintenanceStore, s.authentication.AdoptLegacySessions, subject); err != nil {
			return fmt.Errorf("failed to adopt legacy sessions: %w", err)
		}
	}
	router, err := engine.NewRouterWithLifecycle(agentComponent.Agent, conversationStore, maintenanceStore, authenticator, s.corsOrigins, memoryComponent.GetLifecyclePolicy(), authMiddleware...)
	if err != nil {
		return fmt.Errorf("failed to create AI router: %w", err)
	}
	s.router = router
	router.SetMatchContextValidator(engine.ProjectCatalog(s.memoryProjects))
	router.SetMemoryAuditEnabled(s.features.AuditEvents)

	// Add health check endpoint
	router.GetEngine().GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"status": "ok",
		})
	})

	// Create HTTP server
	s.srv = &http.Server{
		Addr:    net.JoinHostPort(s.host, fmt.Sprintf("%d", s.port)),
		Handler: router.GetEngine(),
	}

	s.rt.GetLogger().Info("Server starting",
		"addr", s.srv.Addr,
		"debug", s.debug)

	go func() {
		s.rt.GetLogger().Info("Server listening...", "addr", s.srv.Addr)
		if err := s.srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			s.rt.GetLogger().Error("Server failed", "error", err)
		}
	}()

	return nil
}

type legacySessionAdopter interface {
	AdoptLegacySessions(context.Context, security.AccessContext, string, string) (int, error)
}

func adoptLegacySessions(ctx context.Context, maintenance legacySessionAdopter, enabled bool, subject security.Subject) error {
	if !enabled {
		return nil
	}
	if _, err := maintenance.AdoptLegacySessions(ctx, security.SystemAccessContext(), subject.TenantID, subject.UserID); err != nil {
		return err
	}
	return nil
}

func (s *ServerComponent) Stop() error {
	if s.router != nil {
		defer func() {
			s.router = nil
		}()
		if err := s.router.Close(); err != nil {
			return err
		}
	}
	if s.srv != nil {
		s.rt.GetLogger().Info("Server shutting down")

		// Gracefully shutdown the server using Shutdown instead of Close
		// Shutdown will:
		// 1. Stop accepting new connections
		// 2. Wait for existing requests to complete (up to 10 seconds)
		// 3. Close all connections
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		// Force close if timeout occurs
		if err := s.srv.Shutdown(ctx); err != nil {
			s.rt.GetLogger().Error("Server shutdown timeout, forcing close", "error", err)
			return s.srv.Close()
		}

		s.rt.GetLogger().Info("Server shutdown gracefully completed")
		return nil
	}
	return nil
}
