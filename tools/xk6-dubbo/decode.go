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
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	hessian "github.com/apache/dubbo-go-hessian2"
)

func decodeArgsJSON(parameterTypes []string, argsJSON string) ([]hessian.Object, error) {
	trimmed := strings.TrimSpace(argsJSON)
	var rawArgs []json.RawMessage
	if trimmed == "" || trimmed == "null" {
		rawArgs = nil
	} else if err := json.Unmarshal([]byte(trimmed), &rawArgs); err != nil {
		return nil, fmt.Errorf("args must be a JSON array: %w", err)
	}

	if len(parameterTypes) != len(rawArgs) {
		return nil, fmt.Errorf("parameter types count %d does not match args count %d", len(parameterTypes), len(rawArgs))
	}

	decoded := make([]hessian.Object, len(rawArgs))
	for index, arg := range rawArgs {
		if strings.TrimSpace(parameterTypes[index]) == "" {
			return nil, fmt.Errorf("missing parameter type at index %d", index)
		}
		val, err := decodeArg(parameterTypes[index], arg)
		if err != nil {
			return nil, fmt.Errorf("invalid argument at index %d for type %s: %w", index, strings.TrimSpace(parameterTypes[index]), err)
		}
		decoded[index] = val
	}
	return decoded, nil
}

func decodeArg(parameterType string, raw json.RawMessage) (any, error) {
	parameterType = strings.TrimSpace(parameterType)
	if isNullRawMessage(raw) {
		switch parameterType {
		case "byte", "short", "int", "long", "float", "double", "boolean", "char":
			return nil, fmt.Errorf("null is not allowed for primitive type %s", parameterType)
		}
		return nil, nil
	}

	if elementType, isArray := splitArrayType(parameterType); isArray {
		return decodeArrayArg(elementType, raw)
	}

	switch parameterType {
	case "java.lang.String", "String":
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("expected JSON string: %w", err)
		}
		return value, nil
	case "boolean", "java.lang.Boolean":
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("expected JSON boolean: %w", err)
		}
		return value, nil
	case "byte", "java.lang.Byte":
		return decodeInt8Raw(raw)
	case "short", "java.lang.Short":
		return decodeInt16Raw(raw)
	case "int", "java.lang.Integer":
		return decodeInt32Raw(raw)
	case "long", "java.lang.Long":
		return decodeInt64Raw(raw)
	case "float", "java.lang.Float":
		return decodeFloat32Raw(raw)
	case "double", "java.lang.Double":
		return decodeFloat64Raw(raw)
	case "char", "java.lang.Character":
		return decodeCharRaw(raw)
	default:
		return decodeJSONValue(raw)
	}
}

func decodeArrayArg(elementType string, raw json.RawMessage) (any, error) {
	switch strings.TrimSpace(elementType) {
	case "byte", "java.lang.Byte":
		return decodeRawArray(raw, decodeInt8Raw)
	case "short", "java.lang.Short":
		return decodeRawArray(raw, decodeInt16Raw)
	case "int", "java.lang.Integer":
		return decodeRawArray(raw, decodeInt32Raw)
	case "long", "java.lang.Long":
		return decodeRawArray(raw, decodeInt64Raw)
	case "float", "java.lang.Float":
		return decodeRawArray(raw, decodeFloat32Raw)
	case "double", "java.lang.Double":
		return decodeRawArray(raw, decodeFloat64Raw)
	case "char", "java.lang.Character":
		return decodeRawArray(raw, decodeCharRaw)
	default:
		return decodeRawArray(raw, func(item json.RawMessage) (any, error) {
			return decodeArg(elementType, item)
		})
	}
}

func splitArrayType(parameterType string) (string, bool) {
	if strings.HasSuffix(parameterType, "[]") {
		return strings.TrimSuffix(parameterType, "[]"), true
	}
	return "", false
}

func decodeRawArray[T any](raw json.RawMessage, decode func(json.RawMessage) (T, error)) ([]T, error) {
	if isNullRawMessage(raw) {
		return nil, nil
	}
	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil {
		return nil, fmt.Errorf("expected JSON array: %w", err)
	}
	result := make([]T, len(elements))
	for i, el := range elements {
		v, err := decode(el)
		if err != nil {
			return nil, fmt.Errorf("invalid array element at index %d: %w", i, err)
		}
		result[i] = v
	}
	return result, nil
}

func decodeInt8Raw(raw json.RawMessage) (int8, error) {
	v, err := parseBoundedInt64Raw(raw, math.MinInt8, math.MaxInt8)
	if err != nil {
		return 0, err
	}
	return int8(v), nil
}

func decodeInt16Raw(raw json.RawMessage) (int16, error) {
	v, err := parseBoundedInt64Raw(raw, math.MinInt16, math.MaxInt16)
	if err != nil {
		return 0, err
	}
	return int16(v), nil
}

