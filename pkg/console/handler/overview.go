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
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/counter"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/console/util"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

func AdminMetadata(ctx consolectx.Context) gin.HandlerFunc {
	return func(c *gin.Context) {
		mesh, exists := c.GetQuery("mesh")
		if !exists {
			util.HandleServiceError(c, bizerror.New(bizerror.InvalidArgument, "mesh is required"))
			return
		}
		var registryAddr string
		var metadataAddr string
		var configAddr string
		cfg := ctx.Config()
		if d := cfg.FindDiscovery(mesh); d != nil {
			registryAddr = d.Address.Registry
			metadataAddr = d.Address.MetadataReport
			configAddr = d.Address.ConfigCenter
		}
		var prometheusURL string
		var grafanaURL string
		if cfg.Observability.PrometheusBaseURL != nil {
			prometheusURL = cfg.Observability.PrometheusBaseURL.String()
		}
		if cfg.Observability.GrafanaBaseURL != nil {
			grafanaURL = cfg.Observability.GrafanaBaseURL.String()
		}
		metadata := model.AdminMetadata{
			Registry:   sanitizeMetadataURL(registryAddr),
			Metadata:   sanitizeMetadataURL(metadataAddr),
			Config:     sanitizeMetadataURL(configAddr),
			Prometheus: sanitizeMetadataURL(prometheusURL),
			Grafana:    sanitizeMetadataURL(grafanaURL),
			Tracing:    "",
		}
		c.JSON(http.StatusOK, model.NewSuccessResp(metadata))
	}
}

func isSensitiveQueryKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, token := range []string{"password", "passwd", "pwd", "secret", "token", "apikey", "api_key", "accesskey", "access_key", "secretkey", "secret_key", "auth"} {
		if lower == token || strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func sanitizeMetadataURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if parsed.User != nil {
		if _, hasPassword := parsed.User.Password(); hasPassword {
			parsed.User = nil
		}
	}
	if parsed.RawQuery != "" {
		query := parsed.Query()
		changed := false
		for key := range query {
			if isSensitiveQueryKey(key) {
				query.Del(key)
				changed = true
			}
		}
		if changed {
			parsed.RawQuery = query.Encode()
		}
	}
	return parsed.String()
}

// ClusterOverview get cluster overview
func ClusterOverview(ctx consolectx.Context) gin.HandlerFunc {
	return func(c *gin.Context) {
		resp := model.NewOverviewResp()
		if counterMgr := ctx.CounterManager(); counterMgr != nil {
			mesh := c.Query("mesh")

			if mesh != "" {
				resp.AppCount = counterMgr.CountByMesh(meshresource.ApplicationKind, mesh)
				resp.ServiceCount = counterMgr.CountByMesh(meshresource.ServiceProviderMetadataKind, mesh)
				resp.InsCount = counterMgr.CountByMesh(meshresource.InstanceKind, mesh)
				resp.Protocols = counterMgr.DistributionByMesh(counter.ProtocolCounter, mesh)
				resp.Releases = counterMgr.DistributionByMesh(counter.ReleaseCounter, mesh)
				resp.Discoveries = counterMgr.DistributionByMesh(counter.DiscoveryCounter, mesh)
			} else {
				resp.AppCount = counterMgr.Count(meshresource.ApplicationKind)
				resp.ServiceCount = counterMgr.Count(meshresource.ServiceProviderMetadataKind)
				resp.InsCount = counterMgr.Count(meshresource.InstanceKind)
				resp.Protocols = counterMgr.Distribution(counter.ProtocolCounter)
				resp.Releases = counterMgr.Distribution(counter.ReleaseCounter)
				resp.Discoveries = counterMgr.Distribution(counter.DiscoveryCounter)
			}
		}
		c.JSON(http.StatusOK, model.NewSuccessResp(resp))
	}
}
