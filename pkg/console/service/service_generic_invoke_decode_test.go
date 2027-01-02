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
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"dubbo.apache.org/dubbo-go/v3/filter/generic/generalizer"
	hessian "github.com/apache/dubbo-go-hessian2"
	javabig "github.com/dubbogo/gost/math/big"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	memoryst "github.com/apache/dubbo-admin/pkg/store/memory"
)

func decodeProviderArgs(detail *model.ServiceMethodDetailResp, args []json.RawMessage, goProvider bool) ([]any, error) {
	return (&argumentDecoder{goProvider: goProvider}).decodeArgs(detail, args)
}

func TestGenericInvokeScalars(t *testing.T) {
	for _, tc := range []struct {
		types []string
		raw   string
		want  any
	}{
		{[]string{"byte", "java.lang.Byte", "int8"}, "-128", int8(-128)},
		{[]string{"short", "java.lang.Short", "int16"}, "-32768", int16(-32768)},
		{[]string{"int", "java.lang.Integer", "int32", "rune"}, "2147483647", int32(math.MaxInt32)},
		{[]string{"long", "java.lang.Long", "int64"}, `"9223372036854775807"`, int64(math.MaxInt64)},
		{[]string{"long"}, "9.223372036854775807e18", int64(math.MaxInt64)},
		{[]string{"uint8"}, "255", uint8(255)},
		{[]string{"uint16"}, "65535", uint16(65535)},
		{[]string{"uint32"}, "4294967295", uint32(math.MaxUint32)},
		{[]string{"uint64"}, "42", uint64(42)},
		{[]string{"uint64"}, "18446744073709551615", uint64(math.MaxUint64)},
		{[]string{"uint64"}, `"18446744073709551615"`, uint64(math.MaxUint64)},
		{[]string{"uint64"}, "1.8446744073709551615e19", uint64(math.MaxUint64)},
		{[]string{"uint"}, "42", uint(42)},
		{[]string{"float", "java.lang.Float", "float32"}, "1.5", float32(1.5)},
		{[]string{"double", "java.lang.Double", "float64"}, "1.5", float64(1.5)},
		{[]string{"double"}, "1e23", 1e23},
		{[]string{"double"}, "1e300", 1e300},
		{[]string{"double"}, "1.7976931348623157e308", math.MaxFloat64},
		{[]string{"float"}, "3.4028235e38", float32(math.MaxFloat32)},
		{[]string{"java.math.BigDecimal"}, "12345678901234567890.1200", "12345678901234567890.1200"},
		{[]string{"java.util.Date"}, "1700000000000", int64(1700000000000)},
		{[]string{"java.time.LocalDate"}, `"2026-01-01"`, "2026-01-01"},
		{[]string{"java.util.Set", "java.util.HashSet", "java.util.ArrayList"}, `[1]`, []any{int64(1)}},
		{[]string{"java.util.LinkedHashMap", "java.util.TreeMap"}, `{"id":1}`, map[string]any{"id": int64(1)}},
		{[]string{"boolean", "java.lang.Boolean", "bool"}, "false", false},
		{[]string{"char", "java.lang.Character"}, `"文"`, "文"},
		{[]string{"string", "java.lang.String"}, `"3"`, "3"},
		{[]string{"long[]", "[]int64", "[1]int64"}, `["9223372036854775807"]`, []int64{math.MaxInt64}},
		{[]string{"java.lang.Long[]"}, `[null, 2]`, []any{nil, int64(2)}},
		{[]string{"java.util.Map"}, `{"count":9.223372036854775807e18,"fraction":0.5}`, map[string]any{"count": int64(math.MaxInt64), "fraction": 0.5}},
		{[]string{"java.util.Map", "java.lang.Object"}, `{"price":0.1}`, map[string]any{"price": 0.1}},
		{[]string{"", "Unknown", "java.lang.Number"}, "42", int64(42)},
		{[]string{"map[int32][]int64"}, `{"1":[2]}`, map[any]any{int32(1): []int64{2}}},
	} {
		for _, typ := range tc.types {
			t.Run(typ, func(t *testing.T) {
				args, err := decodeProviderArgs(&model.ServiceMethodDetailResp{ParameterTypes: []string{typ}}, []json.RawMessage{json.RawMessage(tc.raw)}, false)
				require.NoError(t, err)
				require.Equal(t, tc.want, args[0])
			})
		}
	}
	detail := &model.ServiceMethodDetailResp{ParameterTypes: []string{"int", "byte", "java.math.BigInteger"}}
	args, err := decodeProviderArgs(detail, []json.RawMessage{json.RawMessage("42"), json.RawMessage("255"), json.RawMessage(`"123456789012345678901234567890"`)}, true)
	require.NoError(t, err)
	require.Equal(t, int(42), args[0])
	require.Equal(t, byte(255), args[1])
	encoder := hessian.NewEncoder()
	require.NoError(t, encoder.Encode(args[2]))
	decoded, err := hessian.NewDecoder(encoder.Buffer()).Decode()
	require.NoError(t, err)
	require.Equal(t, "123456789012345678901234567890", decoded.(*javabig.Integer).String())
}

