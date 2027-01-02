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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	javabig "github.com/dubbogo/gost/math/big"

	"github.com/apache/dubbo-admin/pkg/console/model"
)

type argumentDecoder struct {
	types             map[string]model.ServiceMethodTypeResp
	goProvider        bool
	hessian2          bool
	needsHessianCheck bool
}

func (d *argumentDecoder) decodeArgs(detail *model.ServiceMethodDetailResp, args []json.RawMessage) ([]any, error) {
	if len(detail.ParameterTypes) != len(args) {
		return nil, fmt.Errorf("parameter types count %d does not match args count %d", len(detail.ParameterTypes), len(args))
	}
	d.types = make(map[string]model.ServiceMethodTypeResp, len(detail.Types))
	for _, def := range detail.Types {
		d.types[def.Type] = def
	}
	result := make([]any, len(args))
	for i, raw := range args {
		path := fmt.Sprintf("arg%d", i)
		if i < len(detail.Parameters) && detail.Parameters[i].Name != "" {
			path = detail.Parameters[i].Name
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var value any
		err := dec.Decode(&value)
		if err == nil && len(bytes.TrimSpace(raw[dec.InputOffset():])) != 0 {
			err = fmt.Errorf("invalid JSON")
		}
		actual := "invalid JSON"
		if err == nil {
			actual = genericJSONType(value)
			result[i], err = d.decode(path, detail.ParameterTypes[i], value)
		}
		if err != nil {
			expected := strings.TrimSpace(detail.ParameterTypes[i])
			var fieldErr *GenericInvokeArgumentError
			if !errors.As(err, &fieldErr) {
				fieldErr = &GenericInvokeArgumentError{Kind: ArgumentErrorType, Field: path, Actual: actual, Cause: err}
				err = fieldErr
			}
			if fieldErr.Field == path {
				fieldErr.Field, fieldErr.Expected = fmt.Sprintf("args[%d]", i), expected
			}
			return nil, fmt.Errorf("invalid argument at index %d for type %s: %w", i, expected, err)
		}
	}
	return result, nil
}

func argumentError(path, typ string, value any, reason string) error {
	return argumentTypeError(path, typ, genericJSONType(value), reason)
}

func argumentTypeError(path, typ, actual, reason string) error {
	return &GenericInvokeArgumentError{
		Kind: ArgumentErrorType, Field: path, Expected: typ, Actual: actual,
		Cause: fmt.Errorf("%s: expected %s, got %s (%s)", path, typ, actual, reason),
	}
}

func genericJSONType(value any) string {
	switch value.(type) {
	case json.Number:
		return "number"
	case string:
		return "string"
	case bool:
		return "boolean"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "null"
}

// The sample values carry both the scalar width and the slice element type used by Hessian.
var scalarSamples = map[string]any{
	"byte": int8(0), "Byte": int8(0), "int8": int8(0),
	"short": int16(0), "Short": int16(0), "int16": int16(0),
	"int": int32(0), "Integer": int32(0), "int32": int32(0), "rune": int32(0),
	"long": int64(0), "Long": int64(0), "int64": int64(0),
	"uint": uint(0), "uint8": uint8(0), "uint16": uint16(0), "uint32": uint32(0), "uint64": uint64(0),
	"float": float32(0), "Float": float32(0), "float32": float32(0),
	"double": float64(0), "Double": float64(0), "float64": float64(0),

	"bool": false, "boolean": false, "Boolean": false, "string": "", "String": "",
}

func (d argumentDecoder) scalarType(typ string) reflect.Type {
	if d.goProvider {
		switch typ {
		case "int":
			return reflect.TypeFor[int]()
		case "byte":
			return reflect.TypeFor[byte]()
		}
	}
	return reflect.TypeOf(scalarSamples[strings.TrimPrefix(typ, "java.lang.")])
}

var genericInvokeDecimalPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
var errFractionalValue = errors.New("not an integer")

func parseIntegerText(text string) (*big.Int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("empty value")
	}

	// Bound numeric input before arbitrary-precision parsing.
	const (
		maxNumericTextLen = 64
		maxExponent       = 64
	)
	if len(text) > maxNumericTextLen {
		return nil, fmt.Errorf("integer value is too long")
	}
	if !genericInvokeDecimalPattern.MatchString(text) {
		return nil, fmt.Errorf("invalid integer value %q", text)
	}
	if !strings.ContainsAny(text, ".eE") {
		n, _ := new(big.Int).SetString(text, 10) // Decimal digits validated above.
		return n, nil
	}

	// Reject excessive exponents before allocating big integers.
	if index := strings.IndexAny(text, "eE"); index >= 0 {
		exp, err := strconv.ParseInt(text[index+1:], 10, 64)
		if err != nil || exp < -maxExponent || exp > maxExponent {
			return nil, fmt.Errorf("invalid integer exponent in %q", text)
		}
	}

	// Parse exactly without float64 precision loss.
	value, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, fmt.Errorf("invalid integer value %q", text)
	}
	if !value.IsInt() {
		return nil, fmt.Errorf("value %q is %w", text, errFractionalValue)
	}
	return value.Num(), nil
}

