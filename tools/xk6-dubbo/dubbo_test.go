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

package dubbo

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dubbo.apache.org/dubbo-go/v3/client"
	"dubbo.apache.org/dubbo-go/v3/global"
	protocolbase "dubbo.apache.org/dubbo-go/v3/protocol/base"
)

func TestLoadTestReferenceDisablesRetries(t *testing.T) {
	for _, protocol := range []string{"dubbo", "tri"} {
		opts := &client.ReferenceOptions{Reference: &global.ReferenceConfig{Retries: "2"}}
		for _, apply := range loadTestReferenceOptions("localhost:20880", protocol, "hessian2", "", "") {
			apply(opts)
		}
		if opts.Reference.Retries != "0" {
			t.Errorf("%s: expected zero retries, got %q", protocol, opts.Reference.Retries)
		}
	}
}

func TestDecodeArgsJSON(t *testing.T) {
	t.Run("primitives and objects", func(t *testing.T) {
		args, err := decodeArgsJSON(
			[]string{"int", "java.lang.Long", "java.lang.String", "int[]", "com.example.User"},
			`[42, "10000000000", "alice", [1, 2, 3], {"name":"bob"}]`,
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(args) != 5 {
			t.Fatalf("expected 5 args, got %d", len(args))
		}
		if v, ok := args[0].(int32); !ok || v != 42 {
			t.Fatalf("expected int32(42), got %T(%v)", args[0], args[0])
		}
		if v, ok := args[1].(int64); !ok || v != 10000000000 {
			t.Fatalf("expected int64(10000000000), got %T(%v)", args[1], args[1])
		}
		if v, ok := args[2].(string); !ok || v != "alice" {
			t.Fatalf("expected string(alice), got %T(%v)", args[2], args[2])
		}
		if v, ok := args[3].([]int32); !ok || len(v) != 3 || v[2] != 3 {
			t.Fatalf("expected []int32{1,2,3}, got %T(%v)", args[3], args[3])
		}
		if m, ok := args[4].(map[string]any); !ok || m["name"] != "bob" {
			t.Fatalf("expected map with name=bob, got %T(%v)", args[4], args[4])
		}
	})

	t.Run("missing parameter type", func(t *testing.T) {
		for _, name := range []string{"", " \t "} {
			for _, raw := range []string{`[1,42]`, `[1,null]`} {
				_, err := decodeArgsJSON([]string{"int", name}, raw)
				if err == nil || !strings.Contains(err.Error(), "missing parameter type at index 1") {
					t.Errorf("type %q, args %s: expected missing type error, got %v", name, raw, err)
				}
			}
		}
	})

	t.Run("empty args", func(t *testing.T) {
		args, err := decodeArgsJSON(nil, "[]")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(args) != 0 {
			t.Fatalf("expected 0 args, got %d", len(args))
		}
	})

	t.Run("mismatched count", func(t *testing.T) {
		if _, err := decodeArgsJSON([]string{"int"}, `[]`); err == nil {
			t.Fatalf("expected count mismatch error")
		}
	})
}

func TestClassifyError(t *testing.T) {
	cases := []struct {
		name        string
		invokeErr   error
		callCtxErr  error
		wantOutcome string
		wantCode    string
	}{
		{"success", nil, nil, outcomeSuccess, ""},
		{"deadline", context.DeadlineExceeded, context.DeadlineExceeded, outcomeTimeout, errorCodeTimeout},
		{"timeout message", errors.New("request timeout after 3s"), nil, outcomeTimeout, errorCodeTimeout},
		{"client closed", protocolbase.ErrClientClosed, nil, outcomeRPCError, errorCodeRPCError},
		{"conn refused", errors.New("dial tcp 127.0.0.1:20000: connection refused"), nil, outcomeRPCError, errorCodeRPCError},
		{"biz error", errors.New("user not found"), nil, outcomeBizError, errorCodeBizError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOutcome, gotCode := classifyError(tc.invokeErr, tc.callCtxErr)
			if gotOutcome != tc.wantOutcome || gotCode != tc.wantCode {
				t.Fatalf("classifyError() = (%s, %s), want (%s, %s)", gotOutcome, gotCode, tc.wantOutcome, tc.wantCode)
			}
		})
	}
}

func TestFormatErrorMessage(t *testing.T) {
	if got := formatErrorMessage(nil); got != "" {
		t.Fatalf("expected empty string for nil error, got %q", got)
	}
	if got := formatErrorMessage(errors.New("  dial tcp\n\t127.0.0.1:20000:   connection refused  ")); got != "dial tcp 127.0.0.1:20000: connection refused" {
		t.Fatalf("unexpected normalized error message: %q", got)
	}
	longErr := errors.New(strings.Repeat("x", maxErrorMsgRunes+25))
	got := formatErrorMessage(longErr)
	if len([]rune(got)) != maxErrorMsgRunes || !strings.HasSuffix(got, "...") {
		t.Fatalf("expected truncated message of length %d ending with ..., got len=%d (%q)", maxErrorMsgRunes, len([]rune(got)), got)
	}
}

func TestAdminArgumentValidation(t *testing.T) {
	for _, test := range []struct{ parameterType, raw string }{
		{"int", "null"},
		{"boolean", "null"},
		{"String", "42"},
		{"java.lang.String[]", "[false]"},
		{"java.lang.Boolean", `"true"`},
		{"boolean[]", "[null]"},
		{"float", "3.5e38"},
		{"long", "0e65"},
		{"long", `"` + strings.Repeat("0", 65) + `"`},
	} {
		if _, err := decodeArgsJSON([]string{test.parameterType}, "["+test.raw+"]"); err == nil {
			t.Errorf("accepted %s for %s", test.raw, test.parameterType)
		}
	}
	args, err := decodeArgsJSON([]string{" String ", "boolean", "java.lang.Long", "long"}, `["42",true,null,1e2]`)
	if err != nil || args[0] != "42" || args[1] != true || args[2] != nil || args[3] != int64(100) {
		t.Fatalf("unexpected arguments: %#v, error: %v", args, err)
	}
}

func TestGenericObjectMatchesAdmin(t *testing.T) {
	args, err := decodeArgsJSON([]string{"Order"}, `[{"items":[{"qty":42,"id":"9007199254740993"}]}]`)
	if err != nil {
		t.Fatal(err)
	}
	item := args[0].(map[string]any)["items"].([]any)[0].(map[string]any)
	if item["qty"] != float64(42) || item["id"] != "9007199254740993" {
		t.Fatalf("unexpected item: %#v", item)
	}
}

func TestExactLong(t *testing.T) {
	for _, number := range []string{"9007199254740993", "9007199254740993.0", "9007199254740993e0"} {
		args, err := decodeArgsJSON([]string{"long"}, "["+number+"]")
		if err != nil || args[0] != int64(9007199254740993) {
			t.Fatalf("%s became %#v, error: %v", number, args, err)
		}
	}
	for _, number := range []string{"9223372036854775808", "9223372036854775808.0"} {
		if _, err := decodeArgsJSON([]string{"long"}, "["+number+"]"); err == nil {
			t.Fatal(number)
		}
	}
}
