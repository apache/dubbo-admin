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
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	hessian "github.com/apache/dubbo-go-hessian2"

	"github.com/apache/dubbo-admin/pkg/common/util/genericinvoke"
)

func TestDecodeGenericInvokeChar(t *testing.T) {
	for _, javaType := range []string{"char", "java.lang.Character"} {
		t.Run(javaType, func(t *testing.T) {
			for _, tt := range []struct {
				name string
				raw  string
				want string
			}{
				{"ASCII", `"a"`, "a"},
				{"non-ASCII BMP", `"中"`, "中"},
				{"numeric ASCII", `97`, "a"},
				{"numeric BMP", `20013`, "中"},
				{"exact decimal", `97.0`, "a"},
				{"scientific integer", `9.7e1`, "a"},
				{"NUL string", `"\u0000"`, "\x00"},
				{"NUL number", `0`, "\x00"},
				{"max BMP string", `"\uffff"`, "\uffff"},
				{"max BMP number", `65535`, "\uffff"},
				{"before surrogates", `55295`, "\ud7ff"},
				{"after surrogates", `57344`, "\ue000"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					got, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(tt.raw)})
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, []any{tt.want}) {
						t.Fatalf("want string %q, got %#v", tt.want, got)
					}
				})
			}
		})
	}
}

func TestDecodeGenericInvokeCharRejectsInvalidValues(t *testing.T) {
	for _, javaType := range []string{"char", "java.lang.Character"} {
		t.Run(javaType, func(t *testing.T) {
			for _, tt := range []struct {
				name   string
				raw    string
				actual string
			}{
				{"empty", `""`, "string"},
				{"multiple runes", `"ab"`, "string"},
				{"numeric string", `"97"`, "string"},
				{"combining sequence", `"e\u0301"`, "string"},
				{"supplementary emoji", `"😀"`, "string"},
				{"negative", `-1`, "number"},
				{"overflow", `65536`, "number"},
				{"fractional", `97.5`, "number"},
				{"exact fractional", `97.00000000000000000001`, "number"},
				{"first surrogate", `55296`, "number"},
				{"last surrogate", `57343`, "number"},
				{"boolean", `true`, "boolean"},
				{"object", `{}`, "object"},
				{"array", `[]`, "array"},
				{"invalid JSON string", `"\x"`, "invalid JSON"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					got, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(tt.raw)})
					var fieldErr *GenericInvokeArgumentError
					if !errors.As(err, &fieldErr) {
						t.Fatalf("expected structured error, got %#v, %v", got, err)
					}
					if got != nil || fieldErr.Field != "args[0]" || fieldErr.Expected != javaType || fieldErr.Actual != tt.actual || fieldErr.Kind != ArgumentErrorType || fieldErr.Cause == nil {
						t.Fatalf("unexpected result %#v or structured error: %+v", got, fieldErr)
					}
				})
			}
		})
	}
}

func TestDecodeGenericInvokeCharNull(t *testing.T) {
	for _, javaType := range []string{"char", "java.lang.Character", "char[]", "java.lang.Character[]"} {
		t.Run(javaType, func(t *testing.T) {
			got, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(`null`)})
			if javaType == "char" {
				var fieldErr *GenericInvokeArgumentError
				if !errors.As(err, &fieldErr) || got != nil {
					t.Fatalf("expected primitive null argument error, got %#v, %v", got, err)
				}
				if fieldErr.Field != "args[0]" || fieldErr.Expected != javaType || fieldErr.Actual != "null" || fieldErr.Kind != ArgumentErrorType || fieldErr.Cause == nil {
					t.Fatalf("unexpected structured error: %+v", fieldErr)
				}
			} else if err != nil || !reflect.DeepEqual(got, []any{nil}) {
				t.Fatalf("expected nullable wrapper or array, got %#v, %v", got, err)
			}
		})
	}
}

