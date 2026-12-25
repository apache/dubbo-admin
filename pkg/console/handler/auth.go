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
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
	consoleauth "github.com/apache/dubbo-admin/pkg/console/auth"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

type AuthHandler struct {
	config  *configauth.Config
	service *consoleauth.Service
	runtime *consoleauth.AuthRuntime
}

type providersResponse struct {
	Methods   []string                     `json:"methods"`
	Providers []consoleauth.PublicProvider `json:"providers"`
}

func NewAuthHandler(ctx consolectx.Context, runtime *consoleauth.AuthRuntime) (*AuthHandler, error) {
	cfg := ctx.Config().Console.Auth
	service, err := consoleauth.NewServiceWithTransactionStore(ctx.AppContext(), cfg.Providers, nil, runtime.Transactions)
	if err != nil {
		return nil, err
	}
	return &AuthHandler{config: cfg, service: service, runtime: runtime}, nil
}

func (h *AuthHandler) Login(c *gin.Context) {
	if !slices.Contains(h.config.Methods, configauth.MethodPassword) {
		c.JSON(http.StatusNotFound, model.NewBizErrorResp(bizerror.New(bizerror.NotFoundError, "password login is not enabled")))
		return
	}
	user := c.PostForm("user")
	password := c.PostForm("password")
	if user != h.config.User || password != h.config.Password {
		c.JSON(http.StatusUnauthorized, model.NewBizErrorResp(bizerror.New(bizerror.Unauthorized, "username or password is not correct!")))
		return
	}
	previous, err := h.runtime.CurrentID(c.Request)
	if err == nil {
		err = h.runtime.Issue(c.Writer, c.Request, previous, consoleauth.LocalPrincipal(user))
	}
	if err != nil {
		writeSessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, model.NewSuccessResp(true))
}

func (h *AuthHandler) Logout(c *gin.Context) {
	if err := h.runtime.Logout(c.Writer, c.Request); err != nil {
		writeSessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, model.NewSuccessResp(true))
}

func (h *AuthHandler) Providers(c *gin.Context) {
	c.JSON(http.StatusOK, model.NewSuccessResp(providersResponse{
		Methods: append([]string{}, h.config.Methods...), Providers: h.service.PublicProviders(),
	}))
}

func (h *AuthHandler) ProviderLogin(c *gin.Context) {
	previous, err := h.runtime.CurrentID(c.Request)
	if err != nil {
		writeSessionError(c, err)
		return
	}
	tx, target, err := h.service.BeginContext(c.Request.Context(), c.Param("provider"))
	if err != nil {
		writeProviderError(c, err)
		return
	}
	if err = h.runtime.SetReference(c.Writer, tx, previous); err != nil {
		writeSessionError(c, err)
		return
	}
	c.Redirect(http.StatusFound, target)
}

func (h *AuthHandler) ProviderCallback(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) != 1 || q.Has("error") {
		writeProviderError(c, consoleauth.ErrStateMismatch)
		return
	}
	tx, previous, err := h.runtime.Reference(c.Request)
	if err != nil {
		writeProviderError(c, err)
		return
	}
	principal, err := h.service.Complete(c.Request.Context(), c.Param("provider"), q.Get("state"), q.Get("code"), tx)
	if err != nil {
		writeProviderError(c, err)
		return
	}
	target, err := h.service.PostLoginRedirectURL(tx.ProviderID)
	if err != nil {
		writeProviderError(c, err)
		return
	}
	if err = h.runtime.Issue(c.Writer, c.Request, previous, principal); err != nil {
		writeSessionError(c, err)
		return
	}
	c.Redirect(http.StatusFound, target)
}

func (h *AuthHandler) UserInfo(c *gin.Context) {
	principal, ok := consoleauth.PrincipalFromContext(c)
	if !ok {
		writeUnauthorized(c)
		return
	}
	c.JSON(http.StatusOK, model.NewSuccessResp(principal))
}

func writeProviderError(c *gin.Context, err error) {
	status := http.StatusBadRequest
	code := bizerror.InvalidArgument
	message := "OAuth authentication failed"
	switch {
	case errors.Is(err, consoleauth.ErrStorage):
		writeSessionError(c, err)
		return
	case errors.Is(err, consoleauth.ErrProviderNotFound):
		status = http.StatusNotFound
		code = bizerror.NotFoundError
	case errors.Is(err, consoleauth.ErrTransactionStoreFull):
		status = http.StatusTooManyRequests
	case errors.Is(err, consoleauth.ErrTransactionGone):
		message = consoleauth.ErrTransactionGone.Error()
	}
	c.JSON(status, model.NewBizErrorResp(bizerror.New(code, message)))
}

func writeSessionError(c *gin.Context, err error) {
	if errors.Is(err, consoleauth.ErrNoPrincipal) {
		writeUnauthorized(c)
		return
	}
	status := http.StatusServiceUnavailable
	if errors.Is(err, consoleauth.ErrSessionFull) {
		status = http.StatusTooManyRequests
	}
	c.JSON(status, model.NewBizErrorResp(bizerror.New(bizerror.SessionError, consoleauth.ErrStorage.Error())))
}

func writeUnauthorized(c *gin.Context) {
	c.JSON(http.StatusUnauthorized, model.NewBizErrorResp(bizerror.NewUnauthorizedError()))
}
