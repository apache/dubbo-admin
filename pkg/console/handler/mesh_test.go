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
	"testing"

	"github.com/stretchr/testify/require"

	appcfg "github.com/apache/dubbo-admin/pkg/config/app"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	enginecfg "github.com/apache/dubbo-admin/pkg/config/engine"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

func TestListMeshes(t *testing.T) {
	tests := []struct {
		name     string
		cfg      appcfg.AdminConfig
		expected []model.MeshResp
	}{
		{
			name: "excludes kubernetes engine when discovery is configured",
			cfg: appcfg.AdminConfig{
				Discovery: []*discoverycfg.Config{
					{ID: "nacos2.5", Name: "nacos2.5-standalone", Type: discoverycfg.Nacos2},
				},
				Engine: &enginecfg.Config{
					ID:   "default",
					Name: "dubbo-admin-rke2",
					Type: enginecfg.Kubernetes,
				},
			},
			expected: []model.MeshResp{
				{ID: "nacos2.5", Name: "nacos2.5-standalone", Type: string(discoverycfg.Nacos2)},
			},
		},
		{
			name: "preserves multiple discoveries and excludes engine",
			cfg: appcfg.AdminConfig{
				Discovery: []*discoverycfg.Config{
					{ID: "nacos2.5", Name: "nacos-main", Type: discoverycfg.Nacos2},
					{ID: "zk3.6", Name: "zk-main", Type: discoverycfg.Zookeeper},
				},
				Engine: &enginecfg.Config{
					ID:   "default",
					Name: "k8s-prod",
					Type: enginecfg.Kubernetes,
				},
			},
			expected: []model.MeshResp{
				{ID: "nacos2.5", Name: "nacos-main", Type: string(discoverycfg.Nacos2)},
				{ID: "zk3.6", Name: "zk-main", Type: string(discoverycfg.Zookeeper)},
			},
		},
		{
			name: "falls back to non-mock engine when no discovery is configured",
			cfg: appcfg.AdminConfig{
				Engine: &enginecfg.Config{
					ID:   "default",
					Name: "k8s-only",
					Type: enginecfg.Kubernetes,
				},
			},
			expected: []model.MeshResp{
				{ID: "default", Name: "k8s-only", Type: string(enginecfg.Kubernetes)},
			},
		},
		{
			name: "returns empty list when only mock engine is configured",
			cfg: appcfg.AdminConfig{
				Engine: &enginecfg.Config{
					ID:   "mock",
					Name: "mock",
					Type: enginecfg.Mock,
				},
			},
			expected: []model.MeshResp{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := observabilityHandlerTestContext{cfg: tt.cfg}
			c, recorder := testGinContext()
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/meshes", nil)

			ListMeshes(ctx)(c)

			require.Equal(t, http.StatusOK, recorder.Code)
			var resp struct {
				Code    string           `json:"code"`
				Message string           `json:"message"`
				Data    []model.MeshResp `json:"data"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
			require.Equal(t, "Success", resp.Code)
			require.Equal(t, tt.expected, resp.Data)
		})
	}
}