func parseInt64Text(text string) (int64, error) {
	n, err := parseIntegerText(text)
	if err != nil {
		return 0, err
	}
	if !n.IsInt64() {
		return 0, fmt.Errorf("value %q out of range for int64", text)
	}
	return n.Int64(), nil
}

func (d *argumentDecoder) decodeScalar(typ string, target reflect.Type, value any) (any, error) {
	if reflect.TypeOf(value) == target {
		return value, nil
	}
	var text string
	switch v := value.(type) {
	case json.Number:
		text = v.String()
	case string:
		text = strings.TrimSpace(v)
	default:
		return nil, fmt.Errorf("incorrect scalar type")
	}
	out := reflect.New(target).Elem()
	switch target.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := parseInt64Text(text)
		if err != nil {
			return nil, err
		}
		if out.OverflowInt(n) {
			return nil, fmt.Errorf("value out of range for %s", typ)
		}
		out.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := parseIntegerText(text)
		if err != nil || !n.IsUint64() || out.OverflowUint(n.Uint64()) {
			return nil, fmt.Errorf("outside %s wire range", typ)
		}
		if !n.IsInt64() {
			if d.hessian2 {
				return nil, fmt.Errorf("exceeds Hessian2 maximum %d", math.MaxInt64)
			}
			d.needsHessianCheck = true
		}
		out.SetUint(n.Uint64())
	case reflect.Float32, reflect.Float64:
		if !genericInvokeDecimalPattern.MatchString(text) {
			return nil, fmt.Errorf("expected decimal number")
		}
		n, err := strconv.ParseFloat(text, target.Bits())
		if err != nil {
			return nil, err
		}
		// Only integer literals require an exact round trip.
		if !strings.ContainsAny(text, ".eE") {
			exact, ok := new(big.Rat).SetString(text)
			if !ok || exact.Cmp(new(big.Rat).SetFloat64(n)) != 0 {
				return nil, fmt.Errorf("value loses precision as %s", typ)
			}
		}
		out.SetFloat(n)
	default:
		return nil, fmt.Errorf("incorrect scalar type")
	}
	return out.Interface(), nil
}

// Container item types normally come from metadata. Go also embeds them in the type name.
func containerTypes(typ string, items []string) (key, elem string) {
	switch {
	case strings.HasPrefix(typ, "["):
		_, elem, _ = strings.Cut(typ, "]")
		return "", elem
	case strings.HasSuffix(typ, "[]"):
		return "", typ[:len(typ)-2]
	case strings.HasPrefix(typ, "map["):
		key, elem, _ = strings.Cut(typ[4:], "]")
		return key, elem
	case len(items) == 2:
		return items[0], items[1]
	case len(items) == 1:
		return "", items[0]
	}
	switch typ {
	case "java.util.Map", "java.util.HashMap", "java.util.LinkedHashMap", "java.util.TreeMap":
		return "string", "any"
	case "java.util.List", "java.util.Collection", "java.util.ArrayList", "java.util.Set", "java.util.HashSet":
		return "", "any"
	}
	return "", ""
}

