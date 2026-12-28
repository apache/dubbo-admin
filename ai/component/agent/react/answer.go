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
	"strings"

	"github.com/firebase/genkit/go/ai"
)

// answerText returns the answer of a model response.
//
// Only the parts that genkit itself treats as text are joined. The reasoning
// of a thinking model is a reasoning part, and a response that carries
// nothing but the reasoning has no answer to deliver.
//
// genkit's Message.Text() returns the text of a single part without looking
// at its kind, so the reasoning of such a response would be delivered to the
// user as the answer. It would also bypass the capture policy, because the
// policy acts on the parts of a trace and never sees the answer.
func answerText(resp *ai.ModelResponse) string {
	if resp == nil || resp.Message == nil {
		return ""
	}
	var sb strings.Builder
	for _, part := range resp.Message.Content {
		if part == nil {
			continue
		}
		if part.IsText() || part.IsData() {
			sb.WriteString(part.Text)
		}
	}
	return sb.String()
}
