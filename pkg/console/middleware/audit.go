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

package middleware

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/core/audit"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

const eventKey = "dubbo-admin.audit.event"

var requestID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// Operation returns a request-local value. Only the middleware submits it.
func Operation(c *gin.Context) *audit.AuditEvent {
	v, _ := c.Get(eventKey)
	e, _ := v.(*audit.AuditEvent)
	return e
}

type target struct{ kind, action string }

// Match the exact registered Gin patterns so unrelated POSTs and internal
// changes (e.g. the condition route backing a traffic toggle) stay out.
func Audit(rec audit.AuditRecorder) gin.HandlerFunc {
	routes := make(map[string]target)
	for path, kind := range map[string]string{
		"configurator":   string(mesh.DynamicConfigKind),
		"condition-rule": string(mesh.ConditionRouteKind),
		"tag-rule":       string(mesh.TagRouteKind),
		"affinity-rule":  string(mesh.AffinityRouteKind),
		"script-rule":    string(mesh.ScriptRouteKind),
	} {
		base := "/api/v1/" + path + "/:ruleName"
		routes["POST "+base] = target{kind, "create"}
		routes["PUT "+base] = target{kind, "update"}
		routes["DELETE "+base] = target{kind, "delete"}
		routes["POST "+base+"/versions/:versionNo/rollback"] = target{kind, "rollback"}
	}
	routes["PUT /api/v1/instance/config/trafficDisable"] = target{"Instance", "toggle"}
	routes["POST /api/v1/service/generic/invoke"] = target{"Service", "invoke"}
	var dropped atomic.Uint64
	return func(c *gin.Context) {
		spec, ok := routes[c.Request.Method+" "+c.FullPath()]
		if !ok || rec == nil {
			c.Next()
			return
		}
		start := time.Now()
		user, _ := auth.PrincipalFromContext(c)
		e := audit.AuditEvent{
			Actor: user.Subject, ActorName: user.Username, ActorType: user.AuthType,
			Module: "traffic", Action: spec.action, Mesh: c.Query("mesh"),
			ResourceKind: spec.kind, ResourceName: c.Param("ruleName"),
			Status: audit.StatusFailure, ErrorMessage: "invalid request",
			RequestID: c.GetHeader("X-Request-ID"), ClientIP: c.RemoteIP(),
		}
		if user.Provider == "local" {
			e.ActorType = audit.ActorTypeLocal
		}
		if !requestID.MatchString(e.RequestID) {
			e.RequestID = uuid.NewString()
		}
		switch spec.action {
		case "toggle":
			e.ResourceName = strings.TrimSpace(c.Query("appName")) + "@" + strings.TrimSpace(c.Query("instanceIP"))
			if disabled, err := strconv.ParseBool(c.Query("trafficDisable")); err == nil {
				e.Action = "enable"
				if disabled {
					e.Action = "disable"
				}
			}
		case "invoke":
			e.Module = "testing"
		}
		c.Set(eventKey, &e)
		finished := false
		defer func() {
			if !finished || c.Writer.Status() >= http.StatusBadRequest && e.Status == audit.StatusSuccess {
				e.Status = audit.StatusFailure
				e.ErrorMessage = "request aborted"
			}
			if e.Status == audit.StatusFailure {
				e.AfterSnapshot = ""
			}
			e.DurationMs = time.Since(start).Milliseconds()
			if err := rec.Record(c.Request.Context(), e); err != nil {
				if n := dropped.Add(1); n == 1 || n%100 == 0 {
					logger.Warnf("operation audit rejected event (total=%d, cause=%T)", n, err)
				}
			}
		}()
		c.Next()
		finished = true
	}
}
