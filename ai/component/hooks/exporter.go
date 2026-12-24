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

	"github.com/firebase/genkit/go/ai"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The attributes Genkit writes on the spans of its own actions. Genkit
// serializes the request and the response of a model call into them, so they
// carry the same content the capture policy governs.
const (
	genkitInputAttribute  = "genkit:input"
	genkitOutputAttribute = "genkit:output"
	genkitPathAttribute   = "genkit:path"
)

// The fields OpenTelemetry fills when an error is recorded on a span. Genkit
// calls RecordError and SetStatus with the raw error, which can echo request
// fragments or business strings, so the capture policy governs them too.
const (
	exceptionMessageAttribute    = "exception.message"
	exceptionStacktraceAttribute = "exception.stacktrace"
)

// contentScrubbingExporter applies the capture policy to the content
// attributes that Genkit writes on its own spans, and to the error text it
// attaches to native exception events and span status descriptions.
//
// The tracing hook is not the only writer of a trace. Genkit records the
// request and the response of every model call on the span of its own action,
// and those attributes bypass the hook: the Manager never sees them, so
// neither the content policy nor the reasoning policy is applied to them.
// Genkit also records the raw error on its failing spans through the standard
// OpenTelemetry error path, which the hook does not see either. Scrubbing them
// at the export boundary is what makes the policies hold for the whole trace
// instead of for the part of it the hook owns.
//
// Only the Genkit content attributes, the exception message and stack trace,
// and the status description are touched. The attributes the hook writes —
// gen_ai.input.messages, gen_ai.output.messages and the rest — are already
// governed by the policies.
type contentScrubbingExporter struct {
	inner            sdktrace.SpanExporter
	captureContent   string
	captureReasoning string
	// dropGenkitSpans removes the spans Genkit opens for its own actions.
	dropGenkitSpans bool
}

// ExportSpans scrubs the Genkit content attributes, exception event text and
// status description of the batch and hands the batch to the wrapped exporter.
//
// The spans are copied before they are rewritten, because a recorded span is
// read-only. The SDK's own span snapshot is used for the copy: it carries
// every field a recorded span exposes, so the exported batch stays
// faithful.
func (e *contentScrubbingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	stubs := tracetest.SpanStubsFromReadOnlySpans(spans)
	kept := stubs[:0]
	for i := range stubs {
		if e.dropGenkitSpans && isGenkitActionSpan(stubs[i].Attributes) {
			continue
		}
		stubs[i].Attributes = e.scrubAttributes(stubs[i].Attributes)
		stubs[i].Events = e.scrubEvents(stubs[i].Events)
		stubs[i].Status = e.scrubStatus(stubs[i].Status)
		kept = append(kept, stubs[i])
	}
	return e.inner.ExportSpans(ctx, kept.Snapshots())
}

// isGenkitActionSpan reports whether a span was opened by Genkit for one of
// its own actions. Every such span carries genkit:path; the spans the hook
// opens never do. They repeat what the hook spans already say, in a shape the
// semantic conventions do not describe, so a deployment can drop them to keep
// the trace tree readable.
func isGenkitActionSpan(attrs []attribute.KeyValue) bool {
	for _, attr := range attrs {
		if string(attr.Key) == genkitPathAttribute {
			return true
		}
	}
	return false
}

// Shutdown shuts the wrapped exporter down.
func (e *contentScrubbingExporter) Shutdown(ctx context.Context) error {
	return e.inner.Shutdown(ctx)
}

// truncate shortens a captured Genkit document when the policy asks for a
// truncated payload. The document is the same one the hook path shortens, so
// both paths keep the same budget.
//
// Reserved until capture_content is unlocked: capture_content is fixed to
// none today, so this function keeps every document. It is kept and tested
// for the controlled content channel that ADR 0002 defers.
func (e *contentScrubbingExporter) truncate(document string, key string) string {
	if e.captureContent != CaptureTruncated || len(document) <= truncatedContentLimit {
		return document
	}
	return truncateSemanticJSON(document, key)
}

// scrubAttributes applies the capture policy to the Genkit content attributes
// of a span and leaves every other attribute untouched.
//
// Reserved until capture_content is unlocked: TracingSpec.validate fixes
// capture_content to none today, so the Genkit content attributes are always
// dropped by the first branch and the reasoning scrubbing and truncation below
// it are unreachable in a valid configuration. They stay implemented and
// tested for the controlled content channel that ADR 0002 defers.
func (e *contentScrubbingExporter) scrubAttributes(attrs []attribute.KeyValue) []attribute.KeyValue {
	scrubbed := make([]attribute.KeyValue, 0, len(attrs))
	for _, attr := range attrs {
		key := string(attr.Key)
		if key != genkitInputAttribute && key != genkitOutputAttribute {
			scrubbed = append(scrubbed, attr)
			continue
		}
		if e.captureContent == CaptureNone {
			continue
		}
		if attr.Value.Type() != attribute.STRING {
			// Genkit writes the attributes as strings. An attribute of another
			// type was not written by Genkit, so it is left as it is.
			scrubbed = append(scrubbed, attr)
			continue
		}
		switch key {
		case genkitInputAttribute:
			scrubbed = append(scrubbed, attribute.String(string(attr.Key), e.truncate(scrubGenkitRequest(attr.Value.AsString(), e.captureReasoning), key)))
		case genkitOutputAttribute:
			scrubbed = append(scrubbed, attribute.String(string(attr.Key), e.truncate(scrubGenkitResponse(attr.Value.AsString(), e.captureReasoning), key)))
		}
	}
	return scrubbed
}

