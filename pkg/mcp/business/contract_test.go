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

package business

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

func TestResolveOperationAndRestoreArguments(t *testing.T) {
	operation := testOperation()
	bindings := DefaultParameterBindings(operation.ParameterTypes)
	bindings[0].Alias = "tenantId"
	bindings[1].Alias = "request"

	contract, err := ResolveOperation("mesh-1", operation, bindings, []*meshresource.ServiceProviderMetadataResource{
		testProviderMetadata("provider-a", map[string]string{
			"id":    "long",
			"items": "java.util.List<java.lang.Long>",
		}),
	})
	require.NoError(t, err)
	require.NotEmpty(t, contract.InputFingerprint)
	require.NotEmpty(t, contract.OutputFingerprint)

	args, err := RestoreJSONArguments(contract, []byte(`{
        "request":{"id":"9223372036854775807","items":["1","2"]},
        "tenantId":"tenant-a"
    }`))
	require.NoError(t, err)
	require.Equal(t, "tenant-a", args[0])
	request := args[1].(map[string]any)
	require.Equal(t, "9223372036854775807", request["id"])
	require.Equal(t, []any{"1", "2"}, request["items"])
}

func TestRestoreArgumentsSharesContractAcrossConcurrentCalls(t *testing.T) {
	contract, err := ResolveOperation("mesh-1", testOperation(), nil, []*meshresource.ServiceProviderMetadataResource{
		testProviderMetadata("provider", map[string]string{"id": "long"}),
	})
	require.NoError(t, err)
	for range 8 {
		t.Run("restore", func(t *testing.T) {
			t.Parallel()
			input := fmt.Sprintf(`{"arg0":%q,"arg1":{"id":"42"}}`, t.Name())
			args, err := RestoreJSONArguments(contract, []byte(input))
			require.NoError(t, err)
			require.Equal(t, []any{t.Name(), map[string]any{"id": "42"}}, args)
			input = `{"arg0":"tenant","arg1":{"id":"42"},"unexpected":true}`
			_, err = RestoreJSONArguments(contract, []byte(input))
			require.ErrorContains(t, err, "arguments do not match input schema")
		})
	}
}

func TestRecursiveInputKeepsAnIndependentContract(t *testing.T) {
	op := testOperation()
	bindings := DefaultParameterBindings(op.ParameterTypes)
	provider := testProviderMetadata("orders", map[string]string{
		"id": "long", "child": "com.example.OrderRequest",
	})
	contract, err := ResolveOperation("mesh-1", op, bindings, []*meshresource.ServiceProviderMetadataResource{provider})
	require.NoError(t, err)

	op.ParameterTypes[1] = "int"
	bindings[1].Alias = "renamed"
	provider.Spec.Types[0].Properties["id"] = "int"
	input := map[string]any{"child": map[string]any{"id": "9223372036854775807"}}
	args, err := RestoreJSONArguments(contract, []byte(`{"arg0":"tenant","arg1":{"child":{"id":"9223372036854775807"}}}`))
	require.NoError(t, err)
	require.Equal(t, input, args[1])
}

func TestResolveOperationRejectsUnknownProperty(t *testing.T) {
	operation := testOperation()
	contract, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{
		testProviderMetadata("provider-a", map[string]string{"id": "long"}),
	})
	require.NoError(t, err)

	_, err = RestoreJSONArguments(contract, []byte(`{"arg0":"tenant-a","arg1":{"unknown": true}}`))
	require.ErrorContains(t, err, "arguments do not match input schema")
}

func TestResolveOperationRejectsConflictingDefinitions(t *testing.T) {
	operation := testOperation()
	_, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{
		testProviderMetadata("provider-a", map[string]string{"id": "long"}),
		testProviderMetadata("provider-b", map[string]string{"id": "java.lang.String"}),
	})
	require.ErrorContains(t, err, "provider definitions disagree")
}

func TestResolveOperationFingerprintsIgnoreProviderAndPropertyOrder(t *testing.T) {
	operation := testOperation()
	first := testProviderMetadata("provider-a", map[string]string{"id": "long", "name": "java.lang.String"})
	second := testProviderMetadata("provider-b", map[string]string{"name": "java.lang.String", "id": "long"})
	before, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{first, second})
	require.NoError(t, err)
	after, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{second, first})
	require.NoError(t, err)
	require.Equal(t, before.InputFingerprint, after.InputFingerprint)
	require.Equal(t, before.OutputFingerprint, after.OutputFingerprint)

	second.Spec.Types[2].Properties["status"] = "java.lang.String"
	mixed, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{first, second})
	require.NoError(t, err)
	reordered, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{second, first, second})
	require.NoError(t, err)
	require.Equal(t, mixed, reordered)
	require.True(t, mixed.MixedOutput)
	require.Equal(t, before.InputFingerprint, mixed.InputFingerprint)
	require.NotEqual(t, before.OutputFingerprint, mixed.OutputFingerprint)
	changed, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{second})
	require.NoError(t, err)
	require.Equal(t, before.InputFingerprint, changed.InputFingerprint)
	require.NotEqual(t, before.OutputFingerprint, changed.OutputFingerprint)
}

