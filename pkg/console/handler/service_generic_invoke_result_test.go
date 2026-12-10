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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/console/service"
)

func TestGenericInvokeRPCErrorHTTPEnvelope(t *testing.T) {
	for _, kind := range []string{"business_exception", "timeout", "serialization_error", "rpc_error"} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		rpcErr := &service.GenericInvokeRPCError{ErrorType: kind, Cause: fmt.Errorf("internal transport detail")}
		if kind == "business_exception" {
			rpcErr.ExceptionClass = "com.example.UserNotFoundException"
			rpcErr.ExceptionMessage = "用户不存在"
		}
		writeGenericInvokeError(ctx, fmt.Errorf("wrapped: %w", rpcErr))
		require.Equal(t, http.StatusOK, recorder.Code)
		var response map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.Equal(t, "InternalError", response["code"])
		require.Equal(t, kind, response["errorType"])
		require.NotContains(t, recorder.Body.String(), "internal transport detail")
		require.Nil(t, response["data"])
		if kind == "business_exception" {
			require.Equal(t, "com.example.UserNotFoundException", response["exceptionClass"])
			require.Equal(t, "用户不存在", response["exceptionMessage"])
			require.Equal(t, "generic invoke failed, please check server logs", response["message"])
		} else {
			require.NotContains(t, response, "exceptionClass")
		}
	}
}

func TestGenericInvokeValidationErrorType(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	writeGenericInvokeError(ctx, &service.GenericInvokeArgumentError{Kind: service.ArgumentErrorType, Field: "args[0]", Expected: "int", Actual: "string"})
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "validation_error", response["errorType"])
	require.Equal(t, "args[0]", response["field"])
}

func TestGenericInvokeMalformedJSONHasErrorType(t *testing.T) {
	router := gin.New()
	router.POST("/invoke", ServiceGenericInvoke(nil))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/invoke", strings.NewReader(`{"args":`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "InvalidArgument", response["code"])
	require.Equal(t, "validation_error", response["errorType"])
	require.Equal(t, "request", response["field"])
}

func TestGenericInvokeEmptyBusinessMessage(t *testing.T) {
	for _, class := range []string{"java.lang.NullPointerException", ""} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		writeGenericInvokeError(ctx, &service.GenericInvokeRPCError{ErrorType: "business_exception", ExceptionClass: class})
		var response map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
		require.Equal(t, "generic invoke failed, please check server logs", response["message"])
		require.Equal(t, "", response["exceptionMessage"])
		require.Equal(t, "business_exception", response["errorType"])
	}
}