func TestIsGoProvider(t *testing.T) {
	require.True(t, isGoProvider(map[string]string{"language": "Go"}))
	require.True(t, isGoProvider(map[string]string{"language": "golang"}))
	require.True(t, isGoProvider(map[string]string{"release": "dubbo-go-3.0"}))
	require.True(t, isGoProvider(map[string]string{"release": "Dubbo-Golang-3.0"}))
	require.False(t, isGoProvider(map[string]string{"language": "java", "release": "dubbo-go-3.0"}))
	require.False(t, isGoProvider(nil))
}

func TestGenericInvokeGoUintBounds(t *testing.T) {
	detail := &model.ServiceMethodDetailResp{ParameterTypes: []string{"uint"}}
	maxValue := strconv.FormatUint(uint64(math.MaxUint), 10)
	args, err := decodeProviderArgs(detail, []json.RawMessage{json.RawMessage(maxValue)}, true)
	require.NoError(t, err)
	require.Equal(t, uint(math.MaxUint), args[0])

	overflow := "18446744073709551616"
	if strconv.IntSize == 32 {
		overflow = "4294967296"
	}
	_, err = decodeProviderArgs(detail, []json.RawMessage{json.RawMessage(overflow)}, true)
	require.ErrorContains(t, err, "outside uint wire range")
}

func TestGenericInvokeRejectsUnsafeValues(t *testing.T) {
	for _, tc := range []struct{ typ, raw, message string }{
		{"long", "9223372036854775808", "out of range"},
		{"int64", "9223372036854775806.9", "not an integer"},
		{"uint64", `"18446744073709551616"`, "wire range"},
		{"uint64", "-1", "wire range"},
		{"uint64", "1.5", "wire range"},
		{"uint64", "1e65", "wire range"},
		{"float32", "1e39", "out of range"},
		{"float32", "16777217", "loses precision"},
		{"double", "9223372036854775807", "loses precision"},
		{"bool", `"true"`, "got string"},
		{"int", "null", "got null"},
		{"java.lang.String", "42", "got number"},
		{"[]int16", "[32768]", "arg0[0]: expected int16"},
		{"[2]int32", "[]", "got 0 elements"},
		{"double", `"0x1p-2"`, "decimal"},
		{"java.lang.Object", "1e309", "numeric type metadata required"},
		{"any", "1e-65", "numeric type metadata required"},
		{"java.util.Map", `{"x":[9223372036854775808]}`, `arg0["x"][0]`},
		{"map[int32]string", `{"1":"a","01":"b"}`, "duplicate converted map key"},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			_, err := decodeProviderArgs(&model.ServiceMethodDetailResp{ParameterTypes: []string{tc.typ}}, []json.RawMessage{json.RawMessage(tc.raw)}, false)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

func TestGenericInvokePartialMetadata(t *testing.T) {
	detail := &model.ServiceMethodDetailResp{
		ParameterTypes: []string{"User", "java.util.LinkedList", "java.util.concurrent.ConcurrentHashMap"},
		Types:          []model.ServiceMethodTypeResp{{Type: "User", Properties: map[string]string{"id": "long"}}},
	}
	args, err := decodeProviderArgs(detail, []json.RawMessage{
		json.RawMessage(`{"class":"Admin","id":"42","inherited":9223372036854775807}`),
		json.RawMessage(`[3.14]`),
		json.RawMessage(`{"price":19.99}`),
	}, false)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"class": "Admin", "id": int64(42), "inherited": int64(math.MaxInt64)}, args[0])
	require.Equal(t, []any{3.14}, args[1])
	require.Equal(t, map[string]any{"price": 19.99}, args[2])
}

func TestMissingRequiredFieldOrder(t *testing.T) {
	d := argumentDecoder{types: map[string]model.ServiceMethodTypeResp{
		"User": {Properties: map[string]string{"z": "long", "a": "int"}},
	}}
	_, err := d.decode("user", "User", map[string]any{})
	require.EqualError(t, err, "user.a: expected int, got missing (required field)")
}

