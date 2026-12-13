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

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	appcfg "github.com/apache/dubbo-admin/pkg/config/app"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	observabilitycfg "github.com/apache/dubbo-admin/pkg/config/observability"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

func TestSanitizeMetadataURL(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "plain url unchanged",
			input:    "http://127.0.0.1:9090",
			expected: "http://127.0.0.1:9090",
		},
		{
			name:     "strips userinfo password",
			input:    "https://admin:s3cr3t@grafana.internal:3000/grafana",
			expected: "https://grafana.internal:3000/grafana",
		},
		{
			name:     "strips nacos.password and keeps non-sensitive params",
			input:    "nacos://127.0.0.1:8848?nacos.username=nacos&nacos.password=nacos123&namespace=public",
			expected: "nacos://127.0.0.1:8848?nacos.username=nacos&namespace=public",
		},
		{
			name:     "strips token and secret query params",
			input:    "http://prom.internal:9090/api?token=abc&api_key=xyz&secret=123&env=prod",
			expected: "http://prom.internal:9090/api?env=prod",
		},
		{
			name:     "strips token-only userinfo",
			input:    "https://ghp_secretToken@grafana.internal:3000/grafana",
			expected: "https://grafana.internal:3000/grafana",
		},
		{
			name:     "preserves clean scheme-less host:port",
			input:    "127.0.0.1:2181",
			expected: "127.0.0.1:2181",
		},
		{
			name:     "preserves comma-separated zk cluster addresses",
			input:    "127.0.0.1:2181,127.0.0.2:2181",
			expected: "127.0.0.1:2181,127.0.0.2:2181",
		},
		{
			name:     "preserves non-sensitive query params like authorId",
			input:    "http://grafana:3000/?orgId=1&authorId=7",
			expected: "http://grafana:3000/?authorId=7&orgId=1",
		},
		{
			name:     "strips exact auth query param",
			input:    "http://grafana:3000/?orgId=1&auth=secret&auth_token=tok",
			expected: "http://grafana:3000/?orgId=1",
		},
		{
			name:     "discards malformed url with credentials",
			input:    "http://user:s3cr3t@bad host:8848/%zz",
			expected: "",
		},
		{
			name:     "strips hyphenated credential query params",
			input:    "https://grafana.example/?api-key=topsecret&access-key-id=ak123&env=prod",
			expected: "https://grafana.example/?env=prod",
		},
		{
			name:     "rejects scheme-less opaque url containing credentials",
			input:    "user:pass@host:2181",
			expected: "",
		},
		{
			name:     "drops malformed query string instead of preserving raw secrets",
			input:    "nacos://127.0.0.1:8848?bad=%ZZ;nacos.password=topsecret",
			expected: "nacos://127.0.0.1:8848",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, sanitizeMetadataURL(tt.input))
		})
	}
}

func TestAdminMetadataSanitizesCredentials(t *testing.T) {
	promURL, err := url.Parse("http://user:pass@127.0.0.1:9090?token=secret-token")
	require.NoError(t, err)
	grafanaURL, err := url.Parse("http://127.0.0.1:3000/grafana?api_key=abc")
	require.NoError(t, err)

	ctx := observabilityHandlerTestContext{
		cfg: appcfg.AdminConfig{
			Discovery: []*discoverycfg.Config{
				{
					ID:   "nacos2.5",
					Name: "nacos2.5",
					Type: discoverycfg.Nacos2,
					Address: discoverycfg.AddressConfig{
						Registry:       "nacos://127.0.0.1:8848?nacos.username=nacos&nacos.password=topsecret",
						MetadataReport: "nacos://127.0.0.1:8848?password=meta-secret",
						ConfigCenter:   "nacos://user:cfg-pass@127.0.0.1:8848?group=DEFAULT_GROUP",
					},
				},
			},
			Observability: &observabilitycfg.Config{
				PrometheusBaseURL: promURL,
				GrafanaBaseURL:    grafanaURL,
			},
		},
	}

	c, recorder := testGinContext()
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/metadata?mesh=nacos2.5", nil)

	AdminMetadata(ctx)(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var resp struct {
		Code string              `json:"code"`
		Data model.AdminMetadata `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, "Success", resp.Code)
	require.Equal(t, "nacos://127.0.0.1:8848?nacos.username=nacos", resp.Data.Registry)
	require.Equal(t, "nacos://127.0.0.1:8848", resp.Data.Metadata)
	require.Equal(t, "nacos://127.0.0.1:8848?group=DEFAULT_GROUP", resp.Data.Config)
	require.Equal(t, "http://127.0.0.1:9090", resp.Data.Prometheus)
	require.Equal(t, "http://127.0.0.1:3000/grafana", resp.Data.Grafana)
}