func (d *argumentDecoder) decode(path, typ string, value any) (any, error) {
	typ = strings.TrimSpace(typ)
	if isJavaChar(typ) {
		if value == nil && typ != "char" {
			return nil, nil
		}
		switch v := value.(type) {
		case string:
			if r := []rune(v); len(r) == 1 && r[0] <= math.MaxUint16 {
				return v, nil
			}
		case json.Number:
			if n, err := parseInt64Text(v.String()); err == nil && n >= 0 && n <= math.MaxUint16 && (n < 0xd800 || n > 0xdfff) {
				return string(rune(n)), nil
			}
		}
		return nil, argumentError(path, typ, value, "expected one UTF-16 character")
	}
	if target := d.scalarType(typ); target != nil {
		if value == nil && typ != "" && (strings.HasPrefix(typ, "java.lang.") || typ[0] >= 'A' && typ[0] <= 'Z') {
			return nil, nil
		}
		v, err := d.decodeScalar(typ, target, value)
		if err != nil {
			return nil, argumentError(path, typ, value, err.Error())
		}
		return v, nil
	}
	if value == nil {
		return nil, nil
	}
	def, declared := d.types[typ]
	if inner, ok := strings.CutPrefix(typ, "*"); ok && len(def.Properties)+len(def.Items)+len(def.Enums) == 0 {
		return d.decode(path, inner, value)
	}
	if typ == "java.math.BigInteger" {
		switch value.(type) {
		case string, json.Number:
		default:
			return nil, argumentError(path, typ, value, "expected decimal integer")
		}
		v := new(javabig.Integer)
		if err := v.FromString(fmt.Sprint(value)); err != nil {
			return nil, argumentError(path, typ, value, err.Error())
		}
		return v, nil
	}
	if len(def.Enums) > 0 {
		if s, ok := value.(string); ok && slices.Contains(def.Enums, s) {
			return s, nil
		}
		return nil, argumentError(path, typ, value, "allowed values: "+strings.Join(def.Enums, ", "))
	}
	keyType, elem := containerTypes(typ, def.Items)
	switch typ {
	case "any", "interface{}", "interface {}", "java.lang.Object", "Object":
		switch v := value.(type) {
		case map[string]any:
			keyType, elem = "string", "any"
		case []any:
			elem = "any"
		case json.Number:
			// Only a proven fraction may fall back to float64, never an overflowing integer.
			n, err := parseInt64Text(v.String())
			if err == nil {
				return n, nil
			}
			if errors.Is(err, errFractionalValue) {
				if n, err := v.Float64(); err == nil {
					return n, nil
				}
			}
			return nil, argumentError(path, typ, value, "numeric type metadata required")
		default:
			return v, nil
		}
	}
	if elem != "" && keyType == "" {
		return d.decodeArray(path, typ, elem, value)
	}
	if !declared && elem == "" {
		if typ == "java.math.BigDecimal" {
			switch value.(type) {
			case string, json.Number:
				return fmt.Sprint(value), nil
			}
			return nil, argumentError(path, typ, value, "expected decimal number")
		}
		// Providers may publish only part of the type catalog.
		return d.decode(path, "any", value)
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, argumentError(path, typ, value, "object required")
	}
	if elem != "" {
		return d.decodeMap(path, keyType, elem, fields)
	}
	for _, name := range slices.Sorted(maps.Keys(def.Properties)) {
		fieldType := def.Properties[name]
		if _, found := fields[name]; found {
			continue
		}
		switch fieldType {
		case "boolean", "byte", "char", "short", "int", "long", "float", "double":
			return nil, argumentTypeError(path+"."+name, fieldType, "missing", "required field")
		}
	}
	for name, v := range fields {
		fieldPath := path + "." + name
		fieldType, known := def.Properties[name]
		if !known {
			fieldType = "any"
		}
		item, err := d.decode(fieldPath, fieldType, v)
		if err != nil {
			return nil, err
		}
		fields[name] = item
	}
	return fields, nil
}

func (d *argumentDecoder) decodeArray(path, typ, elem string, value any) (any, error) {
	values, ok := value.([]any)
	if !ok {
		return nil, argumentError(path, typ, value, "array required")
	}
	if strings.HasPrefix(typ, "[") && !strings.HasPrefix(typ, "[]") {
		length, _, _ := strings.Cut(typ[1:], "]")
		n, err := strconv.Atoi(length)
		if err != nil || n != len(values) {
			return nil, argumentError(path, typ, value, fmt.Sprintf("got %d elements", len(values)))
		}
	}
	for i, v := range values {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		item, err := d.decode(itemPath, elem, v)
		if isJavaChar(elem) && item == nil && err == nil {
			err = argumentError(itemPath, elem, v, "null character")
		}
		if err != nil {
			return nil, fmt.Errorf("invalid array element at index %d: %w", i, err)
		}
		values[i] = item
	}
	// Keep primitive arrays typed on the wire. Boxed arrays may contain nulls.
	if t := d.scalarType(elem); t != nil && !slices.ContainsFunc(values, func(v any) bool { return v == nil }) {
		// Hessian2 maps []uint32 to a signed 32-bit array.
		if t.Kind() == reflect.Uint32 {
			d.needsHessianCheck = true
			if d.hessian2 {
				t = reflect.TypeFor[int64]()
			}
		}
		array := reflect.MakeSlice(reflect.SliceOf(t), len(values), len(values))
		for i, item := range values {
			array.Index(i).Set(reflect.ValueOf(item).Convert(t))
		}
		return array.Interface(), nil
	}
	return values, nil
}

func (d *argumentDecoder) decodeMap(path, keyType, elem string, fields map[string]any) (any, error) {
	keysAreStrings := d.scalarType(keyType) == reflect.TypeFor[string]()
	var typed map[any]any
	if !keysAreStrings {
		typed = make(map[any]any, len(fields))
	}
	for key, v := range fields {
		fieldPath := fmt.Sprintf("%s[%q]", path, key)
		item, err := d.decode(fieldPath, elem, v)
		if err != nil {
			return nil, err
		}
		if keysAreStrings {
			fields[key] = item
			continue
		}
		var rawKey any = key
		if d.scalarType(keyType) == reflect.TypeFor[bool]() && (key == "true" || key == "false") {
			rawKey = key == "true"
		}
		k, err := d.decode(fieldPath, keyType, rawKey)
		if err != nil {
			return nil, err
		}
		if k == nil || !reflect.TypeOf(k).Comparable() {
			return nil, argumentError(fieldPath, keyType, key, "invalid map key")
		}
		if _, exists := typed[k]; exists {
			return nil, argumentError(fieldPath, keyType, key, "duplicate converted map key")
		}
		typed[k] = item
	}
	if keysAreStrings {
		return fields, nil
	}
	return typed, nil
}

func isJavaChar(typ string) bool {
	return typ == "char" || typ == "Character" || typ == "java.lang.Character"
}