func TestDecodeGenericInvokeCharArray(t *testing.T) {
	for _, javaType := range []string{"char[]", "java.lang.Character[]"} {
		t.Run(javaType, func(t *testing.T) {
			for _, tt := range []struct {
				name string
				raw  string
				want []any
			}{
				{"strings", `["a","中","\u0000","\uffff"]`, []any{"a", "中", "\x00", "\uffff"}},
				{"numbers", `[97,20013,0,65535]`, []any{"a", "中", "\x00", "\uffff"}},
				{"mixed", `["a",20013]`, []any{"a", "中"}},
				{"empty", `[]`, []any{}},
			} {
				t.Run(tt.name, func(t *testing.T) {
					got, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(tt.raw)})
					if err != nil || !reflect.DeepEqual(got, []any{tt.want}) {
						t.Fatalf("want %#v, got %#v, %v", tt.want, got, err)
					}
				})
			}
			// Both array types currently reject null elements, including Character[].
			for _, raw := range []string{`["a",null]`, `["a",""]`, `["a","ab"]`, `["a","😀"]`, `["a",-1]`, `["a",65536]`, `["a",97.5]`, `["a",55296]`, `["a",57343]`, `["a",true]`} {
				t.Run(raw, func(t *testing.T) {
					got, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(raw)})
					var fieldErr *GenericInvokeArgumentError
					if !errors.As(err, &fieldErr) {
						t.Fatalf("expected structured array error, got %#v, %v", got, err)
					}
					if got != nil || fieldErr.Field != "args[0]" || fieldErr.Expected != javaType || fieldErr.Actual != "array" || fieldErr.Kind != ArgumentErrorType || fieldErr.Cause == nil || !strings.Contains(err.Error(), "invalid array element at index 1") {
						t.Fatalf("unexpected result %#v or array error: %+v", got, fieldErr)
					}
				})
			}
		})
	}
}

// This checks the pinned Go Hessian2 codec's wire representation; Java provider
// interoperability requires the separate opt-in E2E test.
func TestDecodeGenericInvokeCharHessian2(t *testing.T) {
	for _, javaType := range []string{"char", "java.lang.Character", "char[]", "java.lang.Character[]"} {
		t.Run(javaType, func(t *testing.T) {
			for _, tt := range []struct {
				name string
				raw  string
				want string
			}{
				{"ASCII string", `"a"`, "a"},
				{"numeric ASCII", `97`, "a"},
				{"BMP string", `"中"`, "中"},
				{"numeric BMP", `20013`, "中"},
				{"NUL", `0`, "\x00"},
				{"max BMP", `65535`, "\uffff"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					raw := tt.raw
					var want any = tt.want
					isArray := strings.HasSuffix(javaType, "[]")
					if isArray {
						raw = "[" + raw + "]"
						want = []any{tt.want}
					}
					args, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(raw)})
					if err != nil {
						t.Fatal(err)
					}
					encoder := hessian.NewEncoder()
					if err := encoder.Encode(args[0]); err != nil {
						t.Fatal(err)
					}
					if isArray && encoder.Buffer()[0] != 0x58 {
						t.Errorf("expected untyped Hessian2 list marker 0x58, got wire %x", encoder.Buffer())
					}
					got, err := hessian.NewDecoder(encoder.Buffer()).Decode()
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("Hessian2 must carry strings: want %#v (%T), got %#v (%T), wire %x", want, want, got, got, encoder.Buffer())
					}
				})
			}
		})
	}
}

func TestDecodeGenericInvokeCharHessian2ArrayBoundaries(t *testing.T) {
	for _, javaType := range []string{"char[]", "java.lang.Character[]"} {
		t.Run(javaType, func(t *testing.T) {
			for _, tt := range []struct {
				name string
				raw  string
				want []any
			}{
				{"mixed boundaries", `["a",20013,0,65535]`, []any{"a", "中", "\x00", "\uffff"}},
				{"empty", `[]`, []any{}},
			} {
				t.Run(tt.name, func(t *testing.T) {
					args, err := decodeGenericInvokeArgs([]string{javaType}, []json.RawMessage{json.RawMessage(tt.raw)})
					if err != nil {
						t.Fatal(err)
					}
					encoder := hessian.NewEncoder()
					if err := encoder.Encode(args[0]); err != nil {
						t.Fatal(err)
					}
					if encoder.Buffer()[0] != 0x58 {
						t.Errorf("expected untyped Hessian2 list marker 0x58, got wire %x", encoder.Buffer())
					}
					got, err := hessian.NewDecoder(encoder.Buffer()).Decode()
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, tt.want) {
						t.Fatalf("want string elements %#v (%T), got %#v (%T), wire %x", tt.want, tt.want, got, got, encoder.Buffer())
					}
				})
			}
		})
	}
}

