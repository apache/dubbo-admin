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

package console

import (
	"errors"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	ginzap "github.com/gin-contrib/zap"
	"github.com/gin-gonic/gin"

	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/console/auth"
	"github.com/apache/dubbo-admin/pkg/core/leader"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

func initAuth(ctx runtime.BuilderContext) (*auth.AuthRuntime, error) {
	cfg := ctx.Config()
	if cfg.Store.Type == storecfg.Memory {
		return auth.NewMemoryRuntime(cfg.Console.Auth), nil
	}
	component, err := ctx.GetActivatedComponent(runtime.ResourceStore)
	if err != nil {
		return nil, err
	}
	source, ok := component.(leader.DBSource)
	if !ok {
		return nil, errors.New("resource store does not provide a shared database")
	}
	db, ok := source.GetDB()
	if !ok || db == nil {
		return nil, auth.ErrStorage
	}
	return auth.NewDatabaseRuntime(ctx.AppContext(), cfg.Console.Auth, db)
}

func installLogging(r *gin.Engine) {
	// ginzap captures the raw query before calling Next. RecoveryWithZap also
	// dumps cookies and the request URI, even with stack traces disabled.
	r.Use(ginzap.GinzapWithConfig(logger.Logger(), &ginzap.Config{
		TimeFormat: time.RFC3339, UTC: true,
		Skipper: func(c *gin.Context) bool { return strings.HasPrefix(c.Request.URL.Path, "/api/v1/auth/") },
	}))
	r.Use(func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				logger.Errorf("panic handling %s %s\n%s", c.Request.Method, c.FullPath(), debug.Stack())
				c.AbortWithStatus(http.StatusInternalServerError)
			}
		}()
		if strings.HasPrefix(c.Request.URL.Path, "/api/v1/auth/") {
			c.Header("Cache-Control", "no-store")
			c.Header("Referrer-Policy", "no-referrer")
		}
		c.Next()
	})
}