func TestResolveOperationRejectsAmbiguousMethodAndRawCollection(t *testing.T) {
	operation := testOperation()
	provider := testProviderMetadata("provider-a", map[string]string{"id": "long"})
	provider.Spec.Methods = append(provider.Spec.Methods, &meshproto.Method{
		Name:           operation.MethodName,
		ParameterTypes: operation.ParameterTypes,
		ReturnType:     "java.lang.String",
	})
	_, err := ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{provider})
	require.ErrorContains(t, err, "conflicting return types")

	provider.Spec.Methods = provider.Spec.Methods[:1]
	provider.Spec.Types[0].Properties["raw"] = "java.util.List"
	provider.Spec.Types = append(provider.Spec.Types, &meshproto.Type{
		Type:  "java.util.List",
		Items: []string{"java.lang.String"},
	})
	_, err = ResolveOperation("mesh-1", operation, nil, []*meshresource.ServiceProviderMetadataResource{provider})
	require.ErrorContains(t, err, "not supported")
}

func TestPublishedConflictOnlyBlocksReachableInputs(t *testing.T) {
	provider := testProviderMetadata("provider", map[string]string{"id": "long"})
	binding := &meshproto.MCPToolBinding{Operation: testOperation()}
	definition := provider.Spec
	resolve := func() (*ResolvedContract, error) {
		return ResolvePublishedOperation("mesh-1", binding, []*meshresource.ServiceProviderMetadataResource{provider})
	}
	initial, err := resolve()
	require.NoError(t, err)
	definition.Types = append(definition.Types, &meshproto.Type{Type: "Unused"}, &meshproto.Type{Type: "Unused", Properties: map[string]string{"x": "long"}})
	valid, err := resolve()
	require.NoError(t, err)
	require.NoError(t, valid.OutputError)
	require.Equal(t, initial.OutputFingerprint, valid.OutputFingerprint)

	definition.Types = append(definition.Types, &meshproto.Type{Type: "com.example.Order"})
	warning, err := resolve()
	require.NoError(t, err)
	require.ErrorContains(t, warning.OutputError, "conflicting definitions")
	require.Equal(t, initial.InputFingerprint, warning.InputFingerprint)
	definition.Methods = append(definition.Methods, &meshproto.Method{Name: "createOrder", ParameterTypes: binding.Operation.ParameterTypes, ReturnType: "void"})
	warning, err = resolve()
	require.NoError(t, err)
	require.ErrorContains(t, warning.OutputError, "conflicting return types")
	require.Equal(t, initial.InputFingerprint, warning.InputFingerprint)

	definition.Types[0].Properties["order"] = "com.example.Order"
	_, err = resolve()
	require.ErrorContains(t, err, "conflicting definitions")
}

func TestResolveOperationRejectsInvalidReturnContract(t *testing.T) {
	provider := testProviderMetadata("provider-a", map[string]string{"id": "long"})
	provider.Spec.Methods[0].ReturnType = "java.util.Map<java.lang.Integer,java.lang.String>"
	provider.Spec.Types = append(provider.Spec.Types, &meshproto.Type{
		Type:  provider.Spec.Methods[0].ReturnType,
		Items: []string{"java.lang.Integer", "java.lang.String"},
	})
	operation := testOperation()
	metadata := []*meshresource.ServiceProviderMetadataResource{provider}
	_, err := ResolveOperation("mesh-1", operation, nil, metadata)
	require.ErrorContains(t, err, "non-string key")

	published := &meshproto.MCPToolBinding{Operation: operation}
	contract, err := ResolvePublishedOperation("mesh-1", published, metadata)
	require.NoError(t, err)
	require.ErrorContains(t, contract.OutputError, "non-string key")
	require.NotEmpty(t, contract.InputFingerprint)
	require.Empty(t, contract.OutputFingerprint)
	require.NotEmpty(t, contract.RelatedTypes)

	conflicting := testProviderMetadata("provider-b", map[string]string{"id": "java.lang.String"})
	_, err = ResolvePublishedOperation("mesh-1", published, append(metadata, conflicting))
	require.ErrorContains(t, err, "provider definitions disagree")
}

