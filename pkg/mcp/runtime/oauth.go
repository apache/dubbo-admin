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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/core/logger"
)

const (
	oidcHTTPTimeout = 10 * time.Second
	oidcRetryDelay  = 5 * time.Second
)

var errOIDCUnavailable = errors.New("OIDC discovery unavailable")

func resourcePath(mesh, serverID string) string {
	return "/mcp/" + url.PathEscape(mesh) + "/" + url.PathEscape(serverID)
}

func (h *Handler) endpointURL(mesh, serverID string) string {
	return strings.TrimSuffix(h.cfg.PublicBaseURL, "/") + resourcePath(mesh, serverID)
}

func (h *Handler) challenge(mesh, serverID string) string {
	if h.cfg.PublicBaseURL == "" || h.cfg.OAuthIssuer == "" {
		return "Bearer"
	}
	metadataURL := strings.TrimSuffix(h.cfg.PublicBaseURL, "/") + "/.well-known/oauth-protected-resource" + resourcePath(mesh, serverID)
	return fmt.Sprintf("Bearer resource_metadata=%q", metadataURL)
}

func (h *Handler) ServeProtectedResourceMetadata(mesh, serverID string, w http.ResponseWriter, r *http.Request) {
	if h.cfg.PublicBaseURL == "" || h.cfg.OAuthIssuer == "" {
		http.NotFound(w, r)
		return
	}
	// Discovery is public. Describe the resource without consulting the store
	// or disclosing publication state. Authenticated clients get scopes on 403.
	metadata := &oauthex.ProtectedResourceMetadata{
		Resource:               h.endpointURL(mesh, serverID),
		AuthorizationServers:   []string{h.cfg.OAuthIssuer},
		BearerMethodsSupported: []string{"header"},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(metadata)
}

func newOIDCVerifier(cfg *app.MCPConfig, now func() time.Time) OAuthVerifier {
	if cfg == nil || cfg.OAuthIssuer == "" || cfg.PublicBaseURL == "" {
		return nil
	}
	client := &http.Client{Timeout: oidcHTTPTimeout}
	var (
		mu         sync.Mutex
		provider   *oidc.Provider
		retryAfter time.Time
	)
	// Share discovery and the provider's signing keys across all resources.
	// Only discovery is serialized. Token verification runs outside the lock.
	discover := func(ctx context.Context) (*oidc.Provider, error) {
		mu.Lock()
		defer mu.Unlock()
		if provider != nil {
			return provider, nil
		}
		if now().Before(retryAfter) {
			return nil, errOIDCUnavailable
		}
		p, err := oidc.NewProvider(oidc.ClientContext(ctx, client), cfg.OAuthIssuer)
		if err != nil {
			if ctx.Err() == nil {
				retryAfter = now().Add(oidcRetryDelay)
				logger.Sugar().Warnw("MCP OIDC discovery failed", "issuer", cfg.OAuthIssuer, "error", err)
			}
			return nil, errOIDCUnavailable
		}
		provider = p
		return provider, nil
	}
	return func(ctx context.Context, token, resource string) (OAuthClaims, error) {
		p, err := discover(ctx)
		if err != nil {
			return OAuthClaims{}, err
		}
		// The global audience can further restrict a token, never replace the
		// required audience for this exact mesh and server.
		verifier := p.Verifier(&oidc.Config{ClientID: resource})
		idToken, err := verifier.Verify(ctx, token)
		if err != nil {
			return OAuthClaims{}, err
		}
		if cfg.OAuthAudience != "" && !slices.Contains(idToken.Audience, cfg.OAuthAudience) {
			return OAuthClaims{}, errUnauthorized
		}
		var claims struct {
			Scope string   `json:"scope"`
			Scp   []string `json:"scp"`
		}
		if err := idToken.Claims(&claims); err != nil {
			return OAuthClaims{}, err
		}
		scopes := append(claims.Scp, strings.Fields(claims.Scope)...)
		slices.Sort(scopes)
		return OAuthClaims{Subject: idToken.Subject, Scopes: slices.Compact(scopes)}, nil
	}
}
