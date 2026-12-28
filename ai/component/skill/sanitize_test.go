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

package skill

import (
	"net"
	"testing"
)

// hasContentKind reports whether kinds contains the given finding.
func hasContentKind(kinds []string, kind string) bool {
	for _, candidate := range kinds {
		if candidate == kind {
			return true
		}
	}
	return false
}

func TestValidateSkillContentIgnoresPlaceholders(t *testing.T) {
	tests := []string{
		"password: <redacted>",
		"password: ${DB_PASSWORD}",
		"password: $DB_PASSWORD",
		"password: {{ password }}",
		"password: xxx",
		"password: ***",
		"password: REDACTED",
		"password: changeme",
		"password: YOUR_PASSWORD",
		"Authorization: Bearer <token>",
		"Authorization: Bearer {{ token }}",
		"Open https://user:<password>@example.com/api and retry.",
		"Open https://user:${PASSWORD}@example.com/api and retry.",
	}
	for _, text := range tests {
		if kinds := ValidateSkillContent(text, ContentPolicy{}); len(kinds) > 0 {
			t.Errorf("ValidateSkillContent(%q) = %v, want no findings", text, kinds)
		}
	}
}

func TestValidateSkillContentIgnoresProseValues(t *testing.T) {
	tests := []string{
		"password: 必须通过密钥管理系统注入",
		"token: 由平台在启动时注入",
	}
	for _, text := range tests {
		if kinds := ValidateSkillContent(text, ContentPolicy{}); len(kinds) > 0 {
			t.Errorf("ValidateSkillContent(%q) = %v, want no findings", text, kinds)
		}
	}
}

func TestValidateSkillContentAllowsConfiguredPrivateNetworks(t *testing.T) {
	_, network, err := net.ParseCIDR("10.96.0.0/12")
	if err != nil {
		t.Fatalf("parse the test CIDR: %v", err)
	}
	policy := ContentPolicy{AllowedPrivateCIDRs: []*net.IPNet{network}}

	if kinds := ValidateSkillContent("kube-dns listens on 10.96.0.10", policy); len(kinds) > 0 {
		t.Errorf("ValidateSkillContent() = %v, want the allowed network exempt", kinds)
	}
	if kinds := ValidateSkillContent("kube-dns listens on 10.96.0.10", ContentPolicy{}); !hasContentKind(kinds, "private address") {
		t.Errorf("ValidateSkillContent() = %v, want a private address finding without the allowlist", kinds)
	}
	if kinds := ValidateSkillContent("another pod at 10.1.2.3", policy); !hasContentKind(kinds, "private address") {
		t.Errorf("ValidateSkillContent() = %v, want an address outside the allowlist reported", kinds)
	}
}

func TestValidateSkillContentStillReportsRealSecrets(t *testing.T) {
	tests := []struct {
		name string
		text string
		kind string
	}{
		{
			name: "password",
			text: "Set password: hunter2 before retrying.",
			kind: "credential assignment",
		},
		{
			name: "bearer token",
			text: "Authorization: Bearer abcdef123456",
			kind: "credential assignment",
		},
		{
			name: "url credential",
			text: "Open https://admin:hunter2@example.com/api and retry.",
			kind: "url credential",
		},
		{
			name: "private key",
			text: "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----",
			kind: "private key",
		},
		{
			name: "private address",
			text: "Connect to 10.1.2.3 and retry.",
			kind: "private address",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kinds := ValidateSkillContent(tt.text, ContentPolicy{})
			if !hasContentKind(kinds, tt.kind) {
				t.Fatalf("ValidateSkillContent() = %v, want %q", kinds, tt.kind)
			}
		})
	}
}
