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
	"context"
	"encoding/json"
	"testing"
	"time"

	comp "dubbo-admin-ai/component/context"
	"dubbo-admin-ai/security"
	"dubbo-admin-ai/store"
	"github.com/firebase/genkit/go/ai"
)

func TestCompiledPromptPreservesLargeToolIdentifiers(t *testing.T) {
	const identifier = "9007199254740993"
	const rounded = "9007199254740992"
	tmpl := comp.Template{ID: "precision", Version: "1", Shared: "Policy", Act: "Act", Answer: "Answer", AllowedTools: []string{"lookup"}}
	c, err := comp.New(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if err = comp.RegisterCoreSources(c); err != nil {
		t.Fatal(err)
	}
	access := security.MustAccessContext(security.Subject{TenantID: "tenant", UserID: "owner", AuthMethod: "test"})
	req := comp.CompileRequest{
		CollectRequest: comp.CollectRequest{Access: access, SessionID: "session", TurnID: 2, MaxItems: 100, NotAfter: time.Unix(100, 0)},
		Model:          "test/model", Phase: "act", TemplateRef: tmpl.Ref(),
		ContextTokens: 100000, OutputTokens: 500, SafetyMargin: 100,
	}
	req.Turns = []store.TurnContext{{ID: 2, TenantID: "tenant", OwnerID: "owner", Messages: []*ai.Message{ai.NewUserTextMessage("check")}, Batches: []store.ToolBatch{{
		ID: "batch", SessionID: "session", TurnID: 2, TenantID: "tenant", OwnerID: "owner",
		Version: 1, SchemaVersion: "v1",
		Calls: []store.ToolCall{{
			ID: "call-1", Name: "lookup", Status: "succeeded",
			Input:  json.RawMessage(`{"resource_id":` + identifier + `}`),
			Output: json.RawMessage(`{"resource_id":` + identifier + `}`),
		}},
	}}}}
	compiled, err := c.Compile(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := compiledPrompt{request: compiled}.Render(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var sawRequest, sawResponse bool
	for _, message := range rendered.Messages {
		for _, part := range message.Content {
			if part.ToolRequest != nil {
				input, ok := part.ToolRequest.Input.(map[string]any)
				if !ok {
					t.Fatalf("tool request input type = %T", part.ToolRequest.Input)
				}
				number, ok := input["resource_id"].(json.Number)
				if !ok || number.String() != identifier || number.String() == rounded {
					t.Fatalf("tool request identifier changed: %#v", input["resource_id"])
				}
				sawRequest = true
			}
			if part.ToolResponse != nil {
				output, ok := part.ToolResponse.Output.(map[string]any)
				if !ok {
					t.Fatalf("tool response output type = %T", part.ToolResponse.Output)
				}
				result, ok := output["result"].(map[string]any)
				if !ok {
					t.Fatalf("tool response result type = %T", output["result"])
				}
				number, ok := result["resource_id"].(json.Number)
				if !ok || number.String() != identifier || number.String() == rounded {
					t.Fatalf("tool response identifier changed: %#v", result["resource_id"])
				}
				sawResponse = true
			}
		}
	}
	if !sawRequest || !sawResponse {
		t.Fatalf("rendered prompt is missing tool request/response: %+v", rendered.Messages)
	}
}
