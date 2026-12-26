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
	"net/url"
	"strings"

	"dubbo-admin-ai/security"

	"github.com/firebase/genkit/go/ai"
)

// modelInputView creates an ephemeral filtered copy. The canonical messages
// loaded from the conversation Store are never changed or written back.
func modelInputView(messages []*ai.Message) ([]*ai.Message, error) {
	sanitizer := security.DefaultSanitizer()
	view := make([]*ai.Message, len(messages))
	for i, message := range messages {
		if message == nil {
			continue
		}
		clone := *message
		clone.Metadata = sanitizeMap(sanitizer, message.Metadata)
		clone.Content = make([]*ai.Part, len(message.Content))
		for j, part := range message.Content {
			clone.Content[j] = modelInputPartView(sanitizer, part)
		}
		view[i] = &clone
	}
	return view, nil
}

func modelInputPartView(sanitizer *security.Sanitizer, part *ai.Part) *ai.Part {
	if part == nil {
		return nil
	}
	clone := *part
	switch {
	case isJSONTextPart(part), isToolOutputJSON(part):
		// Declared or envelope-identified JSON fails closed when it is too
		// large, unparseable, or nested beyond the parser bound.
		clone.Text = sanitizer.SanitizeJSONPart(part.Text).Value
	case part.Kind != ai.PartMedia:
		// Media parts hold opaque binary content; text redaction would corrupt them.
		clone.Text = sanitizer.SanitizeText(part.Text).Value
	}
	clone.Metadata = sanitizeMap(sanitizer, part.Metadata)
	clone.Custom = sanitizeMap(sanitizer, part.Custom)
	if part.ToolRequest != nil {
		request := *part.ToolRequest
		request.Input = sanitizer.SanitizeStructured(part.ToolRequest.Input).Value
		clone.ToolRequest = &request
	}
	if part.ToolResponse != nil {
		response := *part.ToolResponse
		response.Output = sanitizer.SanitizeStructured(part.ToolResponse.Output).Value
		clone.ToolResponse = &response
	}
	if part.Resource != nil {
		resource := *part.Resource
		if parsed, err := url.Parse(part.Resource.Uri); err == nil {
			filtered := sanitizer.SanitizeURL(parsed).Value.String()
			resource.Uri = sanitizer.SanitizeText(filtered).Value
		} else {
			resource.Uri = sanitizer.SanitizeText(part.Resource.Uri).Value
		}
		clone.Resource = &resource
	}
	return &clone
}

func isJSONTextPart(part *ai.Part) bool {
	return part != nil && part.Kind == ai.PartText && strings.HasPrefix(part.ContentType, "application/json")
}

// toolOutputEnvelopeProbeBytes bounds how much of a tool output is inspected
// when deciding whether it is the toolEngine.ToolOutput envelope. Only the
// first two member names and the tool name value are read.
const toolOutputEnvelopeProbeBytes = 64 << 10

// isToolOutputJSON recognizes the toolEngine.ToolOutput envelope
// ({"tool_name":...,"result":...|"summary":...}). Messages loaded from the
// conversation store have lost Part.ContentType because genkit's text-part
// encoding omits it, so the JSON shape is the remaining signal. The check
// parses only the first members instead of searching for substrings, so
// ordinary prose such as `{notes: "tool_name" and "result"}` is not
// misclassified and redacted whole.
func isToolOutputJSON(part *ai.Part) bool {
	if part == nil || part.Kind != ai.PartText {
		return false
	}
	text := strings.TrimSpace(part.Text)
	if len(text) == 0 || text[0] != '{' {
		return false
	}
	if len(text) > toolOutputEnvelopeProbeBytes {
		text = text[:toolOutputEnvelopeProbeBytes]
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return false
	}
	first, err := decoder.Token()
	if err != nil {
		return false
	}
	if name, ok := first.(string); !ok || name != "tool_name" {
		return false
	}
	toolName, err := decoder.Token()
	if err != nil {
		return false
	}
	if _, ok := toolName.(string); !ok {
		return false
	}
	second, err := decoder.Token()
	if err != nil {
		return false
	}
	name, ok := second.(string)
	return ok && (name == "result" || name == "summary")
}

func sanitizeMap(sanitizer *security.Sanitizer, value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	result := sanitizer.SanitizeStructured(value)
	clean, ok := result.Value.(map[string]any)
	if !ok {
		return nil
	}
	return clean
}
