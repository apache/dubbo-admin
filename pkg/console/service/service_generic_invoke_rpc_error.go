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
	"context"
	"encoding/json"
	"errors"
	"net"

	dubbohessian "dubbo.apache.org/dubbo-go/v3/protocol/dubbo/hessian2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GenericException aliases the public exception of the currently pinned SDK.
// Use filter/generic.GenericException once that entry is available in the dependency.
type GenericException = dubbohessian.GenericException

// GenericInvokeRPCError carries display fields while preserving the original error.
type GenericInvokeRPCError struct {
	ErrorType        string `json:"errorType"`
	ExceptionClass   string `json:"exceptionClass,omitempty"`
	ExceptionMessage string `json:"exceptionMessage"`
	Cause            error  `json:"-"`
}

func (e *GenericInvokeRPCError) Error() string {
	switch e.ErrorType {
	case "business_exception":
		return "generic invoke failed, please check server logs"
	case "timeout":
		return "RPC invocation timed out"
	case "canceled":
		return "RPC invocation canceled"
	case "serialization_error":
		return "RPC serialization failed"
	default:
		return "generic invoke failed, please check server logs"
	}
}

func (e *GenericInvokeRPCError) Unwrap() error { return e.Cause }

func newGenericInvokeRPCError(kind string, err error) *GenericInvokeRPCError {
	return &GenericInvokeRPCError{ErrorType: kind, Cause: err}
}

func classifyGenericInvokeError(err error) *GenericInvokeRPCError {
	var classified *GenericInvokeRPCError
	if errors.As(err, &classified) {
		return classified
	}
	var business *GenericException
	if errors.As(err, &business) && business != nil {
		return &GenericInvokeRPCError{ErrorType: "business_exception", ExceptionClass: business.ExceptionClass, ExceptionMessage: business.ExceptionMessage, Cause: err}
	}
	// Error has a value receiver; callers may also return the value form.
	var businessValue GenericException
	if errors.As(err, &businessValue) {
		return &GenericInvokeRPCError{ErrorType: "business_exception", ExceptionClass: businessValue.ExceptionClass, ExceptionMessage: businessValue.ExceptionMessage, Cause: err}
	}
	// Only classify serialization failures with an identifiable error type.
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &mismatch) {
		return newGenericInvokeRPCError("serialization_error", err)
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded || (errors.As(err, &timeout) && timeout.Timeout()) {
		return newGenericInvokeRPCError("timeout", err)
	}
	if errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled {
		return newGenericInvokeRPCError("canceled", err)
	}
	return newGenericInvokeRPCError("rpc_error", err)
}
