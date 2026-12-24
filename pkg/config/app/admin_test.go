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

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/config"
	"github.com/apache/dubbo-admin/pkg/config/console"
	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/config/versioning"
)

func TestAdminConfigSanitizeRetainsDefaultRuleVersioning(t *testing.T) {
	cfg := DefaultAdminConfig()
	cfg.RuleVersioning = nil

	cfg.Sanitize()

	require.NotNil(t, cfg.RuleVersioning)
	assert.Equal(t, versioning.DefaultMaxVersionsPerRule, cfg.RuleVersioning.MaxVersionsPerRule)
}

func TestAdminConfigValidateRejectsMissingConsole(t *testing.T) {
	t.Setenv(configauth.SessionSecretEnvVar, "0123456789abcdef0123456789abcdef")
	cfg := DefaultAdminConfig()

	err := cfg.Validate()
	require.ErrorContains(t, err, "console config is needed")
}

func TestConfigLoadFailsClosedForMissingOrEmptyConsole(t *testing.T) {
	t.Setenv(configauth.SessionSecretEnvVar, "0123456789abcdef0123456789abcdef")
	tests := []struct {
		name      string
		contents  string
		wantError string
	}{
		{name: "missing", contents: "discovery: []\n", wantError: "console config is needed"},
		{name: "null", contents: "console: null\n", wantError: "console config is needed"},
		{name: "empty object", contents: "console: {}\n", wantError: "invalid gin mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.contents), 0600))

			cfg := DefaultAdminConfig()
			err := config.Load(path, &cfg)
			require.ErrorContains(t, err, tt.wantError)
		})
	}
}

func TestConfigLoadUsesSessionSecretFromEnvironment(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	t.Setenv(configauth.SessionSecretEnvVar, secret)
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := `console:
  ginMode: release
  port: 8888
  auth:
    user: admin
    password: test-password
    expirationTime: 3600
    sessionSecret: ""
discovery:
  - id: test
    name: test
    type: mock
`
	require.NoError(t, os.WriteFile(path, []byte(contents), 0600))

	cfg := DefaultAdminConfig()
	require.NoError(t, config.Load(path, &cfg))
	assert.Equal(t, secret, cfg.Console.Auth.SessionSecret)
}

func TestConfigLoadRejectsMissingSessionSecret(t *testing.T) {
	t.Setenv(configauth.SessionSecretEnvVar, "")
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := `console:
  ginMode: release
  port: 8888
  auth:
    user: admin
    password: test-password
    expirationTime: 3600
    sessionSecret: ""
discovery:
  - id: test
    name: test
    type: mock
`
	require.NoError(t, os.WriteFile(path, []byte(contents), 0600))

	cfg := DefaultAdminConfig()
	err := config.Load(path, &cfg)
	require.ErrorContains(t, err, "sessionSecret")
}

func TestAdminConfigRejectsNegativeMCPGrace(t *testing.T) {
	cfg := DefaultAdminConfig()
	cfg.MCP = &MCPConfig{Enabled: true, InactiveGraceSeconds: -1}
	require.ErrorContains(t, cfg.Validate(), "mcp.inactiveGraceSeconds")
}

func TestMCPOAuthConfiguration(t *testing.T) {
	for _, origin := range []string{
		"", "/relative", "http://mcp.example", "https://user@mcp.example", "https://mcp.example/path",
		"https://mcp.example?x=1", "https://mcp.example#fragment", "https://mcp.example#", "https://:8443", "https://mcp.example:bad",
	} {
		cfg := DefaultAdminConfig()
		cfg.MCP = &MCPConfig{Enabled: true, OAuthIssuer: "https://id.example", PublicBaseURL: origin}
		require.ErrorContains(t, cfg.Validate(), "mcp.publicBaseURL", origin)
	}
	for _, origin := range []string{"https://mcp.example:8443/", "http://localhost:8888", "http://[::1]:8888"} {
		cfg := &MCPConfig{Enabled: true, OAuthIssuer: "https://id.example/tenant", PublicBaseURL: origin}
		require.NoError(t, cfg.Validate())
	}
	require.NoError(t, (&MCPConfig{Enabled: true}).Validate())
	require.ErrorContains(t, (&MCPConfig{Enabled: true, OAuthAudience: "admin"}).Validate(), "mcp.oauthIssuer")
	require.ErrorContains(t, (&MCPConfig{Enabled: true, OAuthIssuer: "http://id.example", PublicBaseURL: "https://mcp.example"}).Validate(), "mcp.oauthIssuer")
}

func TestZooKeeperMySQLMeshLength(t *testing.T) {
	t.Setenv(configauth.SessionSecretEnvVar, strings.Repeat("s", 32))
	cfg := DefaultAdminConfig()
	cfg.Console = console.DefaultConsoleConfig()
	cfg.Store.Type = store.MySQL
	zk := &discovery.Config{ID: strings.Repeat("界", 191), Name: "zk", Type: discovery.Zookeeper}
	zk.Address.Registry = "zookeeper://localhost:2181"
	cfg.Discovery = []*discovery.Config{zk}
	require.NoError(t, cfg.Validate())
	zk.ID += "x"
	require.ErrorContains(t, cfg.Validate(), "191")
	cfg.Store.Type = store.Postgres
	require.NoError(t, cfg.Validate())
}