func TestRestoreArgumentsRejectsOutOfRangeNestedLong(t *testing.T) {
	contract, err := ResolveOperation("mesh-1", testOperation(), nil, []*meshresource.ServiceProviderMetadataResource{
		testProviderMetadata("provider-a", map[string]string{"id": "long"}),
	})
	require.NoError(t, err)
	_, err = RestoreJSONArguments(contract, []byte(`{"arg0":"tenant-a","arg1":{"id": "9223372036854775808"}}`))
	require.ErrorContains(t, err, "invalid long value")
}

func TestValidateParameterBindings(t *testing.T) {
	parameterTypes := []string{"java.lang.String", "int"}
	require.NoError(t, ValidateParameterBindings(DefaultParameterBindings(parameterTypes), parameterTypes))

	require.Error(t, ValidateParameterBindings([]*meshproto.MCPParameterBinding{
		{Position: 0, Alias: "same"},
		{Position: 1, Alias: "same"},
	}, parameterTypes))
	require.Error(t, ValidateParameterBindings([]*meshproto.MCPParameterBinding{
		{Position: 0, Alias: "arg0"},
		{Position: 0, Alias: "arg1"},
	}, parameterTypes))
}

func testOperation() *meshproto.MCPOperation {
	return &meshproto.MCPOperation{
		ServiceName:    "com.example.OrderService",
		Group:          "trade",
		Version:        "1.0.0",
		MethodName:     "createOrder",
		ParameterTypes: []string{"java.lang.String", "com.example.OrderRequest"},
		Protocol:       "dubbo",
	}
}

func testProviderMetadata(name string, requestProperties map[string]string) *meshresource.ServiceProviderMetadataResource {
	resource := meshresource.NewServiceProviderMetadataResourceWithAttributes(name, "mesh-1")
	resource.ObjectMeta = metav1.ObjectMeta{Name: name}
	resource.Mesh = "mesh-1"
	resource.Spec = &meshproto.ServiceProviderMetadata{
		ServiceName:     "com.example.OrderService",
		Group:           "trade",
		Version:         "1.0.0",
		ProviderAppName: name,
		Methods: []*meshproto.Method{{
			Name:           "createOrder",
			ParameterTypes: []string{"java.lang.String", "com.example.OrderRequest"},
			ReturnType:     "com.example.Order",
		}},
		Types: []*meshproto.Type{
			{
				Type:       "com.example.OrderRequest",
				Properties: requestProperties,
			},
			{
				Type:  "java.util.List<java.lang.Long>",
				Items: []string{"java.lang.Long"},
			},
			{
				Type:       "com.example.Order",
				Properties: map[string]string{"id": "long"},
			},
		},
	}
	return resource
}

func TestRestoreJSONArgumentsKeepsExactNestedIntegers(t *testing.T) {
	const list = "java.util.List<java.lang.Integer>"
	provider := testProviderMetadata("orders", map[string]string{"items": list, "price": "double"})
	provider.Spec.Types = append(provider.Spec.Types, &meshproto.Type{Type: list, Items: []string{"java.lang.Integer"}})
	contract, err := ResolveOperation("mesh-1", testOperation(), nil, []*meshresource.ServiceProviderMetadataResource{provider})
	require.NoError(t, err)
	_, err = RestoreJSONArguments(contract, []byte(`{"arg0":"orders","arg1":{"items":[1000000000.00000001],"price":3.5}}`))
	require.ErrorContains(t, err, "not an integer")
	args, err := RestoreJSONArguments(contract, []byte(`{"arg0":"orders","arg1":{"items":[2.0,3e1],"price":3.5}}`))
	require.NoError(t, err)
	require.Equal(t, map[string]any{"items": []any{int32(2), int32(30)}, "price": 3.5}, args[1])
}

func TestToolTimeoutMustFitDuration(t *testing.T) {
	tool := &meshproto.MCPToolBinding{ToolId: NewToolID(), ToolName: "query", Description: "Query", TimeoutEnabled: true}
	draft := &meshproto.MCPServerSnapshot{Tools: []*meshproto.MCPToolBinding{tool}}
	tool.TimeoutMillis = math.MaxInt64 / int64(time.Millisecond)
	require.NoError(t, ValidateToolIdentity(draft))
	tool.TimeoutMillis++
	require.ErrorContains(t, ValidateToolIdentity(draft), "timeoutMillis")
	tool.TimeoutEnabled = false
	require.NoError(t, ValidateToolIdentity(draft))
}
