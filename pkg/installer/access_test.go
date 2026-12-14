/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package installer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/config/app"
)

func TestExternalConsoleRoles(t *testing.T) {
	ctx := context.Background()
	m, o, _ := newManager(t)
	o.AccessSecret = "review-access"
	if _, err := m.credentials(ctx, o); err == nil {
		t.Fatal("missing Secret accepted")
	}
	access := `providers:
  corp:
    type: oidc
    issuer: https://auth.example.org
    clientId: console
    clientSecret: test-identity-private
    redirectUrl: https://admin.example.org/api/v1/auth/providers/corp/callback
    postLoginRedirectUrl: https://admin.example.org/admin/
targets:
  local:
    readers: ["local:admin"]
    publishers: ["corp:owner"]
    rollbackers: ["corp:owner"]
    approvers: ["corp:reviewer"]
`
	id := resourceID{"v1", "Secret", o.Namespace, o.AccessSecret}
	sec := id.object()
	sec.Object["data"] = map[string]any{"access.yaml": base64.StdEncoding.EncodeToString([]byte(access))}
	if _, err := m.api(id).Create(ctx, sec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	s, err := m.credentials(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	all, err := Render(ctx, o, s)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = renderRedacted(&out, all); err != nil {
		t.Fatal(err)
	}
	state, _ := json.Marshal(stored(o))
	for _, sensitive := range []string{"test-identity-private", "corp:owner"} {
		if strings.Contains(out.String(), sensitive) || strings.Contains(string(state), sensitive) {
			t.Fatal("sensitive access configuration leaked")
		}
	}
	for _, obj := range all {
		if obj.GetName() != "dubbo-admin-config" {
			continue
		}
		raw, _, _ := unstructured.NestedString(obj.Object, "data", "dubbo-admin.yaml")
		data, err := base64.StdEncoding.DecodeString(raw)
		cfg := app.DefaultAdminConfig()
		if err != nil || yaml.UnmarshalStrict(data, &cfg) != nil || cfg.Validate() != nil {
			t.Fatal("invalid rendered configuration")
		}
		target := cfg.Platform[0]
		if !target.CanApprove("corp:reviewer") || !target.Allows("corp:owner", true) || target.Allows("local:admin", true) || cfg.Console.Auth.Providers["corp"].ClientSecret != "test-identity-private" {
			t.Fatal("roles changed in template")
		}
		return
	}
	t.Fatal("missing admin configuration")
}
