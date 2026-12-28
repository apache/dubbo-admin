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

package gormstore

import "testing"

func TestStoredAnswer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload []byte
		want    string
	}{
		{"legacy text", nil, "answer"}, {"binary", []byte("a\x00b"), "a\x00b"}, {"empty binary", []byte{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := storedAnswer("answer", tc.payload); got != tc.want {
				t.Fatalf("stored answer %q, want %q", got, tc.want)
			}
		})
	}
}
