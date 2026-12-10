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
	"reflect"
	"time"

	"github.com/apache/dubbo-go-hessian2/java_sql_time"
	big "github.com/dubbogo/gost/math/big"
)

// genericInvokeResultKind describes the SDK result before JSON normalization.
// Metadata alone does not prove that a generic map was realized as a typed value.
func genericInvokeResultKind(value any) string {
	typ := reflect.TypeOf(value)
	if typ == nil {
		return "generic"
	}
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array {
		typ = typ.Elem()
	}
	// Hessian scalar wrappers are not realized business objects.
	switch typ {
	case reflect.TypeFor[time.Time](), reflect.TypeFor[java_sql_time.Time](),
		reflect.TypeFor[big.Integer](), reflect.TypeFor[big.Decimal]():
		return "generic"
	}
	if typ.Kind() == reflect.Struct {
		return "typed"
	}
	return "generic"
}
