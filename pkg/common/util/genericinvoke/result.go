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

package genericinvoke

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// NormalizeResult converts Hessian objects, including nested map[any]any,
// to JSON-compatible values without rounding int64 fields through float64.
func NormalizeResult(result any) (any, error) {
	return normalizeJSONValue(reflect.ValueOf(result), 0)
}

func normalizeJSONValue(value reflect.Value, depth int) (any, error) {
	// A provider can return a cyclic object graph, which JSON cannot represent.
	if depth > 128 {
		return nil, errors.New("cyclic or excessively nested invocation result")
	}
	if !value.IsValid() {
		return nil, nil
	}
	if (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) && value.IsNil() {
		return nil, nil
	}
	if value.CanInterface() {
		if marshaler, ok := value.Interface().(json.Marshaler); ok {
			return marshaler, nil
		}
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		return normalizeJSONValue(value.Elem(), depth+1)
	case reflect.Map:
		normalized := make(map[string]any, value.Len())
		iter := value.MapRange()
		for iter.Next() {
			key, err := normalizeJSONValue(iter.Key(), depth+1)
			if err != nil {
				return nil, err
			}
			name := fmt.Sprint(key)
			if _, exists := normalized[name]; exists {
				return nil, errors.New("multiple map keys encode to the same JSON field")
			}
			normalized[name], err = normalizeJSONValue(iter.Value(), depth+1)
			if err != nil {
				return nil, err
			}
		}
		return normalized, nil
	case reflect.Slice, reflect.Array:
		normalized := make([]any, value.Len())
		for index := 0; index < value.Len(); index++ {
			item, err := normalizeJSONValue(value.Index(index), depth+1)
			if err != nil {
				return nil, err
			}
			normalized[index] = item
		}
		return normalized, nil
	case reflect.Struct:
		return normalizeJSONStruct(value, depth)
	default:
		if value.CanInterface() {
			return value.Interface(), nil
		}
		return fmt.Sprint(value), nil
	}
}

func normalizeJSONStruct(value reflect.Value, depth int) (map[string]any, error) {
	structType := value.Type()
	normalized := make(map[string]any, structType.NumField())
	for index := 0; index < structType.NumField(); index++ {
		field := structType.Field(index)
		if !field.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		item, err := normalizeJSONValue(value.Field(index), depth+1)
		if err != nil {
			return nil, err
		}
		normalized[name] = item
	}
	return normalized, nil
}
