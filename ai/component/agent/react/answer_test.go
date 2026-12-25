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
	"testing"

	"github.com/firebase/genkit/go/ai"
)

// TestAnswerTextIgnoresTheReasoning makes sure the reasoning of a thinking
// model is not delivered as the answer.
//
// genkit's Message.Text() returns the text of a single part without looking
// at its kind, so a response that carries nothing but the reasoning would be
// delivered to the user as the answer, and it would bypass the capture
// policy that is meant to keep the reasoning out of the trace.
func TestAnswerTextIgnoresTheReasoning(t *testing.T) {
	response := &ai.ModelResponse{
		Message: ai.NewMessage(ai.RoleModel, nil, ai.NewReasoningPart("chain of thought", nil)),
	}
	if got := answerText(response); got != "" {
		t.Fatalf("answer of a reasoning only response = %q, want it to be empty", got)
	}
}

// TestAnswerTextReturnsTheTextParts makes sure the answer of a response that
// carries a reasoning part as well is the text of the response.
func TestAnswerTextReturnsTheTextParts(t *testing.T) {
	message := ai.NewMessage(ai.RoleModel, nil)
	message.Content = append(message.Content, ai.NewReasoningPart("chain of thought", nil))
	message.Content = append(message.Content, ai.NewTextPart("the answer"))
	response := &ai.ModelResponse{Message: message}
	if got := answerText(response); got != "the answer" {
		t.Fatalf("answer = %q, want %q", got, "the answer")
	}
}

// TestAnswerTextOfAnEmptyResponse makes sure a response without a message
// does not panic.
func TestAnswerTextOfAnEmptyResponse(t *testing.T) {
	if got := answerText(nil); got != "" {
		t.Fatalf("answer of a missing response = %q, want it to be empty", got)
	}
	if got := answerText(&ai.ModelResponse{}); got != "" {
		t.Fatalf("answer of a response without a message = %q, want it to be empty", got)
	}
}
