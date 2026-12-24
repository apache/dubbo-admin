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

package audit

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

var fieldSeparators = strings.NewReplacer("_", "", "-", "", " ", "", ".", "")

func mask(v any, depth int) any {
	if depth > 8 {
		return "[TRUNCATED]"
	}
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			field := fieldSeparators.Replace(strings.ToLower(k))
			sensitive := false
			for _, key := range []string{"password", "passwd", "secret", "token", "authorization", "cookie", "sessionid", "apikey", "privatekey", "credential", "script", "attachments", "args", "rawresult"} {
				if strings.Contains(field, key) {
					sensitive = true
					break
				}
			}
			if sensitive {
				x[k] = "[REDACTED]"
			} else {
				x[k] = mask(val, depth+1)
			}
		}
	case []any:
		for i := range x {
			x[i] = mask(x[i], depth+1)
		}
	}
	return v
}

// Snapshots are JSON objects. Discard malformed or oversized input without
// retaining a prefix, which may contain a partial credential.
func snapshot(raw string, limit int) string {
	if raw == "" {
		return ""
	}
	if len(raw) > limit {
		return `{"truncated":true}`
	}
	var obj map[string]any
	if json.Unmarshal([]byte(raw), &obj) != nil || obj == nil {
		return `{"redacted":true}`
	}
	data, err := json.Marshal(mask(obj, 0))
	if err != nil || len(data) > limit {
		return `{"truncated":true}`
	}
	return string(data)
}

func bounded(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return strings.Clone(strings.ReplaceAll(s, "\x00", ""))
}

func sanitize(e *AuditEvent, limit int) {
	e.ActorName = bounded(e.ActorName, 255)
	e.ResourceName = bounded(e.ResourceName, 512)
	e.ClientIP = bounded(e.ClientIP, 45)
	e.RequestID = bounded(e.RequestID, 128)
	e.BeforeSnapshot = snapshot(e.BeforeSnapshot, limit)
	e.AfterSnapshot = snapshot(e.AfterSnapshot, limit)
	if e.Status == StatusSuccess {
		e.ErrorMessage = ""
		return
	}
	// Never expose a raw driver, registry or RPC error.
	switch e.ErrorMessage {
	case "invalid request", "resource not found", "rule write failed", "rollback failed", "invocation failed", "traffic change failed", "request aborted", "operation timed out", "access denied":
	default:
		e.ErrorMessage = "operation failed"
	}
}
