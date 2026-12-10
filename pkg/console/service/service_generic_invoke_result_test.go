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

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"testing"
	"time"

	dubbohessian "dubbo.apache.org/dubbo-go/v3/protocol/dubbo/hessian2"
	"github.com/apache/dubbo-go-hessian2/java_sql_time"
	big "github.com/dubbogo/gost/math/big"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/apache/dubbo-admin/pkg/console/model"
)

func TestGenericInvokeResultKind(t *testing.T) {
	type user struct{ Name string }
	for _, tc := range []struct {
		value any
		kind  string
	}{
		{time.Time{}, "generic"}, {[]time.Time{}, "generic"}, {(*time.Time)(nil), "generic"},
		{java_sql_time.Time{}, "generic"}, {&big.Integer{}, "generic"}, {[]big.Decimal{}, "generic"},
		{nil, "generic"}, {"hello", "generic"}, {map[string]any{"name": "snap"}, "generic"},
		{[]any{map[string]any{"name": "snap"}}, "generic"},
		{&user{Name: "snap"}, "typed"}, {[]user{}, "typed"}, {(*user)(nil), "typed"},
	} {
		require.Equal(t, tc.kind, genericInvokeResultKind(tc.value))
	}
}

func TestClassifyGenericInvokeError(t *testing.T) {
	var document any
	syntaxErr := json.Unmarshal([]byte("{"), &document)
	business := &GenericException{ExceptionClass: "com.example.UserNotFoundException", ExceptionMessage: "用户不存在"}
	for _, tc := range []struct {
		err  error
		kind string
	}{
		{fmt.Errorf("rpc: %w", business), "business_exception"},
		{*business, "business_exception"},
		{fmt.Errorf("rpc: %w", context.DeadlineExceeded), "timeout"},
		{status.Error(codes.DeadlineExceeded, "slow provider"), "timeout"},
		{&net.DNSError{IsTimeout: true}, "timeout"},
		{context.Canceled, "canceled"},
		{syntaxErr, "serialization_error"},
		{&json.UnmarshalTypeError{Value: "string", Type: reflect.TypeOf(0)}, "serialization_error"},
		{errors.New("provider says timeout in ordinary text"), "rpc_error"},
	} {
		result := classifyGenericInvokeError(tc.err)
		require.Equal(t, tc.kind, result.ErrorType)
		require.ErrorIs(t, result, tc.err)
		if tc.kind == "business_exception" {
			require.Equal(t, business.ExceptionClass, result.ExceptionClass)
			require.Equal(t, business.ExceptionMessage, result.ExceptionMessage)
		} else {
			require.Empty(t, result.ExceptionClass)
		}
	}
}

func TestInvokeServiceGenericResultAndErrors(t *testing.T) {
	ctx := newGenericServiceJavaE2EContext(t, "dubbo", 20880, true)
	req := model.ServiceGenericInvokeReq{
		BaseServiceReq: model.BaseServiceReq{Mesh: genericE2EMeshName, ServiceName: genericE2EServiceName},
		InstanceName:   genericE2EInstanceName, MethodName: "echo", Signature: "java.lang.String->java.lang.String",
		Args: nil,
	}
	// Use a valid string argument without involving any real provider.
	req.Args = append(req.Args, []byte(`"hello"`))
	require.NoError(t, req.Validate())
	original := invokeGenericServiceRPC
	t.Cleanup(func() { invokeGenericServiceRPC = original })
	calls := 0
	var rpcFailure error
	invokeGenericServiceRPC = func(context.Context, genericInvocation) (any, error) {
		calls++
		return "hello", rpcFailure
	}
	resp, err := InvokeServiceGeneric(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, "hello", resp.RawResult)
	require.Equal(t, "java.lang.String", resp.TargetType)
	require.Equal(t, "generic", resp.ResultKind)
	for _, tc := range []struct {
		err  error
		kind string
	}{
		{&GenericException{ExceptionClass: "com.example.UserNotFoundException", ExceptionMessage: "用户不存在"}, "business_exception"},
		{context.DeadlineExceeded, "timeout"},
	} {
		rpcFailure = tc.err
		resp, err := InvokeServiceGeneric(ctx, req)
		require.Nil(t, resp)
		var failure *GenericInvokeRPCError
		require.ErrorAs(t, err, &failure)
		require.Equal(t, tc.kind, failure.ErrorType)
		require.ErrorIs(t, err, tc.err)
	}
}

