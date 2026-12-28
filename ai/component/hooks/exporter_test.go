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

package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// recordingExporter keeps the spans that were exported.
type recordingExporter struct {
	spans []sdktrace.ReadOnlySpan
}

func (e *recordingExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.spans = append(e.spans, spans...)
	return nil
}

func (e *recordingExporter) Shutdown(_ context.Context) error { return nil }

// TestExporterDropsGenkitActionSpans pins which spans the genkit_spans policy
// removes: only the spans Genkit opens for its own actions, identified by
// genkit:path. The spans the hook opens never carry it and always survive.
func TestExporterDropsGenkitActionSpans(t *testing.T) {
	for _, tc := range []struct {
		name     string
		drop     bool
		wantKept int
	}{
		{"keep", false, 2},
		{"drop", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exporter := &recordingExporter{}
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(&contentScrubbingExporter{
				inner:            exporter,
				captureContent:   CaptureNone,
				captureReasoning: CaptureNone,
				dropGenkitSpans:  tc.drop,
			})))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			tracer := provider.Tracer("test")
			_, genkitSpan := tracer.Start(context.Background(), "generate", trace.WithAttributes(attribute.String("genkit:path", "/{generate,t:util}")))
			genkitSpan.End()
			_, hookSpan := tracer.Start(context.Background(), "chat model", trace.WithAttributes(attribute.String("gen_ai.operation.name", "chat")))
			hookSpan.End()
			if len(exporter.spans) != tc.wantKept {
				t.Fatalf("exported spans = %d, want %d", len(exporter.spans), tc.wantKept)
			}
			for _, span := range exporter.spans {
				if tc.drop && span.Name() == "generate" {
					t.Fatal("a genkit action span survived the drop policy")
				}
			}
		})
	}
}

// TestGenkitContentAttributesFollowCapturePolicy pins the scope of the
// capture policies over the whole trace.
//
// Genkit records the request and the response of a model call on the span of
// its own action. Those attributes never reach the Manager, so without the
// scrubbing exporter the policies would hold for the spans the hook owns and
// for nothing else — and the promise that no content attribute is exported at
// all would not hold.
func TestGenkitContentAttributesFollowCapturePolicy(t *testing.T) {
	for _, tc := range []struct {
		name             string
		captureContent   string
		captureReasoning string
		wantContent      bool
		wantReasoning    bool
	}{
		{name: "content none", captureContent: CaptureNone, captureReasoning: CaptureNone},
		{name: "content full reasoning none", captureContent: CaptureFull, captureReasoning: CaptureNone, wantContent: true},
		{name: "content full reasoning full", captureContent: CaptureFull, captureReasoning: CaptureFull, wantContent: true, wantReasoning: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exporter := &recordingExporter{}
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(&contentScrubbingExporter{
				inner:            exporter,
				captureContent:   tc.captureContent,
				captureReasoning: tc.captureReasoning,
			})))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

			// The same global wiring the component does. The previous provider
			// is restored afterwards, so the global stays as the other tests
			// in this package found it.
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() { otel.SetTracerProvider(previous) })

			g := genkit.Init(context.Background())
			model := genkit.DefineModel(g, "reviewModel", &ai.ModelOptions{},
				func(_ context.Context, _ *ai.ModelRequest, _ ai.ModelStreamCallback) (*ai.ModelResponse, error) {
					return &ai.ModelResponse{
						Message: ai.NewMessage(ai.RoleModel, nil,
							ai.NewReasoningPart("REVIEW_REASONING_SENTINEL", nil),
							ai.NewTextPart("REVIEW_ANSWER_SENTINEL")),
					}, nil
				})
			if _, err := genkit.Generate(context.Background(), g,
				ai.WithModel(model),
				ai.WithMessages(ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("REVIEW_INPUT_SENTINEL"))),
			); err != nil {
				t.Fatalf("generate: %v", err)
			}
			// The model span is ended by Genkit, so the exported batch already
			// holds the finished spans.
			var sawContent, sawReasoning, sawInput bool
			for _, span := range exporter.spans {
				for _, attr := range span.Attributes() {
					value := attr.Value.AsString()
					switch string(attr.Key) {
					case genkitInputAttribute, genkitOutputAttribute:
						sawContent = true
						if strings.Contains(value, "REVIEW_REASONING_SENTINEL") {
							sawReasoning = true
						}
						if strings.Contains(value, "REVIEW_INPUT_SENTINEL") {
							sawInput = true
						}
					}
				}
			}
			if tc.wantContent != sawContent {
				t.Fatalf("exported a Genkit content attribute = %v, want %v", sawContent, tc.wantContent)
			}
			if tc.wantReasoning != sawReasoning {
				t.Fatalf("exported Genkit reasoning content = %v, want %v", sawReasoning, tc.wantReasoning)
			}
			if tc.wantContent && !sawInput {
				t.Fatal("the exported Genkit content lost the prompt")
			}
		})
	}
}

