/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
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
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/apache/dubbo-admin/pkg/config/app"
	"github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/console/util"
	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

type platformClient struct {
	target app.PlatformTarget
	client *http.Client
}

func RegisterPlatform(group *gin.RouterGroup, targets []app.PlatformTarget) error {
	clients := map[string]platformClient{}
	for _, target := range targets {
		if err := target.Validate(); err != nil {
			return err
		}
		data, err := os.ReadFile(target.CAFile)
		if err != nil {
			return err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			return fmt.Errorf("invalid platform CA for %s", target.ID)
		}
		clients[target.ID] = platformClient{target: target, client: &http.Client{Timeout: 25 * time.Second,
			Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, IdleConnTimeout: 60 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	}
	group.GET("/targets", func(c *gin.Context) {
		user, _ := auth.PrincipalFromContext(c)
		entries := []gin.H{}
		for _, t := range targets {
			if t.Allows(user.Subject, false) {
				entries = append(entries, gin.H{"reviewRequired": len(t.Approvers) > 0, "approve": t.CanApprove(user.Subject), "subject": user.Subject, "id": t.ID, "namespace": t.Namespace, "traditional": t.Traditional, "zookeeper": t.Zookeeper, "publish": t.Allows(user.Subject, true), "bind": t.CanBind(user.Subject), "rollback": t.CanRollback(user.Subject)})
			}
		}
		c.JSON(http.StatusOK, model.NewSuccessResp(entries))
	})
	operation := func(action string) gin.HandlerFunc {
		return func(c *gin.Context) {
			user, ok := auth.PrincipalFromContext(c)
			client, exists := clients[c.Param("target")]
			if !ok || !exists || !client.target.Allows(user.Subject, false) || action == "bind" && !client.target.CanBind(user.Subject) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			request := controller.Operation{Cluster: client.target.ID, Namespace: client.target.Namespace, Name: c.Param("service"), Actor: user.Subject}
			if c.Request.Method == http.MethodPost {
				if c.ContentType() != "application/json" {
					c.AbortWithStatus(http.StatusUnsupportedMediaType)
					return
				}
				var payload any = &request.Change
				if action == "review" {
					payload = &request.Decision
				}
				if action == "bind" {
					payload = &request.Binding
				}
				if err := workload.Decode(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10), payload); err != nil {
					util.HandleArgumentError(c, err)
					return
				}
			}
			canSubmit := func(actor string, rollback bool) bool {
				if rollback {
					return client.target.CanRollback(actor)
				}
				return client.target.Allows(actor, true)
			}
			needsReview := len(client.target.Approvers) > 0
			if (action == "publish" || action == "submit") && (needsReview != (action == "submit") || !canSubmit(user.Subject, request.Change.Rollback != nil)) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			if action == "review" && (!client.target.CanApprove(user.Subject) || request.Decision.Actor == user.Subject || request.Decision.Reviewer != "" ||
				request.Decision.Approve && !canSubmit(request.Decision.Actor, request.Decision.Rollback)) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			data, err := client.perform(c, action, request)
			if err != nil {
				util.HandleServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, model.NewSuccessResp(data))
		}
	}
	group.GET("/targets/:target/bridges", operation("bridges"))
	group.GET("/targets/:target/bindings", operation("bindings"))
	group.POST("/targets/:target/bindings", operation("bind"))
	group.GET("/targets/:target/services", operation("catalog"))
	group.GET("/targets/:target/services/:service", operation("detail"))
	group.POST("/targets/:target/services/:service/preview", operation("preview"))
	group.POST("/targets/:target/services/:service/publish", operation("publish"))
	group.POST("/targets/:target/services/:service/submit", operation("submit"))
	group.POST("/targets/:target/services/:service/review", operation("review"))
	return nil
}

func (p platformClient) perform(c *gin.Context, action string, op controller.Operation) (json.RawMessage, error) {
	data, err := json.Marshal(op)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, p.target.Endpoint+controller.OperationPath+action, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	token, err := os.ReadFile(p.target.TokenFile)
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return nil, fmt.Errorf("console identity unavailable")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("platform controller unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("controller rejected change: %s", strings.TrimSpace(string(body)))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("controller returned HTTP %d", resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if err != nil || len(data) > 8<<20 || !json.Valid(data) {
		return nil, fmt.Errorf("invalid controller response")
	}
	return data, nil
}

// Unlinked discovery sources keep the original Admin authorization model.
// Only the registered traditional counterpart is subject to its platform roles.
func traditionalAllowed(targets []app.PlatformTarget, mesh, actor, method, path string) bool {
	for _, target := range targets {
		if !target.OwnsCatalog(mesh) {
			continue
		}
		if method == http.MethodGet {
			return target.Allows(actor, false)
		}
		if strings.HasSuffix(path, "/rollback") {
			return target.CanRollback(actor)
		}
		return target.Allows(actor, true)
	}
	return true
}

// Only callers allowed to read every linked registry can run unscoped
// queries. A write must always select exactly one configured legacy source.
func TraditionalAccess(cfg app.AdminConfig) gin.HandlerFunc {
	linked := false
	for _, target := range cfg.Platform {
		linked = linked || target.HasCatalog()
	}
	return func(c *gin.Context) {
		if !linked {
			return
		}
		user, ok := auth.PrincipalFromContext(c)
		values := c.QueryArray("mesh")
		if !ok || len(values) > 1 {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		mesh, method, path := c.Query("mesh"), c.Request.Method, c.FullPath()
		if mesh == "" || path == "/api/v1/promQL/query" || path == "/api/v1/prometheus" {
			for _, target := range cfg.Platform {
				if target.HasCatalog() && (method != http.MethodGet || !target.Allows(user.Subject, false)) {
					c.AbortWithStatus(http.StatusForbidden)
					return
				}
			}
			return
		}
		if cfg.FindDiscovery(mesh) != nil || (cfg.Engine != nil && cfg.Engine.ID == mesh) {
			if traditionalAllowed(cfg.Platform, mesh, user.Subject, method, path) {
				return
			}
		} else if method == http.MethodGet && (path == "/api/v1/overview" || path == "/api/v1/metadata") {
			for _, target := range cfg.Platform {
				if target.ID == mesh && target.Allows(user.Subject, false) {
					return
				}
			}
		}
		c.AbortWithStatus(http.StatusForbidden)
	}
}
