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

package react

import (
	"encoding/json"
	"strings"
	"testing"

	"dubbo-admin-ai/internal/corpus"

	"github.com/firebase/genkit/go/ai"
)

// TestCorpusModelInputView runs the shared corpus through the model-input
// boundary. Sensitive entries must not reach the model copy, JSON parts must
// stay valid, and canonical messages must remain untouched.
func TestCorpusModelInputView(t *testing.T) {
	set := corpus.MustLoad()
	for _, entry := range set.Sensitive {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			canonical := ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart(entry.Input))
			view, err := modelInputView([]*ai.Message{canonical})
			if err != nil {
				t.Fatal(err)
			}
			assertNoModelSecrets(t, view[0].Content[0].Text, entry.Secrets)
			if canonical.Content[0].Text != entry.Input {
				t.Fatalf("canonical message was changed")
			}

			if entry.EffectiveKind() != "json" {
				return
			}
			jsonCanonical := ai.NewMessage(ai.RoleUser, nil, ai.NewJSONPart(entry.Input))
			jsonView, err := modelInputView([]*ai.Message{jsonCanonical})
			if err != nil {
				t.Fatal(err)
			}
			assertNoModelSecrets(t, jsonView[0].Content[0].Text, entry.Secrets)
			if !json.Valid([]byte(jsonView[0].Content[0].Text)) {
				t.Fatalf("model view produced invalid JSON: %q", jsonView[0].Content[0].Text)
			}
		})
	}
	for _, entry := range set.Benign {
		entry := entry
		t.Run(entry.Name, func(t *testing.T) {
			canonical := ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart(entry.Input))
			view, err := modelInputView([]*ai.Message{canonical})
			if err != nil {
				t.Fatal(err)
			}
			if view[0].Content[0].Text != entry.Input {
				t.Fatalf("benign corpus entry was modified: %q", view[0].Content[0].Text)
			}
		})
	}
}

func assertNoModelSecrets(t *testing.T, value string, secrets []string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(value, secret) {
			t.Fatalf("model view leaked corpus secret %q: %q", secret, value)
		}
	}
}
