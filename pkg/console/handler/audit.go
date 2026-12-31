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
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/config/app"
	auditcfg "github.com/apache/dubbo-admin/pkg/config/audit"
	"github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/audit"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

func auditQuery(c *gin.Context) (audit.AuditQuery, error) {
	q := audit.AuditQuery{PageSize: 15}
	for key, values := range c.Request.URL.Query() {
		if len(values) != 1 || !utf8.ValidString(values[0]) || strings.ContainsRune(values[0], 0) {
			return q, audit.ErrInvalid
		}
		v := values[0]
		switch key {
		case "actor":
			q.Actor = v
		case "module":
			q.Module = v
		case "action":
			q.Action = v
		case "mesh":
			q.Mesh = v
		case "resourceKind":
			q.ResourceKind = v
		case "resourceName":
			q.ResourceName = v
		case "status":
			q.Status = v
		case "pageOffset", "pageSize":
			n, err := strconv.ParseUint(v, 10, 31)
			if err != nil {
				return q, audit.ErrInvalid
			}
			if key == "pageOffset" {
				q.PageOffset = int(n)
			} else {
				q.PageSize = int(n)
			}
		case "startTime", "endTime":
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				return q, audit.ErrInvalid
			}
			if key == "startTime" {
				q.StartTime = &t
			} else {
				q.EndTime = &t
			}
		default:
			return q, audit.ErrInvalid
		}
	}
	if !q.Valid() {
		return q, audit.ErrInvalid
	}
	return q, nil
}

func auditError(c *gin.Context, err error) {
	status, code, msg := http.StatusInternalServerError, bizerror.InternalError, "audit query failed"
	switch {
	case errors.Is(err, audit.ErrInvalid):
		status, code, msg = http.StatusBadRequest, bizerror.InvalidArgument, "invalid audit query"
	case errors.Is(err, audit.ErrNotFound):
		status, code, msg = http.StatusNotFound, bizerror.NotFoundError, "audit record not found"
	case errors.Is(err, audit.ErrUnavailable):
		status, msg = http.StatusServiceUnavailable, "audit service unavailable"
	}
	c.JSON(status, model.NewBizErrorResp(bizerror.New(code, msg)))
}

func ListAuditLogs(reader audit.AuditReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		if reader == nil {
			auditError(c, audit.ErrUnavailable)
			return
		}
		q, err := auditQuery(c)
		if err != nil {
			auditError(c, err)
			return
		}
		page, err := reader.List(c.Request.Context(), q)
		if err != nil {
			auditError(c, err)
			return
		}
		c.JSON(http.StatusOK, model.NewSuccessResp(model.SearchPaginationResult{
			List: page.List, PageInfo: coremodel.Pagination{Total: int(page.Total), PageSize: page.PageSize, PageOffset: page.PageOffset},
		}))
	}
}

func GetAuditLog(reader audit.AuditReader, cfg app.AdminConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		if reader == nil {
			auditError(c, audit.ErrUnavailable)
			return
		}
		id, err := uuid.Parse(c.Param("id"))
		if err != nil || id.String() != c.Param("id") {
			auditError(c, audit.ErrInvalid)
			return
		}
		item, err := reader.Get(c.Request.Context(), id.String())
		if err != nil {
			auditError(c, err)
			return
		}
		principal, _ := auth.PrincipalFromContext(c)
		if mesh := c.Query("mesh"); (mesh != "" && mesh != item.Mesh) || !traditionalAllowed(cfg.Platform, item.Mesh, principal.Subject, http.MethodGet, "") {
			auditError(c, audit.ErrNotFound)
			return
		}
		c.JSON(http.StatusOK, model.NewSuccessResp(item))
	}
}

// Never serialize the result, arguments or attachment values into the event.
// Count decoded input bytes so chunked requests get the same truncation marker.
func invocationSummary(req model.ServiceGenericInvokeReq, resp *model.ServiceGenericInvokeResp, cfg *auditcfg.Config) string {
	limit := auditcfg.DefaultMaxSnapshotBytes
	if cfg != nil {
		limit = cfg.MaxSnapshotBytes
	}
	size := 0
	for _, arg := range req.Args {
		size += len(arg)
	}
	for k, v := range req.Attachments {
		size += len(k) + len(v)
	}
	summary := map[string]any{"argumentCount": len(req.Args), "timeoutMs": req.TimeoutMs, "elapsedMs": resp.ElapsedMs}
	if len(req.MethodName) <= 128 {
		summary["methodName"] = req.MethodName
	}
	if len(req.InstanceName) <= 255 {
		summary["instanceName"] = req.InstanceName
	}
	if len(req.Args) > 0 || len(req.Attachments) > 0 {
		summary["input"] = "[REDACTED]"
	}
	if resp.RawResult != nil {
		summary["output"] = "[REDACTED]"
	}
	if size > limit {
		summary["truncated"] = true
	}
	raw, _ := json.Marshal(summary)
	return string(raw)
}
