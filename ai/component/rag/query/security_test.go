// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements.  See the NOTICE file distributed with
// this work for additional information regarding copyright ownership.
// The ASF licenses this file to You under the Apache License, Version 2.0
// (the "License"); you may not use this file except in compliance with
// the License.  You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package query

import (
	"context"
	"strings"
	"testing"
)

type captureStep struct{ received string }

func (s *captureStep) Name() string   { return "capture" }
func (s *captureStep) Type() StepType { return StepRewrite }
func (s *captureStep) Enabled() bool  { return true }
func (s *captureStep) Process(_ context.Context, value string) (*Result, error) {
	s.received = value
	return &Result{Query: value}, nil
}

func TestLayerUsesSanitizedEphemeralModelInput(t *testing.T) {
	step := &captureStep{}
	layer := NewLayer(nil, step)
	const secret = "query-secret"
	_, err := layer.Process(context.Background(), "Authorization: Bearer "+secret)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(step.received, secret) {
		t.Fatalf("query step received secret: %q", step.received)
	}
}

func TestNormalizeIntentRejectsModelFreeText(t *testing.T) {
	if got := normalizeIntent(IntentType("user supplied pii")); got != IntentUnknown {
		t.Fatalf("normalizeIntent() = %q, want %q", got, IntentUnknown)
	}
	if got := normalizeIntent(IntentSearch); got != IntentSearch {
		t.Fatalf("normalizeIntent() changed valid intent to %q", got)
	}
}
