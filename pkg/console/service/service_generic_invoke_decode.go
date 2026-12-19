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
	"fmt"
	"strings"

	"github.com/apache/dubbo-admin/pkg/common/util/genericinvoke"
)

func decodeGenericInvokeArgs(parameterTypes []string, args []json.RawMessage) ([]any, error) {
	if len(parameterTypes) != len(args) {
		return nil, fmt.Errorf("parameter types count %d does not match args count %d", len(parameterTypes), len(args))
	}

	decodedArgs := make([]any, len(args))
	for index, arg := range args {
		decodedArg, err := genericinvoke.DecodeValue(parameterTypes[index], arg)
		if err != nil {
			expected := strings.TrimSpace(parameterTypes[index])

			fieldErr := &GenericInvokeArgumentError{
				Field:    fmt.Sprintf("args[%d]", index),
				Expected: expected,
				Actual:   genericJSONType(arg),
				Cause:    err,
				Kind:     ArgumentErrorType,
			}

			return nil, fmt.Errorf(
				"invalid argument at index %d for type %s: %w",
				index,
				expected,
				fieldErr,
			)
		}
		decodedArgs[index] = decodedArg
	}
	return decodedArgs, nil
}

func genericJSONType(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)

	if !json.Valid(raw) {
		return "invalid JSON"
	}

	switch raw[0] {
	case '"':
		return "string"
	case '{':
		return "object"
	case '[':
		return "array"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	default:
		return "number"
	}
}