// genkitPayloadCase describes a serialized Genkit payload with a reasoning
// part and exposes the messages and the fields that must survive a rewrite.
type genkitPayloadCase struct {
	name      string
	document  func(reasoning string) string
	messages  func(t *testing.T, document string) []map[string]any
	preserved func(t *testing.T, document string)
}

// TestScrubGenkitResponseAppliesReasoningPolicy pins the reasoning policy on
// both payload shapes Genkit writes: a ModelResponse with a singular
// top-level "message", and a generation payload such as
// *ai.GenerateActionOptions with a top-level "messages" array. Every other
// field, including unknown fields and large number literals, must survive the
// rewrite.
func TestScrubGenkitResponseAppliesReasoningPolicy(t *testing.T) {
	const answer = "REVIEW_ANSWER_SENTINEL"
	longReasoning := "REVIEW_REASONING_SENTINEL" + strings.Repeat("r", truncatedStringLimit)
	cases := []genkitPayloadCase{
		{
			name: "model response",
			document: func(reasoning string) string {
				return `{"message":{"role":"model","metadata":{"keep":"message"},"content":` +
					`[{"reasoning":"` + reasoning + `","metadata":{"signature":"c2ln"}},` +
					`{"text":"` + answer + `"}]},` +
					`"finishReason":"stop","usage":{"inputTokens":3,"outputTokens":4},` +
					`"custom":{"completionId":1829374650192837465,"unknown":{"keep":true}}}`
			},
			messages: func(t *testing.T, document string) []map[string]any {
				root := decodeGenkitJSONObject(t, document)
				return []map[string]any{genkitJSONMessage(t, root["message"])}
			},
			preserved: func(t *testing.T, document string) {
				root := decodeGenkitJSONObject(t, document)
				if root["finishReason"] != "stop" {
					t.Fatalf("finishReason = %v, want stop", root["finishReason"])
				}
				custom, ok := root["custom"].(map[string]any)
				if !ok || custom["unknown"] == nil {
					t.Fatalf("custom field was lost: %v", root["custom"])
				}
				if !strings.Contains(document, "1829374650192837465") {
					t.Fatalf("large number was rewritten: %s", document)
				}
				if !strings.Contains(document, `"keep":"message"`) {
					t.Fatalf("message metadata was lost: %s", document)
				}
			},
		},
		{
			name: "messages array",
			document: func(reasoning string) string {
				return `{"messages":[` +
					`{"role":"user","content":[{"text":"REVIEW_PROMPT_SENTINEL"}]},` +
					`{"role":"model","metadata":{"keep":"message"},"content":[` +
					`{"reasoning":"` + reasoning + `","metadata":{"signature":"c2ln"}},` +
					`{"text":"` + answer + `"}]},` +
					`{"role":"model","content":[{"reasoning":"` + reasoning + `"}]}` +
					`],"model":"test/review-model","tools":["lookup"],"maxTurns":5,` +
					`"unknownOptionsField":{"keep":true}}`
			},
			messages: func(t *testing.T, document string) []map[string]any {
				root := decodeGenkitJSONObject(t, document)
				rawMessages, ok := root["messages"].([]any)
				if !ok {
					t.Fatalf("messages is not an array: %v", root["messages"])
				}
				messages := make([]map[string]any, 0, len(rawMessages))
				for _, raw := range rawMessages {
					messages = append(messages, genkitJSONMessage(t, raw))
				}
				return messages
			},
			preserved: func(t *testing.T, document string) {
				root := decodeGenkitJSONObject(t, document)
				if root["model"] != "test/review-model" {
					t.Fatalf("model = %v, want test/review-model", root["model"])
				}
				tools, ok := root["tools"].([]any)
				if !ok || len(tools) != 1 || tools[0] != "lookup" {
					t.Fatalf("tools = %v, want [lookup]", root["tools"])
				}
				if root["unknownOptionsField"] == nil {
					t.Fatalf("unknown field was lost: %s", document)
				}
				if !strings.Contains(document, `"keep":"message"`) {
					t.Fatalf("message metadata was lost: %s", document)
				}
			},
		},
	}
	for _, tc := range cases {
		for _, policy := range []string{CaptureNone, CaptureTruncated, CaptureFull} {
			t.Run(tc.name+"/"+policy, func(t *testing.T) {
				document := tc.document(longReasoning)
				scrubbed := scrubGenkitResponse(document, policy)
				tc.preserved(t, scrubbed)
				if policy == CaptureFull {
					if scrubbed != document {
						t.Fatalf("full policy rewrote the document:\n got: %s\nwant: %s", scrubbed, document)
					}
				}
				reasoningParts := 0
				for _, message := range tc.messages(t, scrubbed) {
					parts, ok := message["content"].([]any)
					if !ok || len(parts) == 0 {
						t.Fatalf("message content = %v, want a non-empty array", message["content"])
					}
					for _, rawPart := range parts {
						part, ok := rawPart.(map[string]any)
						if !ok {
							t.Fatalf("part = %v, want an object", rawPart)
						}
						reasoning, hasReasoning := part["reasoning"]
						if !hasReasoning {
							continue
						}
						switch policy {
						case CaptureNone:
							t.Fatalf("part still carries reasoning under none: %v", part)
						case CaptureTruncated:
							reasoningText, ok := reasoning.(string)
							if !ok {
								t.Fatalf("reasoning = %v, want a string", reasoning)
							}
							reasoningParts++
							if len(reasoningText) > truncatedStringLimit {
								t.Fatalf("reasoning length = %d, want at most %d", len(reasoningText), truncatedStringLimit)
							}
							if !strings.HasSuffix(reasoningText, truncationEllipsis) {
								t.Fatalf("reasoning = %q, want the truncation marker", reasoningText)
							}
						case CaptureFull:
							reasoningParts++
							if reasoning != longReasoning {
								t.Fatalf("reasoning = %v, want the full reasoning content", reasoning)
							}
						}
					}
				}
				if policy != CaptureNone && reasoningParts == 0 {
					t.Fatal("the scrubbed payload lost every reasoning part")
				}
				if !strings.Contains(scrubbed, answer) {
					t.Fatalf("the scrubbed payload lost the answer: %s", scrubbed)
				}
				if policy == CaptureNone && tc.name == "messages array" && !strings.Contains(scrubbed, reasoningOmittedText) {
					t.Fatalf("the reasoning-only message lost its placeholder: %s", scrubbed)
				}
			})
		}
	}
	if got := scrubGenkitResponse("not json", CaptureNone); got != "not json" {
		t.Fatalf("non-JSON payload = %q, want it unchanged", got)
	}
}

