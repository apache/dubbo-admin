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
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	configauth "github.com/apache/dubbo-admin/pkg/config/console/auth"
)

var (
	ErrProviderNotFound     = errors.New("authentication provider not found")
	ErrProviderMismatch     = errors.New("OAuth callback provider does not match transaction")
	ErrStateMismatch        = errors.New("OAuth callback state does not match transaction")
	ErrTransactionGone      = errors.New("OAuth transaction is missing, expired, or already consumed")
	ErrTransactionStoreFull = errors.New("OAuth transaction store is full")
)

const (
	oauthTransactionTTL      = 10 * time.Minute
	oauthTransactionCapacity = 10_000
)

// Service coordinates provider registration and the shared OAuth callback flow.
type Service struct {
	providers    map[string]Provider
	public       []PublicProvider
	transactions OAuthTransactionStore
}

func NewService(ctx context.Context, configs map[string]configauth.ProviderConfig, client *http.Client) (*Service, error) {
	return NewServiceWithTransactionStore(ctx, configs, client, newOAuthTransactionStore(oauthTransactionTTL, oauthTransactionCapacity))
}

func NewServiceWithTransactionStore(ctx context.Context, configs map[string]configauth.ProviderConfig, client *http.Client, transactions OAuthTransactionStore) (*Service, error) {
	ids := make([]string, 0, len(configs))
	for id := range configs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	providers := make([]Provider, 0, len(ids))
	for _, id := range ids {
		cfg := configs[id]
		switch cfg.Type {
		case configauth.ProviderTypeGitHub:
			providers = append(providers, NewGitHubProvider(id, cfg))
		case configauth.ProviderTypeOIDC:
			provider, err := NewOIDCProvider(ctx, id, cfg, client)
			if err != nil {
				return nil, err
			}
			providers = append(providers, provider)
		default:
			return nil, fmt.Errorf("unsupported authentication provider type %q", cfg.Type)
		}
	}
	return newServiceWithStore(providers, transactions)
}

func newService(providers []Provider) (*Service, error) {
	return newServiceWithStore(providers, newOAuthTransactionStore(oauthTransactionTTL, oauthTransactionCapacity))
}

func newServiceWithStore(providers []Provider, transactions OAuthTransactionStore) (*Service, error) {
	service := &Service{
		providers:    make(map[string]Provider, len(providers)),
		transactions: transactions,
	}
	for _, provider := range providers {
		if provider == nil || provider.ID() == "" {
			return nil, errors.New("authentication provider must have an ID")
		}
		if _, exists := service.providers[provider.ID()]; exists {
			return nil, fmt.Errorf("duplicate authentication provider %q", provider.ID())
		}
		service.providers[provider.ID()] = provider
		service.public = append(service.public, PublicProvider{
			ID: provider.ID(), DisplayName: provider.DisplayName(), IconURL: provider.IconURL(),
		})
	}
	sort.Slice(service.public, func(i, j int) bool { return service.public[i].ID < service.public[j].ID })
	return service, nil
}

func NewServiceFromProviders(providers ...Provider) (*Service, error) {
	return newService(providers)
}

func (s *Service) PublicProviders() []PublicProvider {
	return append([]PublicProvider{}, s.public...)
}

func (s *Service) Begin(providerID string) (OAuthTransaction, string, error) {
	return s.BeginContext(context.Background(), providerID)
}

func (s *Service) BeginContext(ctx context.Context, providerID string) (OAuthTransaction, string, error) {
	provider, ok := s.providers[providerID]
	if !ok {
		return OAuthTransaction{}, "", ErrProviderNotFound
	}
	state, err := randomBase64URL(32)
	if err != nil {
		return OAuthTransaction{}, "", fmt.Errorf("generate OAuth state: %w", err)
	}
	verifier, err := randomBase64URL(32)
	if err != nil {
		return OAuthTransaction{}, "", fmt.Errorf("generate PKCE verifier: %w", err)
	}
	transaction := OAuthTransaction{ProviderID: providerID, State: state, CodeVerifier: verifier}
	if provider.NeedsNonce() {
		transaction.Nonce, err = randomBase64URL(32)
		if err != nil {
			return OAuthTransaction{}, "", fmt.Errorf("generate OIDC nonce: %w", err)
		}
	}
	if err := s.transactions.Put(ctx, transaction); err != nil {
		return OAuthTransaction{}, "", err
	}
	return transaction, provider.AuthorizationURL(transaction), nil
}

func (s *Service) Complete(ctx context.Context, providerID, state, code string, transaction OAuthTransaction) (Principal, error) {
	if providerID != transaction.ProviderID {
		return Principal{}, ErrProviderMismatch
	}
	if subtle.ConstantTimeCompare([]byte(state), []byte(transaction.State)) != 1 {
		return Principal{}, ErrStateMismatch
	}
	provider, ok := s.providers[providerID]
	if !ok {
		return Principal{}, ErrProviderNotFound
	}
	if code == "" {
		return Principal{}, errors.New("OAuth callback code is missing")
	}
	storedTransaction, err := s.transactions.Consume(ctx, providerID, state)
	if err != nil {
		return Principal{}, err
	}
	return provider.Authenticate(ctx, code, storedTransaction.CodeVerifier, storedTransaction.Nonce)
}

func (s *Service) PostLoginRedirectURL(providerID string) (string, error) {
	provider, ok := s.providers[providerID]
	if !ok {
		return "", ErrProviderNotFound
	}
	return provider.PostLoginRedirectURL(), nil
}

func PKCEChallenge(verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func randomBase64URL(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
