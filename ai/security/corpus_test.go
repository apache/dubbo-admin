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

package security

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dubbo-admin-ai/internal/corpus"
)

// TestCorpusTextBoundary is the shared text-rule gate. Every supported form
// must redact its declared secrets and remain idempotent; benign inputs must
// pass through byte-for-byte.
func TestCorpusTextBoundary(t *testing.T) {
	set := corpus.MustLoad()
	for _, entry := range set.Sensitive {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			result := DefaultSanitizer().SanitizeText(entry.Input)
			if len(result.Findings) == 0 {
				t.Fatalf("sensitive corpus entry reported no findings: %q", entry.Input)
			}
			assertNoCorpusSecrets(t, result.Value, entry.Secrets)
			again := DefaultSanitizer().SanitizeText(result.Value)
			if again.Value != result.Value {
				t.Fatalf("SanitizeText is not idempotent: %q -> %q", result.Value, again.Value)
			}
		})
	}
	for _, entry := range set.Benign {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			result := DefaultSanitizer().SanitizeText(entry.Input)
			if result.Value != entry.Input || len(result.Findings) != 0 {
				t.Fatalf("benign corpus entry was modified: value=%q findings=%#v", result.Value, result.Findings)
			}
		})
	}
}

func TestCorpusRedactingHandler(t *testing.T) {
	set := corpus.MustLoad()
	for _, entry := range set.Sensitive {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			var output bytes.Buffer
			logger := slog.New(NewRedactingHandler(slog.NewTextHandler(&output, nil)))
			logger.Info("corpus", "body", entry.Input)
			assertNoCorpusSecrets(t, output.String(), entry.Secrets)
		})
	}
}

func TestCorpusDerivedIndexPolicy(t *testing.T) {
	set := corpus.MustLoad()
	for _, entry := range set.Sensitive {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			_, findings, err := NewKnowledgeIndexPolicy().Prepare(entry.Input, nil)
			if !errors.Is(err, ErrSensitiveDerivedData) || len(findings) == 0 {
				t.Fatalf("sensitive corpus entry was accepted: err=%v findings=%#v", err, findings)
			}
		})
	}
	for _, entry := range set.Benign {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			_, findings, err := NewKnowledgeIndexPolicy().Prepare(entry.Input, nil)
			if err != nil || len(findings) != 0 {
				t.Fatalf("benign corpus entry was rejected: err=%v findings=%#v", err, findings)
			}
		})
	}
}

func TestCorpusStructuredBoundaries(t *testing.T) {
	set := corpus.MustLoad()
	for _, entry := range set.Sensitive {
		entry := entry
		switch entry.EffectiveKind() {
		case "json":
			t.Run(entry.Name+"/json-part", func(t *testing.T) {
				result := DefaultSanitizer().SanitizeJSONPart(entry.Input)
				assertNoCorpusSecrets(t, result.Value, entry.Secrets)
				if !json.Valid([]byte(result.Value)) {
					t.Fatalf("SanitizeJSONPart produced invalid JSON: %q", result.Value)
				}
			})
		case "url":
			t.Run(entry.Name+"/url", func(t *testing.T) {
				parsed, err := url.Parse(entry.Input)
				if err != nil {
					t.Fatalf("parse URL fixture: %v", err)
				}
				result := DefaultSanitizer().SanitizeURL(parsed)
				if result.Value == nil {
					t.Fatal("SanitizeURL returned a nil value")
				}
				assertNoCorpusSecrets(t, result.Value.String(), entry.Secrets)
			})
		case "header":
			t.Run(entry.Name+"/header", func(t *testing.T) {
				name, value, ok := strings.Cut(entry.Input, ":")
				if !ok {
					t.Fatalf("invalid header fixture: %q", entry.Input)
				}
				headers := http.Header{strings.TrimSpace(name): []string{strings.TrimSpace(value)}}
				result := DefaultSanitizer().SanitizeHeaders(headers)
				assertNoCorpusSecrets(t, fmt.Sprint(result.Value), entry.Secrets)
			})
		}
	}
}

func assertNoCorpusSecrets(t *testing.T, value string, secrets []string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(value, secret) {
			t.Fatalf("corpus secret %q leaked: %q", secret, value)
		}
	}
}
