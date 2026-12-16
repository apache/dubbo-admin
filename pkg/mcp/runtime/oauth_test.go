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
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	jose "github.com/go-jose/go-jose/v4"
	josejwt "github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/app"
	corediscovery "github.com/apache/dubbo-admin/pkg/core/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

const testResource = "https://mcp.example/mcp/mesh-1/server-1"

type testIssuer struct {
	url         string
	signer      jose.Signer
	discoveries atomic.Int32
}

func newTestIssuer(t *testing.T, failFirst bool) *testIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	const keyID = "mcp-key"
	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.RS256, Key: key,
	}, (&jose.SignerOptions{}).WithType("JWT").WithHeader(jose.HeaderKey("kid"), keyID))
	require.NoError(t, err)
	issuer := &testIssuer{signer: signer}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			if issuer.discoveries.Add(1) == 1 && failFirst {
				http.Error(w, "IdP internal error", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":   issuer.url,
				"jwks_uri": issuer.url + "/jwks",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
				Key: &key.PublicKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig",
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	issuer.url = provider.URL
	return issuer
}

func (i *testIssuer) sign(t *testing.T, audience any, overrides map[string]any) string {
	t.Helper()
	claims := map[string]any{
		"iss": i.url, "sub": "user-1", "aud": audience,
		"exp":   time.Now().Add(time.Minute).Unix(),
		"scope": "orders:read orders:write",
	}
	for key, value := range overrides {
		claims[key] = value
	}
	token, err := josejwt.Signed(i.signer).Claims(claims).Serialize()
	require.NoError(t, err)
	return token
}

func TestOIDCVerifierValidatesIssuerAudienceExpiryAndScope(t *testing.T) {
	issuer := newTestIssuer(t, false)
	verify := newOIDCVerifier(&app.MCPConfig{
		OAuthIssuer: issuer.url, PublicBaseURL: "https://mcp.example", OAuthAudience: "dubbo-admin",
	}, time.Now)
	sign := func(overrides map[string]any) string {
		return issuer.sign(t, []string{"dubbo-admin", testResource}, overrides)
	}
	claims, err := verify(context.Background(), sign(map[string]any{"scp": []string{"orders:read"}}), testResource)
	require.NoError(t, err)
	require.Equal(t, "user-1", claims.Subject)
	require.ElementsMatch(t, []string{"orders:read", "orders:write"}, claims.Scopes)
	for _, overrides := range []map[string]any{
		{"iss": "https://other.example"},
		{"aud": "dubbo-admin"},
		{"aud": testResource},
		{"exp": time.Now().Add(-time.Minute).Unix()},
		{"nbf": time.Now().Add(10 * time.Minute).Unix()},
	} {
		_, err := verify(context.Background(), sign(overrides), testResource)
		require.Error(t, err, overrides)
	}
}

func TestOAuthScopesAndResourceIsolation(t *testing.T) {
	ctx, _, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
	issuer := newTestIssuer(t, false)
	ctx.config.MCP.OAuthIssuer = issuer.url
	ctx.config.MCP.PublicBaseURL = "https://mcp.example/"
	invoker := &captureInvoker{}
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: invoker}))
	token := issuer.sign(t, testResource, nil)
	require.Equal(t, http.StatusOK, postMCP(t, engine, token, initializeMessage()).Code)
	const call = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"arg0":"value"}}}`
	for _, target := range []struct {
		mesh, name string
		scopes     []string
	}{
		{"mesh-1", "server-2", []string{"orders:read"}},
		{"mesh-2", "server-1", nil},
	} {
		server := meshresource.NewMCPServerResourceWithAttributes(target.name, target.mesh)
		server.Spec.Published = &meshproto.MCPPublishedSnapshot{
			Revision: 1,
			Snapshot: &meshproto.MCPServerSnapshot{RequiredOauthScopes: target.scopes},
		}
		require.NoError(t, ctx.ResourceManager().Add(server))
		path := "/mcp/" + target.mesh + "/" + target.name
		require.Equal(t, http.StatusUnauthorized, postMCPTo(t, engine, path, token, initializeMessage()).Code)
		ownToken := issuer.sign(t, "https://mcp.example"+path, nil)
		require.Equal(t, http.StatusOK, postMCPTo(t, engine, path, ownToken, initializeMessage()).Code)
		require.Equal(t, http.StatusUnauthorized, postMCP(t, engine, ownToken, call).Code)
	}
	draft := meshresource.NewMCPServerResourceWithAttributes("draft", "mesh-1")
	draft.Spec.Draft = &meshproto.MCPServerSnapshot{Description: "unpublished"}
	require.NoError(t, ctx.ResourceManager().Add(draft))
	for _, path := range []string{"/mcp/mesh-1/draft", "/mcp/mesh-1/missing"} {
		ownToken := issuer.sign(t, "https://mcp.example"+path, nil)
		resp := postMCPTo(t, engine, path, ownToken, initializeMessage())
		require.Equal(t, http.StatusUnauthorized, resp.Code)
		require.Equal(t, "Unauthorized\n", resp.Body.String())
	}
	for _, overrides := range []map[string]any{{"sub": ""}, {"aud": "dubbo-admin"}, {"aud": "http://example.test/mcp/mesh-1/server-1"}} {
		response := postMCP(t, engine, issuer.sign(t, testResource, overrides), initializeMessage())
		require.Equal(t, http.StatusUnauthorized, response.Code)
	}
	missingScope := issuer.sign(t, testResource, map[string]any{"scope": "orders:write"})
	response := postMCP(t, engine, missingScope, call)
	require.Equal(t, http.StatusForbidden, response.Code)
	require.Contains(t, response.Header().Get("WWW-Authenticate"), `error="insufficient_scope", scope="orders:read"`)
	require.EqualValues(t, 1, issuer.discoveries.Load())
	require.Zero(t, invoker.count())
	require.Equal(t, http.StatusOK, postMCP(t, engine, token, call).Code)
	require.Equal(t, 1, invoker.count())
}

func TestOIDCDiscoveryIsLazyAndRecoversAfterBackoff(t *testing.T) {
	ctx, apiKey, _ := newRuntimeFixture(t, corediscovery.SyncState{}, true)
	issuer := newTestIssuer(t, true)
	ctx.config.MCP.OAuthIssuer = issuer.url
	ctx.config.MCP.PublicBaseURL = "https://mcp.example"
	now := time.Now()
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{
		Invoker: &captureInvoker{}, Now: func() time.Time { return now },
	}))
	require.Zero(t, issuer.discoveries.Load())
	require.Equal(t, http.StatusOK, postMCP(t, engine, apiKey, initializeMessage()).Code)
	require.Zero(t, issuer.discoveries.Load())
	token := issuer.sign(t, testResource, nil)
	for range 2 {
		resp := postMCP(t, engine, token, initializeMessage())
		require.Equal(t, http.StatusServiceUnavailable, resp.Code)
		require.NotContains(t, resp.Body.String(), "IdP internal error")
	}
	require.EqualValues(t, 1, issuer.discoveries.Load())
	require.Equal(t, http.StatusOK, postMCP(t, engine, apiKey, initializeMessage()).Code)

	now = now.Add(oidcRetryDelay)
	results := make(chan int, 8)
	for range cap(results) {
		go func() {
			results <- postMCP(t, engine, token, initializeMessage()).Code
		}()
	}
	for range cap(results) {
		require.Equal(t, http.StatusOK, <-results)
	}
	require.EqualValues(t, 2, issuer.discoveries.Load())
}
