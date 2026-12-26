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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

func TestServiceGenericInvokeFailureData(t *testing.T) {
	const body = `{"mesh":"test","serviceName":"Echo","instanceName":"provider","methodName":"echo",
		"signature":"java.lang.String->java.lang.String","generic":"false","args":["hello"]}`
	attempted := &model.ServiceGenericInvokeResp{Generic: "false", Protocol: "dubbo", Serialization: "hessian2", ElapsedMs: 42}
	rpcErr := fmt.Errorf("invoke: %w", bizerror.New(bizerror.InternalError, "RPC failed"))
	for _, tc := range []struct {
		name string
		resp *model.ServiceGenericInvokeResp
		err  error
		want string
	}{
		{"attempted", attempted, rpcErr, `{"code":"InternalError","message":"RPC failed",
			"data":{"generic":"false","protocol":"dubbo","serialization":"hessian2","elapsedMs":42,"rawResult":null}}`},
		{"before RPC", &model.ServiceGenericInvokeResp{Generic: "false", ElapsedMs: 2}, rpcErr,
			`{"code":"InternalError","message":"RPC failed","data":null}`},
		{"non-business error", attempted, errors.New("unexpected failure"),
			`{"code":"UnknownError","message":"unexpected failure","data":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invoke := func(consolectx.Context, model.ServiceGenericInvokeReq) (*model.ServiceGenericInvokeResp, error) {
				return tc.resp, tc.err
			}
			router := gin.New()
			router.POST("/invoke", serviceGenericInvoke(nil, invoke))
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/invoke", strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.JSONEq(t, tc.want, recorder.Body.String())
		})
	}
}

func TestServiceGenericInvokeRejectsUnknownModeBeforeService(t *testing.T) {
	// A nil service context would panic if validation reached discovery or RPC.
	router := gin.New()
	router.POST("/invoke", ServiceGenericInvoke(nil))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/invoke", strings.NewReader(`{"generic":"unknown"}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"code":"InvalidArgument","message":"unsupported generic mode \"unknown\"","data":null,"field":"generic","actual":"unknown","expected":"true, false, gson, bean, protobuf-json or protobuf"}`, recorder.Body.String())
}
