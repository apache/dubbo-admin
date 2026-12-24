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
			wantMessage := "provider rejected " + sentinel + " token=" + secret
			assertEventAttribute(t, exceptionEvent, "exception.message", wantMessage)
			if got := failedSpan.Status().Description; got != wantMessage {
				t.Fatalf("span status description = %q, want %q", got, wantMessage)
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
			wantMessage := "provider rejected " + sentinel + " token=review-secret-value"
			assertEventAttribute(t, event, "exception.message", wantMessage)
			if got := exported.Status().Description; got != wantMessage {
				t.Fatalf("span status description = %q, want %q", got, wantMessage)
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