func TestDecodeGenericInvokeArgsCountMismatch(t *testing.T) {
	parameterTypes := []string{"int", "int"}
	args := []json.RawMessage{
		json.RawMessage(`10`),
	}

	result, err := decodeGenericInvokeArgs(parameterTypes, args)
	if err == nil {
		t.Fatal("expected parameter count mismatch error")
	}
	if !strings.Contains(err.Error(), "count 2 does not match args count 1") {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestDecodeGenericInvokeArgsInvalidType(t *testing.T) {
	parameterTypes := []string{"int", "int"}
	args := []json.RawMessage{
		json.RawMessage(`"hello"`),
		json.RawMessage(`20`),
	}
	result, err := decodeGenericInvokeArgs(parameterTypes, args)

	if err == nil {
		t.Fatal("expected invalid argument type error")
	}
	if !strings.Contains(
		err.Error(),
		"invalid argument at index 0 for type int",
	) {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestDecodeGenericInvokeArgsStructuredError(t *testing.T) {
	parameterTypes := []string{"int", "int"}

	args := []json.RawMessage{
		json.RawMessage(`"hello"`),
		json.RawMessage(`20`),
	}

	_, err := decodeGenericInvokeArgs(parameterTypes, args)

	if err == nil {
		t.Fatal("expected decoding error")
	}

	var fieldErr *GenericInvokeArgumentError

	if !errors.As(err, &fieldErr) {
		t.Fatalf("expected GenericInvokeArgumentError, got %T: %v", err, err)
	}

	if fieldErr.Field != "args[0]" {
		t.Errorf("expected field args[0], got %s", fieldErr.Field)
	}

	if fieldErr.Expected != "int" {
		t.Errorf("expected type int, got %s", fieldErr.Expected)
	}

	if fieldErr.Actual != "string" {
		t.Errorf("expected actual string, got %s", fieldErr.Actual)
	}
}

func TestDecodeGenericInvokeArgsRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name     string
		javaType string
		raw      string
	}{
		{"string receives number", "java.lang.String", `42`},
		{"boolean receives object", "boolean", `{"a":1}`},
		{"primitive int receives null", "int", `null`},
		{"long overflow", "long", `9.223372036854776e18`},
		{"float overflow", "float", `1e40`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decodeGenericInvokeArgs(
				[]string{tt.javaType},
				[]json.RawMessage{json.RawMessage(tt.raw)},
			)

			if err == nil {
				t.Fatalf(
					"expected error for Java type %s with JSON %s",
					tt.javaType,
					tt.raw,
				)
			}
		})
	}
}

func TestDecodeGenericInvokeArgsAcceptsValidBoundaries(t *testing.T) {
	tests := []struct {
		name     string
		javaType string
		raw      string
		want     any
	}{
		{"string", "java.lang.String", `"hello"`, "hello"},
		{"boolean", "boolean", `true`, true},
		{"nullable wrapper", "java.lang.Integer", `null`, nil},
		{"max int64", "long", `9223372036854775807`, int64(9223372036854775807)},
		{"min int64", "long", `-9223372036854775808`, int64(-9223372036854775808)},
		{"scientific integer", "long", `1e3`, int64(1000)},
		{"float", "float", `1.5`, float32(1.5)},
		{"integer array", "int[]", `[1,2]`, []int32{1, 2}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeGenericInvokeArgs(
				[]string{tt.javaType},
				[]json.RawMessage{json.RawMessage(tt.raw)},
			)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != 1 || !reflect.DeepEqual(got[0], tt.want) {
				t.Fatalf("want %#v, got %#v", tt.want, got)
			}
		})
	}
}