func decodeInt32Raw(raw json.RawMessage) (int32, error) {
	v, err := parseBoundedInt64Raw(raw, math.MinInt32, math.MaxInt32)
	if err != nil {
		return 0, err
	}
	return int32(v), nil
}

func decodeInt64Raw(raw json.RawMessage) (int64, error) {
	return parseBoundedInt64Raw(raw, math.MinInt64, math.MaxInt64)
}

func decodeFloat32Raw(raw json.RawMessage) (float32, error) {
	v, err := parseFloat64Raw(raw)
	if err != nil {
		return 0, err
	}
	if math.Abs(v) > math.MaxFloat32 {
		return 0, fmt.Errorf("value %v out of float32 range", v)
	}
	return float32(v), nil
}

func decodeFloat64Raw(raw json.RawMessage) (float64, error) {
	return parseFloat64Raw(raw)
}

func decodeCharRaw(raw json.RawMessage) (uint16, error) {
	if text, ok, err := parseJSONStringRaw(raw); err != nil {
		return 0, err
	} else if ok {
		runes := []rune(text)
		if len(runes) != 1 {
			return 0, fmt.Errorf("expected single character")
		}
		if runes[0] < 0 || runes[0] > math.MaxUint16 {
			return 0, fmt.Errorf("character %q out of range", text)
		}
		return uint16(runes[0]), nil
	}
	v, err := parseBoundedInt64Raw(raw, 0, math.MaxUint16)
	if err != nil {
		return 0, err
	}
	return uint16(v), nil
}

func parseBoundedInt64Raw(raw json.RawMessage, minValue, maxValue int64) (int64, error) {
	v, err := parseInt64Raw(raw)
	if err != nil {
		return 0, err
	}
	if v < minValue || v > maxValue {
		return 0, fmt.Errorf("value %d out of range", v)
	}
	return v, nil
}

func decodeJSONValue(raw json.RawMessage) (any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return normalizeNumbers(v)
}

// Keep integer tokens exact even when no nested field schema is available.
func normalizeNumbers(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		if !strings.ContainsAny(string(v), ".eE") {
			return v.Int64()
		}
		r, err := decimalValue(string(v), 512)
		if err != nil {
			return nil, err
		}
		if r.IsInt() {
			if !r.Num().IsInt64() {
				return nil, fmt.Errorf("integer outside int64 range")
			}
			return r.Num().Int64(), nil
		}
		return v.Float64()
	case []any:
		for i, item := range v {
			n, err := normalizeNumbers(item)
			if err != nil {
				return nil, fmt.Errorf("element %d: %w", i, err)
			}
			v[i] = n
		}
	case map[string]any:
		for k, item := range v {
			n, err := normalizeNumbers(item)
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", k, err)
			}
			v[k] = n
		}
	}
	return value, nil
}

// Bound work before expanding an exponent into an exact rational.
func decimalValue(text string, maxExponent int) (*big.Rat, error) {
	if len(text) > 512 || strings.ContainsAny(text, "/xXpP_") {
		return nil, fmt.Errorf("invalid decimal")
	}
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exp, err := strconv.Atoi(text[i+1:])
		if err != nil || exp < -maxExponent || exp > maxExponent {
			return nil, fmt.Errorf("decimal exponent out of range")
		}
	}
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, fmt.Errorf("invalid decimal")
	}
	return r, nil
}

func parseInt64Raw(raw json.RawMessage) (int64, error) {
	if text, ok, err := parseJSONStringRaw(raw); err != nil {
		return 0, err
	} else if ok {
		return parseInt64Text(text)
	}
	return parseInt64Text(strings.TrimSpace(string(raw)))
}

func parseFloat64Raw(raw json.RawMessage) (float64, error) {
	if text, ok, err := parseJSONStringRaw(raw); err != nil {
		return 0, err
	} else if ok {
		return parseFloat64Text(text)
	}
	return parseFloat64Text(strings.TrimSpace(string(raw)))
}

func parseJSONStringRaw(raw json.RawMessage) (string, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '"' {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, err
	}
	return value, true, nil
}

func parseInt64Text(text string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, fmt.Errorf("empty value")
	}
	if len(text) > 64 {
		return 0, fmt.Errorf("integer value is too long")
	}
	if strings.ContainsAny(text, ".eE") {
		r, err := decimalValue(text, 64)
		if err != nil {
			return 0, err
		}
		if !r.IsInt() || !r.Num().IsInt64() {
			return 0, fmt.Errorf("expected exact int64")
		}
		return r.Num().Int64(), nil
	}
	return strconv.ParseInt(text, 10, 64)
}

func parseFloat64Text(text string) (float64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, fmt.Errorf("empty value")
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("invalid numeric value")
	}
	return v, nil
}

func isNullRawMessage(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}