func TestProviderMethodWithoutApp(t *testing.T) {
	makeProvider := func(app, idType string) *meshresource.ServiceProviderMetadataResource {
		meta := meshresource.NewServiceProviderMetadataResourceWithAttributes(app, "mesh")
		meta.Spec.ProviderAppName = app
		meta.Spec.Methods = []*meshproto.Method{{Name: "echo", ParameterTypes: []string{"User"}, ReturnType: "void"}}
		meta.Spec.Types = []*meshproto.Type{{Type: "User", Properties: map[string]string{"id": idType}}}
		return meta
	}
	a, b := makeProvider("a", "long"), makeProvider("b", "string")
	for _, list := range [][]*meshresource.ServiceProviderMetadataResource{{a, b}, {b, a}} {
		method, provider := findProviderMethod(list, "", "echo", "User->void")
		require.Same(t, a.Spec.Methods[0], method)
		require.Same(t, a.Spec, provider)
		_, provider = findProviderMethod(list, "b", "echo", "User->void")
		require.Same(t, b.Spec, provider)
	}
}

func TestGenericInvokeProviderOverloads(t *testing.T) {
	user := &meshproto.Method{Name: "echo", ParameterTypes: []string{"User"}, Parameters: []*meshproto.Parameter{{Name: "user", Type: "User"}}, ReturnType: "void"}
	number := &meshproto.Method{Name: "echo", ParameterTypes: []string{"long"}, ReturnType: "void"}
	dynamic := &meshproto.Method{Name: "echo", ParameterTypes: []string{"java.util.Map"}, ReturnType: "void"}
	stores := map[coremodel.ResourceKind]store.ResourceStore{}
	for _, kind := range []coremodel.ResourceKind{meshresource.ServiceProviderMetadataKind, meshresource.InstanceKind, meshresource.RPCInstanceKind} {
		s := memoryst.NewMemoryResourceStore(kind)
		require.NoError(t, s.Init(nil))
		stores[kind] = s
	}
	ctx := &testContext{rm: manager.NewResourceManager(&testRouter{stores: stores}, nil)}
	instance := meshresource.NewInstanceResourceWithAttributes("instance", "mesh")
	instance.Spec.AppName, instance.Spec.Ip, instance.Spec.RpcPort = "app", "127.0.0.1", 20880
	require.NoError(t, stores[instance.ResourceKind()].Add(instance))
	rpc := meshresource.NewRPCInstanceResourceWithAttributes(meshresource.BuildInstanceResName("app", "127.0.0.1", 20880), "mesh")
	rpc.Spec.Ip = "127.0.0.1"
	rpc.Spec.Endpoints = []*meshproto.Endpoint{{Protocol: "dubbo", Port: 20880}}
	require.NoError(t, stores[rpc.ResourceKind()].Add(rpc))
	meta := meshresource.NewServiceProviderMetadataResourceWithAttributes("app", "mesh")
	meta.Spec.ServiceName, meta.Spec.ProviderAppName = "Service", "app"
	meta.Spec.Methods = []*meshproto.Method{user, number, dynamic}
	for _, typ := range []string{"uint64", "uint", "map[string][]uint64", "uint32", "[]uint32", "map[string][]uint32"} {
		meta.Spec.Methods = append(meta.Spec.Methods, &meshproto.Method{Name: "echo", ParameterTypes: []string{typ}, ReturnType: "void"})
	}
	meta.Spec.Types = []*meshproto.Type{
		{Type: "User", Properties: map[string]string{"profile": "Profile", "roles": "java.util.Map<java.lang.String,Role[]>"}},
		{Type: "Profile", Properties: map[string]string{"id": "long"}},
		{Type: "java.util.Map<java.lang.String,Role[]>", Items: []string{"java.lang.String", "Role[]"}},
		{Type: "Role", Enums: []string{"ADMIN", "USER"}},
	}
	require.NoError(t, stores[meta.ResourceKind()].Add(meta))
	other := meshresource.NewServiceProviderMetadataResourceWithAttributes("other", "mesh")
	other.Spec.ServiceName, other.Spec.ProviderAppName = "Service", "another-app"
	other.Spec.Methods = []*meshproto.Method{{Name: "echo", ParameterTypes: []string{"bool"}, ReturnType: "void"}}
	require.NoError(t, stores[other.ResourceKind()].Add(other))

	var calls []genericInvocation
	original := invokeGenericServiceRPC
	t.Cleanup(func() { invokeGenericServiceRPC = original })
	invokeGenericServiceRPC = func(_ context.Context, inv genericInvocation) (any, error) {
		calls = append(calls, inv)
		return nil, nil
	}
	req := model.ServiceGenericInvokeReq{BaseServiceReq: model.BaseServiceReq{Mesh: "mesh", ServiceName: "Service"}, InstanceName: "instance", MethodName: "echo", TimeoutMs: 3000}
	invoke := func(signature, raw string) error {
		req.Signature = signature
		require.NoError(t, json.Unmarshal([]byte(raw), &req.Args))
		_, err := InvokeServiceGeneric(ctx, req)
		return err
	}
	require.ErrorContains(t, invoke("uint64->void", "[9223372036854775808]"), "Hessian2")
	if strconv.IntSize == 64 {
		require.ErrorContains(t, invoke("uint->void", "[18446744073709551615]"), "Hessian2")
	}
	var nested *GenericInvokeArgumentError
	require.ErrorAs(t, invoke("map[string][]uint64->void", `[{"ids":[18446744073709551615]}]`), &nested)
	require.Equal(t, `arg0["ids"][0]`, nested.Field)
	require.Empty(t, calls)
	for _, id := range []string{"9223372036854775809", "9.223372036854775809e18", "9223372036854775809.0"} {
		err := invoke("java.util.Map->void", `[{"id":`+id+`}]`)
		require.Empty(t, calls, "unexpected RPC for id %s", id)
		var fieldErr *GenericInvokeArgumentError
		require.ErrorAs(t, err, &fieldErr)
		require.Equal(t, `arg0["id"]`, fieldErr.Field)
		require.Equal(t, "any", fieldErr.Expected)
		require.Equal(t, "number", fieldErr.Actual)
	}
	require.NoError(t, invoke("long->void", `["9223372036854775807"]`))
	require.Equal(t, []string{"long"}, calls[0].ParameterTypes)
	require.Equal(t, int64(math.MaxInt64), calls[0].Args[0])
	require.NoError(t, invoke("User->void", `[{"profile":{"id":9223372036854775807},"roles":{"a":["ADMIN"]}}]`))
	require.Equal(t, map[string]any{"profile": map[string]any{"id": int64(math.MaxInt64)}, "roles": map[string]any{"a": []any{"ADMIN"}}}, calls[1].Args[0])
	for _, tc := range []struct{ sig, raw, message string }{
		{"long->void", `["9223372036854775808"]`, "out of range"},
		{"User->void", `[{"profile":{},"roles":{}}]`, "user.profile.id: expected long, got missing"},
		{"User->void", `[{"profile":{"id":1},"roles":{"a":["ROOT"]}}]`, `user.roles["a"][0]: expected Role, got string (allowed values: ADMIN, USER)`},
		{"User->void", "[42]", "expected User, got number"},
		{"long->void", "[{}]", "expected long, got object"},
		{"long->void", "[]", "parameter count does not match"},
		{"bool->void", "[true]", "not found"},
	} {
		require.ErrorContains(t, invoke(tc.sig, tc.raw), tc.message)
	}
	require.Len(t, calls, 2)
	require.NoError(t, invoke("User->void", `[{"class":"User"}]`))
	require.Equal(t, map[string]any{"class": "User"}, calls[2].Args[0])
	require.NoError(t, invoke("java.util.Map->void", `[{"price":0.1}]`))
	require.Len(t, calls, 4)
	require.Equal(t, map[string]any{"price": 0.1}, calls[3].Args[0])

	for _, tc := range []struct {
		typ, raw string
		want     any
	}{
		{"uint64", "9223372036854775807", uint64(math.MaxInt64)},
		{"uint32", "4294967295", uint32(math.MaxUint32)},
		{"[]uint32", "[2147483648,4294967295]", []uint32{1 << 31, math.MaxUint32}},
		{"map[string][]uint32", `{"ids":[4294967295]}`, map[string][]uint32{"ids": {math.MaxUint32}}},
	} {
		require.NoError(t, invoke(tc.typ+"->void", "["+tc.raw+"]"))
		encoder := hessian.NewEncoder()
		require.NoError(t, encoder.Encode(calls[len(calls)-1].Args))
		wire, err := hessian.NewDecoder(encoder.Buffer()).Decode()
		require.NoError(t, err)
		got, err := generalizer.GetMapGeneralizer().Realize(wire.([]hessian.Object)[0], reflect.TypeOf(tc.want))
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}

func decodeGenericInvokeArgs(types []string, args []json.RawMessage) ([]any, error) {
	return decodeProviderArgs(&model.ServiceMethodDetailResp{ParameterTypes: types}, args, false)
}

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
					require.Nil(t, got)
					require.Equal(t, "arg0[1]", fieldErr.Field)
					require.Equal(t, strings.TrimSuffix(javaType, "[]"), fieldErr.Expected)
					require.Contains(t, []string{"null", "string", "number", "boolean"}, fieldErr.Actual)
					require.Equal(t, ArgumentErrorType, fieldErr.Kind)
					require.ErrorContains(t, fieldErr.Cause, "arg0[1]")
					require.ErrorContains(t, err, "invalid array element at index 1")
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
		{"empty type with null", "", `null`, nil},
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
			got, err := parseInt64Text(tt.input)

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
			if got, err := parseInt64Text(input); err == nil {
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
			got, err := parseInt64Text(tt.input)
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