// scrubEvents applies the capture policy to the exception message and stack
// trace of a span's events, keeping the low-cardinality exception.type that
// classifies the failure for diagnostics.
func (e *contentScrubbingExporter) scrubEvents(events []sdktrace.Event) []sdktrace.Event {
	if len(events) == 0 {
		return events
	}
	scrubbed := make([]sdktrace.Event, len(events))
	copy(scrubbed, events)
	for i := range scrubbed {
		scrubbed[i].Attributes = e.scrubEventAttributes(scrubbed[i].Attributes)
	}
	return scrubbed
}

func (e *contentScrubbingExporter) scrubEventAttributes(attrs []attribute.KeyValue) []attribute.KeyValue {
	scrubbed := make([]attribute.KeyValue, 0, len(attrs))
	for _, attr := range attrs {
		key := string(attr.Key)
		if key != exceptionMessageAttribute && key != exceptionStacktraceAttribute {
			scrubbed = append(scrubbed, attr)
			continue
		}
		if e.captureContent == CaptureNone {
			continue
		}
		if attr.Value.Type() != attribute.STRING {
			scrubbed = append(scrubbed, attr)
			continue
		}
		scrubbed = append(scrubbed, attribute.String(key, safeSpanString(attr.Value.AsString())))
	}
	return scrubbed
}

// scrubStatus applies the capture policy to the span status description.
// Under capture_content=none the raw error text Genkit passes to SetStatus is
// replaced with the same redacted description the hook uses; the status code
// stays Error and the exception event keeps the error classification.
func (e *contentScrubbingExporter) scrubStatus(status sdktrace.Status) sdktrace.Status {
	if status.Description == "" {
		return status
	}
	if e.captureContent == CaptureNone {
		status.Description = redactedErrorText
		return status
	}
	status.Description = safeSpanString(status.Description)
	return status
}

// scrubGenkitRequest applies the reasoning policy to a serialized Genkit model
// request.
//
// The document is the serialization of ai.ModelRequest, so the reasoning parts
// are found with Genkit's own types instead of a hand-written guess at its
// JSON shape. A document that does not parse is returned unchanged: a parsing
// failure must never drop captured content.
//
// Reserved until capture_content is unlocked; see scrubAttributes.
func scrubGenkitRequest(document string, policy string) string {
	if policy == CaptureFull {
		return document
	}
	var request ai.ModelRequest
	if err := json.Unmarshal([]byte(document), &request); err != nil {
		return document
	}
	changed := false
	for _, message := range request.Messages {
		if message == nil {
			continue
		}
		content, partsChanged := scrubGenkitParts(message.Content, policy)
		if partsChanged {
			message.Content = content
			changed = true
		}
	}
	if !changed {
		return document
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return document
	}
	return string(encoded)
}

// scrubGenkitResponse applies the reasoning policy to a serialized Genkit model
// response.
//
// Reserved until capture_content is unlocked; see scrubAttributes.
func scrubGenkitResponse(document string, policy string) string {
	if policy == CaptureFull {
		return document
	}
	var response ai.ModelResponse
	if err := json.Unmarshal([]byte(document), &response); err != nil {
		return document
	}
	if response.Message == nil {
		return document
	}
	content, changed := scrubGenkitParts(response.Message.Content, policy)
	if !changed {
		return document
	}
	response.Message.Content = content
	encoded, err := json.Marshal(response)
	if err != nil {
		return document
	}
	return string(encoded)
}

// scrubGenkitParts applies the reasoning policy to the parts of a Genkit
// message and reports whether the message was changed.
//
// A reasoning part is a part of Genkit's own reasoning kind. Under the none
// policy it is removed, and a message that held nothing else gets the same
// placeholder the hook uses, so a reader does not mistake it for a message
// without content. Under the truncated policy the part is kept and its text
// is shortened.
func scrubGenkitParts(parts []*ai.Part, policy string) ([]*ai.Part, bool) {
	kept := make([]*ai.Part, 0, len(parts))
	changed := false
	for _, part := range parts {
		if part == nil || part.Kind != ai.PartReasoning {
			kept = append(kept, part)
			continue
		}
		changed = true
		if policy == CaptureTruncated {
			part.Text, _ = truncateReasoningString(part.Text)
			kept = append(kept, part)
		}
	}
	if changed && len(kept) == 0 {
		kept = append(kept, ai.NewTextPart(reasoningOmittedText))
	}
	return kept, changed
}
