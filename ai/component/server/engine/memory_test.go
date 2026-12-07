/* Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with this
 * work for additional information regarding copyright ownership.
 * The ASF licenses this file under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with it.
 * You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0
 * Unless required by law or agreed in writing, software is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND.
 */
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dubbo-admin-ai/security"
	"dubbo-admin-ai/store"
	memorystore "dubbo-admin-ai/store/memory"
	"dubbo-admin-ai/testutils"
)

func TestMemoryAPIAndChatMatching(t *testing.T) {
	a := testutils.TestAccess()
	backend := memorystore.NewMemoryStore()
	capture := &captureAgent{}
	auth, err := security.NewStaticAuthenticator(a.Subject)
	if err != nil {
		t.Fatal(err)
	}
	router, err := NewRouter(capture, backend, backend, auth)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = router.Close() })
	router.SetMatchContextValidator(ProjectCatalog{{ID: "project-a", TenantID: a.Subject.TenantID, OwnerIDs: []string{a.Subject.UserID}}})
	request := func(method, path, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/ai"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		router.GetEngine().ServeHTTP(w, r)
		return w
	}
	for _, body := range []string{`{"scope_type":"resource"}`, `{"generation":1,"state_version":1,"scope_type":"user","memory_type":"preference","fact_key":"response.language","value":"Chinese","owner_id":"other"}`, `{"generation":1,"state_version":1,"scope_type":"user","memory_type":"task_context","fact_key":"project.background","value":"context","applicability":{"projectRef":"missing"}}`} {
		w := request("POST", "/memories", body, "")
		if w.Code < 400 || w.Code >= 500 {
			t.Fatal("invalid Memory accepted", w.Code, w.Body.String())
		}
	}
	created := request("POST", "/memories", `{"generation":1,"state_version":1,"scope_type":"user","memory_type":"task_context","fact_key":"project.background","value":"stable project background","applicability":{"projectRef":" project-a "}}`, "")
	if created.Code != http.StatusOK {
		t.Fatal(created.Code, created.Body.String())
	}
	var result struct {
		Data store.ExplicitMemory `json:"data"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Data.Applicability.ProjectRef != "project-a" {
		t.Fatal("not normalized", result)
	}
	listed := request("GET", "/memories?limit=1", "", "")
	if listed.Code != 200 || !strings.Contains(listed.Body.String(), result.Data.ID) {
		t.Fatal(listed.Code, listed.Body.String())
	}
	ctx := context.Background()
	if err := backend.Create(ctx, a, testutils.TestSession("matching", time.Now())); err != nil {
		t.Fatal(err)
	}
	chat := `{"sessionID":"matching","message":"help diagnose","matchContext":{"projectRef":" project-a ","taskType":"diagnosis"}}`
	w := request("POST", "/chat/stream", chat, "match-key")
	if w.Code != 200 || capture.input == nil || capture.input.MatchContext.ProjectRef != "project-a" || capture.input.MatchContext.TaskType != "diagnosis" {
		t.Fatal("matching did not reach UserInput", w.Code, w.Body.String(), capture.input)
	}
	changed := request("POST", "/chat/stream", `{"sessionID":"matching","message":"help diagnose","matchContext":{"projectRef":"project-a","taskType":"inspection"}}`, "match-key")
	if changed.Code != 409 || !strings.Contains(changed.Body.String(), "IDEMPOTENCY_CONFLICT") {
		t.Fatal("matching omitted from idempotency", changed.Code, changed.Body.String())
	}
	invalidMatches := []struct {
		match  string
		status int
		code   string
	}{
		{`{"projectRef":"missing"}`, http.StatusNotFound, "RESOURCE_NOT_ACCESSIBLE"},
		{`{"taskType":"unknown"}`, http.StatusBadRequest, "MEMORY_INVALID"},
		{`{"owner_id":"someone"}`, http.StatusBadRequest, "MEMORY_INVALID"},
	}
	for i, scenario := range invalidMatches {
		sessionID := fmt.Sprintf("invalid-match-%d", i)
		if err := backend.Create(ctx, a, testutils.TestSession(sessionID, time.Now())); err != nil {
			t.Fatal(err)
		}
		w := request("POST", "/chat/stream", `{"sessionID":"`+sessionID+`","message":"hello","matchContext":`+scenario.match+`}`, sessionID)
		if w.Code != scenario.status || !strings.Contains(w.Body.String(), `"code":"`+scenario.code+`"`) {
			t.Fatalf("invalid match response = %d %s, want %d %s", w.Code, w.Body.String(), scenario.status, scenario.code)
		}
	}
	clear := request("POST", "/memories/clear", `{"generation":1,"state_version":1}`, "")
	if clear.Code != 200 {
		t.Fatal(clear.Code, clear.Body.String())
	}
	stale := request("PUT", "/memories/"+result.Data.ID, `{"generation":1,"state_version":1,"version":1,"scope_type":"user","memory_type":"preference","fact_key":"response.language","value":"English"}`, "")
	if stale.Code != 409 {
		t.Fatal("old generation update", stale.Code, stale.Body.String())
	}
	if err := backend.Create(ctx, a, testutils.TestSession("large-legacy-chat", time.Now())); err != nil {
		t.Fatal(err)
	}
	largeChat, err := json.Marshal(map[string]any{"sessionID": "large-legacy-chat", "message": strings.Repeat("diagnostic log line\n", 4096), "legacyClientField": "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	large := request("POST", "/chat/stream", string(largeChat), "large-legacy-chat")
	if large.Code != http.StatusOK {
		t.Fatal("legacy chat contract rejected large request or unknown field", large.Code, large.Body.String())
	}
	settingsResponse := request("GET", "/memory-settings", "", "")
	var settingsResult struct {
		Data store.MemorySettings `json:"data"`
	}
	if err := json.Unmarshal(settingsResponse.Body.Bytes(), &settingsResult); err != nil || settingsResponse.Code != http.StatusOK || settingsResult.Data.Generation != 2 || !settingsResult.Data.Enabled {
		t.Fatal("settings GET", settingsResponse.Code, settingsResponse.Body.String(), err)
	}
	disabled := request("PUT", "/memory-settings", `{"generation":2,"state_version":1,"enabled":false}`, "")
	if disabled.Code != http.StatusOK {
		t.Fatal("settings PUT disable", disabled.Code, disabled.Body.String())
	}
	blocked := request("POST", "/memories", `{"generation":2,"state_version":2,"scope_type":"user","memory_type":"preference","fact_key":"response.language","value":"English"}`, "")
	if blocked.Code != http.StatusConflict || !strings.Contains(blocked.Body.String(), "MEMORY_DISABLED") {
		t.Fatal("disabled write", blocked.Code, blocked.Body.String())
	}
	enabled := request("PUT", "/memory-settings", `{"generation":2,"state_version":2,"enabled":true}`, "")
	if enabled.Code != http.StatusOK {
		t.Fatal("settings PUT enable", enabled.Code, enabled.Body.String())
	}
	fresh := request("POST", "/memories", `{"generation":2,"state_version":3,"scope_type":"user","memory_type":"preference","fact_key":"response.language","value":"English"}`, "")
	if fresh.Code != http.StatusOK || json.Unmarshal(fresh.Body.Bytes(), &result) != nil {
		t.Fatal("fresh Memory", fresh.Code, fresh.Body.String())
	}
	invalidUpdate := request("PUT", "/memories/"+result.Data.ID, `{"generation":2,"state_version":3,"version":0,"scope_type":"user","memory_type":"preference","fact_key":"response.language","value":"French"}`, "")
	if invalidUpdate.Code != http.StatusBadRequest || !strings.Contains(invalidUpdate.Body.String(), "MEMORY_INVALID") {
		t.Fatal("zero-version update", invalidUpdate.Code, invalidUpdate.Body.String())
	}
	invalidDelete := request("DELETE", "/memories/"+result.Data.ID, `{"generation":2,"state_version":3}`, "")
	if invalidDelete.Code != http.StatusBadRequest || !strings.Contains(invalidDelete.Body.String(), "MEMORY_INVALID") {
		t.Fatal("missing-version delete", invalidDelete.Code, invalidDelete.Body.String())
	}
	other := a
	other.Subject.UserID = "other-user"
	otherAuth, err := security.NewStaticAuthenticator(other.Subject)
	if err != nil {
		t.Fatal(err)
	}
	otherRouter, err := NewRouter(&captureAgent{}, backend, backend, otherAuth)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = otherRouter.Close() })
	foreignBody := strings.NewReader(`{"generation":1,"state_version":1,"version":1}`)
	foreignRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/ai/memories/"+result.Data.ID, foreignBody)
	foreignRequest.Header.Set("Content-Type", "application/json")
	foreignResponse := httptest.NewRecorder()
	otherRouter.GetEngine().ServeHTTP(foreignResponse, foreignRequest)
	if foreignResponse.Code != http.StatusNotFound {
		t.Fatal("cross-user delete", foreignResponse.Code, foreignResponse.Body.String())
	}
	deleted := request("DELETE", "/memories/"+result.Data.ID, `{"generation":2,"state_version":3,"version":1}`, "")
	if deleted.Code != http.StatusOK {
		t.Fatal("DELETE Memory", deleted.Code, deleted.Body.String())
	}
}

func TestMatchHashCompatibility(t *testing.T) {
	legacy := hashChatRequest(ChatRequest{SessionID: "session", Message: "hello"})
	empty := hashChatRequest(ChatRequest{SessionID: "session", Message: "hello", MatchContext: store.MatchContext{}})
	if legacy != empty {
		t.Fatal("empty matching changed v1 hash")
	}
	a, _ := store.NormalizeMatchContext(store.MatchContext{ProjectRef: " project-a ", TaskType: "diagnosis"})
	b, _ := store.NormalizeMatchContext(store.MatchContext{ProjectRef: "project-a", TaskType: "diagnosis"})
	if hashChatRequest(ChatRequest{SessionID: "session", Message: "hello", MatchContext: a}) != hashChatRequest(ChatRequest{SessionID: "session", Message: "hello", MatchContext: b}) {
		t.Fatal("equivalent matching differs")
	}
	if legacy == hashChatRequest(ChatRequest{SessionID: "session", Message: "hello", MatchContext: a}) {
		t.Fatal("matching not hashed")
	}
}
