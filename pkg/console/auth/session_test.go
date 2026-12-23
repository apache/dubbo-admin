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

package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/securecookie"

	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
)

func TestSessionRotationAndRevocation(t *testing.T) {
	cfg := &configauth.Config{SessionSecret: "only-for-testing-a-shared-session-secret", ExpirationTime: 60}
	a := NewMemoryRuntime(cfg)
	req := httptest.NewRequest("GET", "/", nil)
	issue := func(old string) *http.Request {
		w := httptest.NewRecorder()
		if err := a.Issue(w, req, old, LocalPrincipal("admin")); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(w.Result().Cookies()[0])
		return r
	}
	first := issue("")
	p, id, err := a.lookup(first)
	if err != nil || p.Subject != "local:admin" || p.Groups == nil || p.Roles == nil {
		t.Fatal("missing principal")
	}
	w := httptest.NewRecorder()
	if err = a.SetReference(w, OAuthTransaction{State: "abc", ProviderID: "github", CodeVerifier: "secret"}, id); err != nil {
		t.Fatal(err)
	}
	first.AddCookie(w.Result().Cookies()[0])
	ref, parent, err := a.Reference(first)
	if err != nil || ref.State != "abc" || ref.CodeVerifier != "" || parent != id {
		t.Fatal("invalid reference")
	}
	second := issue(id)
	if _, _, err = a.lookup(first); !errors.Is(err, ErrNoPrincipal) {
		t.Fatal("old session survived")
	}
	if _, _, err = a.Reference(first); err == nil {
		t.Fatal("old reference survived")
	}
	if err = a.Issue(httptest.NewRecorder(), first, id, p); !errors.Is(err, ErrNoPrincipal) {
		t.Fatal("revived session")
	}
	if err = a.Logout(httptest.NewRecorder(), second); err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.lookup(second); !errors.Is(err, ErrNoPrincipal) {
		t.Fatal("revoked session accepted")
	}
	for _, key := range []string{"user", "principal"} {
		v, e := securecookie.New([]byte(cfg.SessionSecret), nil).Encode("session", map[any]any{key: "admin"})
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: "session", Value: v})
		if _, _, err = a.lookup(r); !errors.Is(err, ErrNoPrincipal) {
			t.Fatal("legacy cookie accepted")
		}
	}
}

func TestMemoryLifetimeAndCapacity(t *testing.T) {
	ctx := context.Background()
	s := &memorySessions{newMemoryStore[[]byte](time.Minute, 2)}
	now := time.Now()
	s.now = func() time.Time { return now }
	p := LocalPrincipal("test")
	p.Groups = []string{"group"}
	for _, id := range []string{"one", "two"} {
		if err := s.Replace(ctx, "", id, p); err != nil {
			t.Fatal(err)
		}
	}
	p.Groups[0] = "modified"
	if v, err := s.Get(ctx, "one"); err != nil || v.Groups[0] != "group" {
		t.Fatal("mutable session")
	}
	if !errors.Is(s.Replace(ctx, "", "three", p), ErrSessionFull) {
		t.Fatal("missing bound")
	}
	now = now.Add(time.Minute)
	if _, err := s.Get(ctx, "one"); !errors.Is(err, ErrNoPrincipal) {
		t.Fatal("expired session")
	}
	if n, err := s.DeleteExpired(ctx, 1); n != 1 || err != nil || len(s.items) != 1 {
		t.Fatal("invalid batch")
	}
}
