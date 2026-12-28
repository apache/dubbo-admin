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

package store

import (
	"strings"
	"time"

	"github.com/firebase/genkit/go/ai"
)

// ChatTurn is the user-visible projection of a completed turn. Never expose
// the raw message list: it may contain instructions, tool output or reasoning.
type ChatTurn struct {
	ID            uint64
	InteractionID string
	CreatedAt     time.Time
	Question      string
	Answer        string
}

func VisibleChatTurn(id uint64, created time.Time, messages []*ai.Message, interactionID, result string) (ChatTurn, bool) {
	turn := ChatTurn{ID: id, InteractionID: interactionID, CreatedAt: created, Answer: result}
	for _, m := range messages {
		if m != nil && m.Role == ai.RoleUser {
			turn.Question = chatText(m)
			break
		}
	}
	// Interactions record the public result separately. Older, unprepared
	// turns ended with a model answer following any intermediate messages.
	if interactionID == "" && len(messages) > 0 {
		if last := messages[len(messages)-1]; last != nil && last.Role == ai.RoleModel {
			// A tool request can contain a preamble, but is not a final answer.
			for _, part := range last.Content {
				if part != nil && part.IsToolRequest() {
					return turn, false
				}
			}
			turn.Answer = chatText(last)
		}
	}
	return turn, strings.TrimSpace(turn.Question) != "" && strings.TrimSpace(turn.Answer) != ""
}

func chatText(m *ai.Message) string {
	var text strings.Builder
	for _, part := range m.Content {
		if part != nil && part.IsText() {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}