func TestGenericInvokeExceptionThroughPinnedCodec(t *testing.T) {
	remote := &GenericException{ExceptionClass: "com.example.UserNotFoundException", ExceptionMessage: "用户不存在"}
	wire, err := dubbohessian.NewHessianCodec(nil).Write(dubbohessian.Service{}, dubbohessian.DubboHeader{
		SerialID: 2, Type: dubbohessian.PackageResponse, ResponseStatus: dubbohessian.Response_OK,
	}, dubbohessian.NewResponse(nil, remote, nil))
	require.NoError(t, err)
	codec := dubbohessian.NewHessianCodec(bufio.NewReader(bytes.NewReader(wire)))
	require.NoError(t, codec.ReadHeader(&dubbohessian.DubboHeader{}))
	decoded := &dubbohessian.DubboResponse{}
	require.NoError(t, codec.ReadBody(decoded))
	classified := classifyGenericInvokeError(fmt.Errorf("rpc: %w", decoded.Exception))
	require.Equal(t, "business_exception", classified.ErrorType)
	require.Equal(t, remote.ExceptionClass, classified.ExceptionClass)
	require.Equal(t, remote.ExceptionMessage, classified.ExceptionMessage)
}

func TestGenericInvokeOpaqueErrorAfterDeadline(t *testing.T) {
	ctx := newGenericServiceJavaE2EContext(t, "dubbo", 20880, true)
	req := model.ServiceGenericInvokeReq{
		BaseServiceReq: model.BaseServiceReq{Mesh: genericE2EMeshName, ServiceName: genericE2EServiceName},
		InstanceName:   genericE2EInstanceName, MethodName: "echo", Signature: "java.lang.String->java.lang.String", TimeoutMs: 1,
	}
	req.Args = append(req.Args, []byte(`"hello"`))
	original := invokeGenericServiceRPC
	t.Cleanup(func() { invokeGenericServiceRPC = original })
	opaque := errors.New("opaque transport failure")
	invokeGenericServiceRPC = func(ctx context.Context, _ genericInvocation) (any, error) {
		<-ctx.Done()
		return nil, opaque
	}
	_, err := InvokeServiceGeneric(ctx, req)
	var failure *GenericInvokeRPCError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "timeout", failure.ErrorType)
	require.ErrorIs(t, err, opaque)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestIDLInvokeStructuredRPCErrors(t *testing.T) {
	ctx, req := idlFixtureCatalog(t, idlFixtureServer(t, "v1"))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := InvokeServiceGeneric(&idlContext{testContext: ctx, parent: canceled}, req)
	var failure *GenericInvokeRPCError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "canceled", failure.ErrorType)
	require.ErrorIs(t, err, context.Canceled)
	req.TimeoutMs = -1
	_, err = InvokeServiceGeneric(ctx, req)
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "timeout", failure.ErrorType)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	ctx, req = idlFixtureCatalog(t, idlFixtureServer(t, "none"))
	_, err = InvokeServiceGeneric(ctx, req)
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "rpc_error", failure.ErrorType)
}

func TestIDLCallErrorPreservesGRPCStatus(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		kind string
	}{
		{codes.DeadlineExceeded, "timeout"}, {codes.Canceled, "canceled"},
	} {
		original := status.Error(tc.code, "provider detail")
		err := idlCallError(context.Background(), "IDL unary invocation failed", original)
		var failure *GenericInvokeRPCError
		require.ErrorAs(t, err, &failure)
		require.Equal(t, tc.kind, failure.ErrorType)
		require.ErrorIs(t, err, original)
	}
}
