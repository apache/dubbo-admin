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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNormalizeHessianResults(t *testing.T) {
	type response struct {
		Orders []any     `json:"orders"`
		Hidden string    `json:"-"`
		When   time.Time `json:"when"`
	}
	value := response{
		Orders: []any{map[any]any{"id": int64(9223372036854775805), "items": []any{map[any]any{"label": "a"}}}},
		Hidden: "internal",
		When:   time.Unix(0, 0).UTC(),
	}
	result, err := NormalizeResult(&value)
	require.NoError(t, err)
	data, err := json.Marshal(result)
	require.NoError(t, err)
	require.Equal(t, `{"orders":[{"id":9223372036854775805,"items":[{"label":"a"}]}],"when":"1970-01-01T00:00:00Z"}`, string(data))
}

func TestNormalizeResultRejectsAmbiguousOrCyclicMaps(t *testing.T) {
	_, err := NormalizeResult(map[any]any{"1": true, 1: false})
	require.ErrorContains(t, err, "same JSON field")
	cycle := map[any]any{}
	cycle["self"] = cycle
	_, err = NormalizeResult(cycle)
	require.ErrorContains(t, err, "cyclic")
}
