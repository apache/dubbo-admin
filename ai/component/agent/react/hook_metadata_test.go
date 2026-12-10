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

package react

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/firebase/genkit/go/ai"
	"github.com/openai/openai-go"
)

// TestErrorCodeReportsTheProviderCode pins the value of error.type for a
// failed model call: the code the provider returned, not the Go type that
// carries it. A deadline and a cancellation report their well-known value.
func TestErrorCodeReportsTheProviderCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"provider code", &openai.Error{Code: "rate_limit_exceeded", StatusCode: 429}, "rate_limit_exceeded"},
		{"status without code", &openai.Error{StatusCode: 500}, "500"},
		{"wrapped", fmt.Errorf("generate: %w", &openai.Error{Code: "internal", StatusCode: 500}), "internal"},
		{"deadline", fmt.Errorf("generate: %w", context.DeadlineExceeded), "timeout"},
		{"cancelled", context.Canceled, "cancelled"},
		{"untyped", errors.New("boom"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := errorCode(tc.err); got != tc.want {
				t.Fatalf("errorCode() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestFinishReasonsPreferTheEndpoint pins the order of precedence of
// gen_ai.response.finish_reasons: the reasons of the endpoint, one per
// choice, win over the single value the adapter maps them onto.
func TestFinishReasonsPreferTheEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response *ai.ModelResponse
		want     []string
	}{
		{
			"raw",
			&ai.ModelResponse{FinishReason: ai.FinishReasonStop, Custom: map[string]any{"finish_reasons": []string{"tool_calls"}}},
			[]string{"tool_calls"},
		},
		{"mapped", &ai.ModelResponse{FinishReason: ai.FinishReasonStop}, []string{"stop"}},
		{"none", &ai.ModelResponse{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := finishReasons(tc.response); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("finishReasons() = %v, want %v", got, tc.want)
			}
		})
	}
}