// TestScrubGenkitResponseReplacesReasoningOnlyContent pins the placeholder
// for both payload shapes when the reasoning part was the only content of a
// message.
func TestScrubGenkitResponseReplacesReasoningOnlyContent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		document string
	}{
		{name: "model response", document: `{"message":{"role":"model","content":[{"reasoning":"only thinking"}]}}`},
		{name: "messages array", document: `{"messages":[{"role":"model","content":[{"reasoning":"only thinking"}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := decodeGenkitJSONObject(t, scrubGenkitResponse(tc.document, CaptureNone))
			var message map[string]any
			if raw, ok := root["message"]; ok {
				message = genkitJSONMessage(t, raw)
			} else {
				messages, ok := root["messages"].([]any)
				if !ok || len(messages) != 1 {
					t.Fatalf("messages = %v, want one message", root["messages"])
				}
				message = genkitJSONMessage(t, messages[0])
			}
			parts, ok := message["content"].([]any)
			if !ok || len(parts) != 1 {
				t.Fatalf("content = %v, want one placeholder part", message["content"])
			}
			part, ok := parts[0].(map[string]any)
			if !ok || part["text"] != reasoningOmittedText {
				t.Fatalf("placeholder = %v, want text %q", parts[0], reasoningOmittedText)
			}
		})
	}
}

// TestExporterScrubsGenkitContentAttributesWithMessagesArray pins the wiring
// from the exporter attributes to the messages-array scrubber for both Genkit
// content attributes.
func TestExporterScrubsGenkitContentAttributesWithMessagesArray(t *testing.T) {
	payload := `{"messages":[{"role":"model","content":[{"reasoning":"REVIEW_REASONING_SENTINEL"},{"text":"REVIEW_ANSWER_SENTINEL"}]}],"model":"test/review-model"}`
	for _, key := range []string{genkitInputAttribute, genkitOutputAttribute} {
		for _, policy := range []string{CaptureNone, CaptureTruncated, CaptureFull} {
			t.Run(key+"/"+policy, func(t *testing.T) {
				exporter := &contentScrubbingExporter{captureContent: CaptureFull, captureReasoning: policy}
				attrs := exporter.scrubAttributes([]attribute.KeyValue{attribute.String(key, payload)})
				if len(attrs) != 1 {
					t.Fatalf("attributes = %d, want 1", len(attrs))
				}
				value := attrs[0].Value.AsString()
				if !strings.Contains(value, "REVIEW_ANSWER_SENTINEL") {
					t.Fatalf("scrubbed %s lost the answer: %s", key, value)
				}
				hasReasoning := strings.Contains(value, "REVIEW_REASONING_SENTINEL")
				if policy == CaptureNone && hasReasoning {
					t.Fatalf("scrubbed %s still carries reasoning under none: %s", key, value)
				}
				if policy == CaptureFull && value != payload {
					t.Fatalf("full policy rewrote %s:\n got: %s\nwant: %s", key, value, payload)
				}
			})
		}
	}
}

// TestExporterTruncatesGenkitContentAttributes pins the capture_content:
// truncated budget on the Genkit input and output attributes.
func TestExporterTruncatesGenkitContentAttributes(t *testing.T) {
	longText := "REVIEW_CONTENT_SENTINEL" + strings.Repeat("x", truncatedContentLimit)
	documents := map[string]string{
		genkitInputAttribute:  `{"messages":[{"role":"user","content":[{"text":"` + longText + `"}]}]}`,
		genkitOutputAttribute: `{"message":{"role":"model","content":[{"text":"` + longText + `"}]}}`,
	}
	exporter := &contentScrubbingExporter{captureContent: CaptureTruncated, captureReasoning: CaptureFull}
	attrs := exporter.scrubAttributes([]attribute.KeyValue{
		attribute.String(genkitInputAttribute, documents[genkitInputAttribute]),
		attribute.String(genkitOutputAttribute, documents[genkitOutputAttribute]),
		attribute.String("other", "keep"),
	})
	got := make(map[string]string, len(attrs))
	for _, attr := range attrs {
		got[string(attr.Key)] = attr.Value.AsString()
	}
	if got["other"] != "keep" {
		t.Fatalf("other attribute = %q, want keep", got["other"])
	}
	for key, original := range documents {
		value := got[key]
		if len(value) > truncatedContentLimit {
			t.Fatalf("%s length = %d, want at most %d", key, len(value), truncatedContentLimit)
		}
		if len(value) >= len(original) {
			t.Fatalf("%s was not shortened: got %d bytes, original %d", key, len(value), len(original))
		}
		if !strings.Contains(value, "REVIEW_CONTENT_SENTINEL") {
			t.Fatalf("%s lost the content sentinel: %s", key, value)
		}
		if !json.Valid([]byte(value)) {
			t.Fatalf("%s is not valid JSON after truncation: %s", key, value)
		}
	}
}

// TestGenkitReasoningCaptureHonorsPolicyWhenSDKTruncatesAttributes pins the
// fail-closed behavior when the OTel SDK truncates a Genkit content attribute
// before the exporter sees it. With
// OTEL_SPAN_ATTRIBUTE_VALUE_LENGTH_LIMIT=1024 a long reasoning payload becomes
// an unparsable JSON prefix; a marker past the 512-byte reasoning budget must
// not leak even when the SDK limit is large enough for the payload to parse.
func TestGenkitReasoningCaptureHonorsPolicyWhenSDKTruncatesAttributes(t *testing.T) {
	const marker = "REVIEW_SDK_TRUNCATION_REASONING_MARKER"
	longReasoning := strings.Repeat("a", 600) + marker
	for _, tc := range []struct {
		name  string
		limit int
	}{
		{name: "sdk limit 1024", limit: 1024},
		{name: "sdk limit 8192", limit: 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exporter := &recordingExporter{}
			provider := sdktrace.NewTracerProvider(
				sdktrace.WithSpanLimits(sdktrace.SpanLimits{AttributeValueLengthLimit: tc.limit}),
				sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(&contentScrubbingExporter{
					inner:            exporter,
					captureContent:   CaptureFull,
					captureReasoning: CaptureTruncated,
				})),
			)
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() { otel.SetTracerProvider(previous) })

			g := genkit.Init(context.Background())
			model := genkit.DefineModel(g, "sdkLimitReviewModel", &ai.ModelOptions{},
				func(_ context.Context, _ *ai.ModelRequest, _ ai.ModelStreamCallback) (*ai.ModelResponse, error) {
					return &ai.ModelResponse{
						Message: ai.NewMessage(ai.RoleModel, nil,
							ai.NewReasoningPart(longReasoning, nil),
							ai.NewTextPart("REVIEW_ANSWER_SENTINEL"),
						),
					}, nil
				})
			if _, err := genkit.Generate(context.Background(), g,
				ai.WithModel(model),
				ai.WithMessages(ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("REVIEW_INPUT_SENTINEL"))),
			); err != nil {
				t.Fatalf("generate: %v", err)
			}

			if exportedTraceContains(exporter.spans, marker) {
				t.Fatal("reasoning marker past the capture budget leaked through the SDK attribute limit")
			}
			outputFound := false
			for _, span := range exporter.spans {
				for _, attr := range span.Attributes() {
					if string(attr.Key) != genkitOutputAttribute {
						continue
					}
					outputFound = true
					value := attr.Value.AsString()
					if !json.Valid([]byte(value)) {
						t.Fatalf("exported genkit:output is not valid JSON after scrubbing: %s", value)
					}
					if len(value) > truncatedContentLimit {
						t.Fatalf("genkit:output length = %d, want at most %d", len(value), truncatedContentLimit)
					}
				}
			}
			if tc.limit >= 8192 && !outputFound {
				t.Fatal("the parsed Genkit payload was unexpectedly dropped")
			}
		})
	}
}

func decodeGenkitJSONObject(t *testing.T, document string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(document), &value); err != nil {
		t.Fatalf("decode %q: %v", document, err)
	}
	return value
}

func genkitJSONMessage(t *testing.T, raw any) map[string]any {
	t.Helper()
	message, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("message = %v, want an object", raw)
	}
	return message
}

// TestGenkitExceptionTextFollowsContentPolicy pins the content policy over
// the error text Genkit writes on its own failing spans.
//
// Genkit records the raw error twice: as the exception.message attribute of
// its exception event and as the description of the span status. Neither goes
// through the hook, so without scrubbing at the export boundary the default
// capture_content=none would still export provider or tool error text that
// can echo request fragments or business strings.
func TestGenkitExceptionTextFollowsContentPolicy(t *testing.T) {
	const (
		sentinel = "REVIEW_ERROR_SENTINEL"
		secret   = "review-secret-value"
	)
	for _, tc := range []struct {
		name           string
		captureContent string
		wantMessage    bool
	}{
		{name: "content none", captureContent: CaptureNone},
		{name: "content truncated", captureContent: CaptureTruncated, wantMessage: true},
		{name: "content full", captureContent: CaptureFull, wantMessage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exporter := &recordingExporter{}
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(&contentScrubbingExporter{
				inner:          exporter,
				captureContent: tc.captureContent,
			})))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() { otel.SetTracerProvider(previous) })

			g := genkit.Init(context.Background())
			model := genkit.DefineModel(g, "reviewErrorModel", &ai.ModelOptions{},
				func(_ context.Context, _ *ai.ModelRequest, _ ai.ModelStreamCallback) (*ai.ModelResponse, error) {
					return nil, errors.New("provider rejected " + sentinel + " token=" + secret)
				})
			if _, err := genkit.Generate(context.Background(), g,
				ai.WithModel(model),
				ai.WithMessages(ai.NewMessage(ai.RoleUser, nil, ai.NewTextPart("review input"))),
			); err == nil {
				t.Fatal("generate succeeded, want the model error")
			}

			var failedSpan sdktrace.ReadOnlySpan
			var exceptionEvent sdktrace.Event
			for _, span := range exporter.spans {
				if span.Status().Code == codes.Error {
					failedSpan = span
				}
				for _, event := range span.Events() {
					if event.Name == "exception" {
						exceptionEvent = event
					}
				}
			}
			if failedSpan == nil {
				t.Fatal("the failing Genkit span was not exported")
			}
			if exceptionEvent.Name == "" {
				t.Fatal("the failing Genkit span carries no exception event")
			}
			assertEventAttribute(t, exceptionEvent, "exception.type", "*errors.errorString")
			if failedSpan.Status().Code != codes.Error {
				t.Fatalf("span status = %v, want ERROR", failedSpan.Status().Code)
			}

			if got := exportedTraceContains(exporter.spans, sentinel); got != tc.wantMessage {
				t.Fatalf("exported raw error text = %v, want %v", got, tc.wantMessage)
			}
			if !tc.wantMessage {
				if exportedTraceContains(exporter.spans, secret) {
					t.Fatal("the exported trace carries the unredacted secret from the error")
				}
				assertNoEventAttribute(t, exceptionEvent, "exception.message")
				assertNoEventAttribute(t, exceptionEvent, "exception.stacktrace")
				if got := failedSpan.Status().Description; got != redactedErrorText {
					t.Fatalf("span status description = %q, want the redacted failure text", got)
				}
				return
			}
			wantMessage := "provider rejected " + sentinel + " token=[REDACTED]"
			assertEventAttribute(t, exceptionEvent, "exception.message", wantMessage)
			if got := failedSpan.Status().Description; got != wantMessage {
				t.Fatalf("span status description = %q, want %q", got, wantMessage)
			}
			if exportedTraceContains(exporter.spans, secret) {
				t.Fatal("the exported trace carries the unredacted secret from the error")
			}
		})
	}
}

// exportedTraceContains reports whether any exported span carries the needle
// in its attributes, events or status description.
func exportedTraceContains(spans []sdktrace.ReadOnlySpan, needle string) bool {
	for _, span := range spans {
		if strings.Contains(span.Status().Description, needle) {
			return true
		}
		for _, attr := range span.Attributes() {
			if attr.Value.Type() == attribute.STRING && strings.Contains(attr.Value.AsString(), needle) {
				return true
			}
		}
		for _, event := range span.Events() {
			for _, attr := range event.Attributes {
				if attr.Value.Type() == attribute.STRING && strings.Contains(attr.Value.AsString(), needle) {
					return true
				}
			}
		}
	}
	return false
}

// TestExporterScrubsNativeExceptionStackTraceAndStatus pins the policy over
// the standard exception event shape: a native span that records an error
// with a stack trace keeps exception.type and the Error status under
// capture_content=none, but loses both the message and the stack trace, and
// its status description is redacted.
func TestExporterScrubsNativeExceptionStackTraceAndStatus(t *testing.T) {
	const sentinel = "REVIEW_STACKTRACE_SENTINEL"
	for _, tc := range []struct {
		name           string
		captureContent string
		wantMessage    bool
	}{
		{name: "content none", captureContent: CaptureNone},
		{name: "content truncated", captureContent: CaptureTruncated, wantMessage: true},
		{name: "content full", captureContent: CaptureFull, wantMessage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exporter := &recordingExporter{}
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(&contentScrubbingExporter{
				inner:          exporter,
				captureContent: tc.captureContent,
			})))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

			tracer := provider.Tracer("test")
			_, span := tracer.Start(context.Background(), "native failure")
			err := errors.New("provider rejected " + sentinel + " token=review-secret-value")
			span.RecordError(err, trace.WithStackTrace(true))
			span.SetStatus(codes.Error, err.Error())
			span.End()

			if len(exporter.spans) != 1 {
				t.Fatalf("exported spans = %d, want 1", len(exporter.spans))
			}
			exported := exporter.spans[0]
			if exported.Status().Code != codes.Error {
				t.Fatalf("span status = %v, want ERROR", exported.Status().Code)
			}
			event := findSpanEvent(t, exported, "exception")
			assertEventAttribute(t, event, "exception.type", "*errors.errorString")
			if !tc.wantMessage {
				if exportedTraceContains(exporter.spans, "review-secret-value") {
					t.Fatal("the exported trace carries the unredacted secret from the error")
				}
				assertNoEventAttribute(t, event, "exception.message")
				assertNoEventAttribute(t, event, "exception.stacktrace")
				if got := exported.Status().Description; got != redactedErrorText {
					t.Fatalf("span status description = %q, want %q", got, redactedErrorText)
				}
				return
			}
			wantMessage := "provider rejected " + sentinel + " token=[REDACTED]"
			assertEventAttribute(t, event, "exception.message", wantMessage)
			if got := exported.Status().Description; got != wantMessage {
				t.Fatalf("span status description = %q, want %q", got, wantMessage)
			}
			if exportedTraceContains(exporter.spans, "review-secret-value") {
				t.Fatal("the exported trace carries the unredacted secret from the error")
			}
			assertEventAttributeNonEmpty(t, event, "exception.stacktrace")
		})
	}
}

func assertEventAttributeNonEmpty(t *testing.T, event sdktrace.Event, key string) {
	t.Helper()
	for _, attr := range event.Attributes {
		if string(attr.Key) == key {
			if attr.Value.AsString() == "" {
				t.Fatalf("event %s attribute %s is empty", event.Name, key)
			}
			return
		}
	}
	t.Fatalf("event %s is missing attribute %s in %v", event.Name, key, event.Attributes)
}
