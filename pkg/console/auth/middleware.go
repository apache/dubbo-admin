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

package auth

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

// SessionMiddleware loads an authenticated principal when the request has a valid Admin session.
func (a *AuthRuntime) SessionMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		p, _, err := a.lookup(c.Request)
		if err == nil {
			PutPrincipalInContext(c, p)
		} else if !errors.Is(err, ErrNoPrincipal) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, model.NewBizErrorResp(bizerror.New(bizerror.SessionError, ErrStorage.Error())))
			return
		}
		c.Next()
	}
}

// RequireLogin rejects requests that do not have an authenticated principal.
func RequireLogin() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if _, ok := PrincipalFromContext(ctx); !ok {
			authErr := bizerror.New(bizerror.Unauthorized, "no access, please login")
			ctx.JSON(http.StatusUnauthorized, model.NewBizErrorResp(authErr))
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}
