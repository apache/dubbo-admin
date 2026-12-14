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
	"os"
	"path/filepath"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestHistoryRecovery(t *testing.T) {
	m, o, _ := newManager(t)
	ctx := context.Background()
	if err := m.install(ctx, "install", o, nil); err != nil {
		t.Fatal(err)
	}
	prior, err := m.read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sites := []sitePlan{{manager: m, prior: prior}}
	service := resourceID{"v1", "Service", o.Apps, "inventory"}
	svc := service.object()
	tags := historyLabels(o)
	tags["dubbo.apache.org/service"] = service.Name
	svc.SetLabels(tags)
	svc, err = m.api(service).Create(ctx, svc, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	policy := resourceID{historyAPI, "DubboPolicy", o.Apps, service.Name}
	obj := policy.object()
	obj.SetLabels(tags)
	obj.Object["spec"] = map[string]any{"serviceUid": string(svc.GetUID()), "history": []any{}, "current": map[string]any{"number": int64(1), "reason": "canary"}}
	obj.Object["status"] = map[string]any{"detail": "sensitive-ephemeral-data"}
	if _, err = m.api(policy).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	f := flags{snapshot: filepath.Join(t.TempDir(), "intent.json")}
	if err = f.histories(ctx, "upgrade", sites); err != nil {
		t.Fatal(err)
	}
	if err = f.histories(ctx, "backup", sites); err == nil {
		t.Fatal("overwrote backup")
	}
	data, err := os.ReadFile(f.snapshot)
	if err != nil || bytes.Contains(data, []byte("sensitive")) || !bytes.Contains(data, []byte("canary")) {
		t.Fatal("missing intent or leaking runtime details", err)
	}
	info, err := os.Stat(f.snapshot)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("unsafe permissions")
	}
	if err = m.api(policy).Delete(ctx, policy.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, sites); err == nil {
		t.Fatal("missing confirmation")
	}
	f.yes = true
	if err = f.restore(ctx, sites); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, sites); err != nil {
		t.Fatal("restore not idempotent", err)
	}
	live, err := m.get(ctx, policy)
	if err != nil || live == nil || live.Object["status"] != nil {
		t.Fatal("missing or stale restoration", err)
	}
	live.Object["spec"].(map[string]any)["history"] = []any{map[string]any{"number": int64(1)}}
	if _, err = m.api(policy).Update(ctx, live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, sites); err == nil {
		t.Fatal("replaced live history")
	}
	if err = m.uninstall(ctx, prior); err != nil {
		t.Fatal(err)
	}
	svc, err = m.get(ctx, service)
	if err != nil || svc == nil {
		t.Fatal("orphaned policy or binding", err)
	}
	if err = m.api(policy).Delete(ctx, policy.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	svc.SetUID(types.UID("new-service"))
	if _, err = m.api(service).Update(ctx, svc, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, sites); err == nil {
		t.Fatal("old policy assigned to new owner")
	}
	if err = os.WriteFile(f.snapshot, bytes.Replace(data, []byte("canary"), []byte("change"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.restore(ctx, sites); err == nil {
		t.Fatal("ignored corrupt backup")
	}
}