func TestParseInt64TextExponentBounds(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    int64
		wantErr bool
	}{
		{
			name:  "normal scientific notation",
			input: "1e3",
			want:  1000,
		},
		{
			name:  "exact integer from decimal",
			input: "1.5e1",
			want:  15,
		},
		{
			name:  "max int64 precision",
			input: "9.223372036854775807e18",
			want:  9223372036854775807,
		},
		{
			name:  "min int64 precision",
			input: "-9.223372036854775808e18",
			want:  -9223372036854775808,
		},
		{
			name:    "huge positive exponent",
			input:   "1e999999999",
			wantErr: true,
		},
		{
			name:    "huge negative exponent",
			input:   "1e-999999999",
			wantErr: true,
		},
		{
			name:    "zero with huge exponent",
			input:   "0e999999999",
			wantErr: true,
		},
		{
			name:    "fractional value",
			input:   "1e-1",
			wantErr: true,
		},
		{
			name:    "int64 overflow",
			input:   "1e64",
			wantErr: true,
		},
		{
			name:    "positive exponent boundary exceeded",
			input:   "1e65",
			wantErr: true,
		},
		{
			name:    "negative exponent boundary exceeded",
			input:   "1e-65",
			wantErr: true,
		},
		{
			name:    "numeric text too long",
			input:   strings.Repeat("1", 65),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := genericinvoke.ParseInt64Text(tt.input)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %d", tt.input, got)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got != tt.want {
				t.Fatalf("want %d, got %d", tt.want, got)
			}
		})
	}
}

func TestDecodeGenericInvokeArgsRejectsExcessiveExponent(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"huge positive exponent", "1e999999999"},
		{"huge negative exponent", "1e-999999999"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decodeGenericInvokeArgs(
				[]string{"long"},
				[]json.RawMessage{json.RawMessage(tt.raw)},
			)
			if err == nil {
				t.Fatal("expected decoding error")
			}

			var fieldErr *GenericInvokeArgumentError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("expected structured error, got %v", err)
			}
			if fieldErr.Field != "args[0]" {
				t.Errorf("expected args[0], got %s", fieldErr.Field)
			}
			if fieldErr.Expected != "long" {
				t.Errorf("expected long, got %s", fieldErr.Expected)
			}
			if fieldErr.Actual != "number" {
				t.Errorf("expected number, got %s", fieldErr.Actual)
			}
			if fieldErr.Kind != ArgumentErrorType {
				t.Errorf("expected type error, got %s", fieldErr.Kind)
			}
		})
	}
}

func TestParseInt64TextDecimalSyntax(t *testing.T) {
	for _, input := range []string{"0x1.8p1", "1_0.0", "0x1.0p9999999", "0x0.0p9999999", "0X1.8P1", "1.0p2", "1/1", "1e", "1e+", "1e1e1", ".", "+"} {
		t.Run(input, func(t *testing.T) {
			if got, err := genericinvoke.ParseInt64Text(input); err == nil {
				t.Fatalf("expected decimal syntax error for %q, got %d", input, got)
			}
		})
	}
	for _, tt := range []struct {
		input string
		want  int64
	}{
		{"1E3", 1000}, {"+1.5e+1", 15}, {"9223372036854775807.0", 9223372036854775807},
		{"-9223372036854775808.0", -9223372036854775808}, {"10e-1", 1}, {"0e64", 0}, {"0e-64", 0},
		{"1.", 1}, {".0", 0}, {" +001.0 ", 1},
	} {
		t.Run(tt.input, func(t *testing.T) {
			got, err := genericinvoke.ParseInt64Text(tt.input)
			if err != nil || got != tt.want {
				t.Fatalf("want %d, got %d, err %v", tt.want, got, err)
			}
		})
	}
}

func TestDecodeGenericInvokeArgsRejectsNonDecimalSyntax(t *testing.T) {
	for _, input := range []string{"0x1.8p1", "1_0.0", "0x1.0p9999999", "0x0.0p9999999"} {
		t.Run(input, func(t *testing.T) {
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeGenericInvokeArgs([]string{"long"}, []json.RawMessage{raw})
			if err == nil {
				t.Fatalf("expected decoding error, got %v", got)
			}
			var fieldErr *GenericInvokeArgumentError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("expected structured error, got %v", err)
			}
			if got != nil || fieldErr.Kind != ArgumentErrorType || fieldErr.Field != "args[0]" || fieldErr.Expected != "long" || fieldErr.Actual != "string" || fieldErr.Cause == nil {
				t.Fatalf("unexpected result %v or structured error: %+v", got, fieldErr)
			}
		})
	}
}
