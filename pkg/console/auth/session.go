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
	"crypto/sha256"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/gorilla/securecookie"
	"gorm.io/gorm"

	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
)

const (
	sessionName   = "session"
	referenceName = "oauth_transaction"
)

type AuthRuntime struct {
	Transactions OAuthTransactionStore
	sessions     ServerSessionStore
	codec        *securecookie.SecureCookie
	options      http.Cookie
}

func NewMemoryRuntime(cfg *configauth.Config) *AuthRuntime {
	return newRuntime(cfg, newOAuthTransactionStore(oauthTransactionTTL, oauthTransactionCapacity),
		&memorySessions{newMemoryStore[[]byte](time.Duration(cfg.ExpirationTime)*time.Second, 10000)})
}

func NewDatabaseRuntime(ctx context.Context, cfg *configauth.Config, db *gorm.DB) (*AuthRuntime, error) {
	if db == nil {
		return nil, ErrStorage
	}
	tx, sessions, err := newDBStores(ctx, db, cfg.SessionSecret, time.Duration(cfg.ExpirationTime)*time.Second)
	if err != nil {
		return nil, err
	}
	return newRuntime(cfg, tx, sessions), nil
}

func CookieOptions(cfg *configauth.Config) http.Cookie {
	return http.Cookie{Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: cfg.SessionCookieSecure, MaxAge: cfg.ExpirationTime}
}

func newRuntime(cfg *configauth.Config, tx OAuthTransactionStore, sessions ServerSessionStore) *AuthRuntime {
	// Use the store's absolute deadline. A replica's local clock cannot extend a session.
	codec := securecookie.New([]byte(cfg.SessionSecret), nil).SetSerializer(securecookie.JSONEncoder{}).MaxAge(0)
	return &AuthRuntime{tx, sessions, codec, CookieOptions(cfg)}
}

func (a *AuthRuntime) set(w http.ResponseWriter, name, value string, age int) {
	cookie := a.options
	cookie.Name, cookie.Value, cookie.MaxAge = name, value, age
	http.SetCookie(w, &cookie)
}

func (a *AuthRuntime) read(r *http.Request, name string, dst any) bool {
	cookies := r.CookiesNamed(name)
	return len(cookies) == 1 && a.codec.Decode("v1/"+name, cookies[0].Value, dst) == nil
}

func (a *AuthRuntime) lookup(r *http.Request) (Principal, string, error) {
	var id string
	if !a.read(r, sessionName, &id) || len(id) != 43 {
		return Principal{}, "", ErrNoPrincipal
	}
	p, err := a.sessions.Get(r.Context(), id)
	if err != nil {
		return Principal{}, "", err
	}
	return p, id, nil
}

func (a *AuthRuntime) CurrentID(r *http.Request) (string, error) {
	_, id, err := a.lookup(r)
	if errors.Is(err, ErrNoPrincipal) {
		return "", nil
	}
	return id, err
}

func (a *AuthRuntime) Issue(w http.ResponseWriter, r *http.Request, previous string, p Principal) error {
	id, err := randomBase64URL(32)
	if err != nil {
		return ErrStorage
	}
	value, err := a.codec.Encode("v1/"+sessionName, id)
	if err != nil {
		return ErrStorage
	}
	if err = a.sessions.Replace(r.Context(), previous, id, p); err != nil {
		return err
	}
	a.set(w, sessionName, value, a.options.MaxAge)
	a.set(w, referenceName, "", -1)
	return nil
}

func (a *AuthRuntime) Logout(w http.ResponseWriter, r *http.Request) error {
	var id string
	if !a.read(r, sessionName, &id) {
		return ErrNoPrincipal
	}
	if err := a.sessions.Revoke(r.Context(), id); err != nil {
		return err
	}
	a.set(w, sessionName, "", -1)
	a.set(w, referenceName, "", -1)
	return nil
}

// The signed reference binds the callback to the initiating browser and,
// for reauthentication, to the session that must still exist at commit.
type reference struct {
	Provider, State string
	Parent          [32]byte
}

func (a *AuthRuntime) SetReference(w http.ResponseWriter, t OAuthTransaction, parent string) error {
	ref := reference{t.ProviderID, t.State, sha256.Sum256([]byte(parent))}
	value, err := a.codec.Encode("v1/"+referenceName, ref)
	if err != nil {
		return ErrStorage
	}
	a.set(w, referenceName, value, int(oauthTransactionTTL/time.Second))
	return nil
}

func (a *AuthRuntime) Reference(r *http.Request) (OAuthTransaction, string, error) {
	var ref reference
	if !a.read(r, referenceName, &ref) {
		return OAuthTransaction{}, "", ErrTransactionGone
	}
	id, err := a.CurrentID(r)
	if err != nil {
		return OAuthTransaction{}, "", err
	}
	if ref.Parent != sha256.Sum256([]byte(id)) {
		return OAuthTransaction{}, "", ErrTransactionGone
	}
	return OAuthTransaction{State: ref.State, ProviderID: ref.Provider}, id, nil
}

func (a *AuthRuntime) StartCleanup(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTicker(time.Minute + rand.N(15*time.Second))
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				round, stop := context.WithTimeout(ctx, 10*time.Second)
				a.cleanup(round)
				stop()
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (a *AuthRuntime) cleanup(ctx context.Context) {
	const batch = 500
	for _, remove := range []func(context.Context, int) (int64, error){a.Transactions.DeleteExpired, a.sessions.DeleteExpired} {
		for range 10 {
			n, err := remove(ctx, batch)
			if err != nil {
				slog.Warn("Failed to clean expired authentication records")
				break
			}
			if n < batch {
				break
			}
		}
	}
}
