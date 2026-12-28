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
	"strings"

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
func (e *contentScrubbingExporter) truncate(document string, key string) string {
	if e.captureContent != CaptureTruncated || len(document) <= truncatedContentLimit {
		return document
	}
	return truncateSemanticJSON(document, key)
}

// scrubAttributes applies the capture policy to the Genkit content attributes
// of a span and leaves every other attribute untouched.
//
// Under capture_content: none the Genkit content attributes are dropped.
// Otherwise the reasoning parts are filtered or truncated according to
// capture_reasoning and, for capture_content: truncated, the payload is
// shortened to the same budget the hook path uses.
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
		value := attr.Value.AsString()
		var (
			cleaned string
			ok      bool
		)
		switch key {
		case genkitInputAttribute:
			cleaned, ok = scrubGenkitRequestChecked(value, e.captureReasoning)
		case genkitOutputAttribute:
			cleaned, ok = scrubGenkitResponseChecked(value, e.captureReasoning)
		}
		if !ok {
			// The payload could not be inspected or rewritten while a
			// reasoning/truncation policy required filtering. The OTel SDK can
			// truncate an attribute before exporters see it (for example
			// OTEL_SPAN_ATTRIBUTE_VALUE_LENGTH_LIMIT=1024), producing an
			// unparsable JSON prefix; dropping it fails closed instead of
			// exporting reasoning content past the capture budget.
			continue
		}
		scrubbed = append(scrubbed, attribute.String(string(attr.Key), e.truncate(cleaned, key)))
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
// The payload is a JSON object whose top-level "messages" array holds the
// Genkit messages. The document is rewritten through generic JSON values so
// every field the hooks package does not model is preserved.
func scrubGenkitRequest(document string, policy string) string {
	scrubbed, _ := scrubGenkitRequestChecked(document, policy)
	return scrubbed
}

// scrubGenkitResponse applies the reasoning policy to a serialized Genkit model
// response or generation payload.
//
// A ModelResponse carries its content in a singular top-level "message"
// object, while other payloads, such as *ai.GenerateActionOptions, carry a
// top-level "messages" array. Both shapes are scrubbed, and every other field
// (including unknown ones) is preserved.
func scrubGenkitResponse(document string, policy string) string {
	scrubbed, _ := scrubGenkitResponseChecked(document, policy)
	return scrubbed
}

func scrubGenkitRequestChecked(document string, policy string) (string, bool) {
	return scrubGenkitPayload(document, policy, false)
}

func scrubGenkitResponseChecked(document string, policy string) (string, bool) {
	return scrubGenkitPayload(document, policy, true)
}

// scrubGenkitPayload rewrites the Genkit reasoning parts of a serialized
// payload according to policy and reports whether the document is safe to
// export. A document that cannot be decoded or rewritten while a policy
// requires inspection reports false so the exporter fails closed.
//
// The payload is decoded into generic JSON values with number literals kept
// verbatim, so fields the hooks package does not model survive the rewrite and
// large identifiers do not lose precision. A reasoning part is a part whose
// "reasoning" string is non-empty, which is how Genkit serializes
// ai.PartReasoning. Under CaptureNone the part is removed and a message that
// held nothing else gets the same placeholder the hook path uses; under
// CaptureTruncated the part is kept with a shortened reasoning string.
func scrubGenkitPayload(document string, policy string, scrubResponseMessage bool) (string, bool) {
	if policy == CaptureFull {
		return document, true
	}
	decoder := json.NewDecoder(strings.NewReader(document))
	decoder.UseNumber()
	var payload any
	if err := decoder.Decode(&payload); err != nil {
		return document, false
	}
	if decoder.More() {
		return document, false
	}
	object, ok := payload.(map[string]any)
	if !ok {
		return document, false
	}
	changed := false
	if scrubResponseMessage {
		if message, ok := object["message"].(map[string]any); ok {
			if scrubGenkitJSONMessage(message, policy) {
				changed = true
			}
		}
	}
	if messages, ok := object["messages"].([]any); ok {
		for _, item := range messages {
			message, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if scrubGenkitJSONMessage(message, policy) {
				changed = true
			}
		}
	}
	if !changed {
		return document, true
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return document, false
	}
	return string(encoded), true
}

// scrubGenkitJSONMessage applies the reasoning policy to the content parts of
// one decoded Genkit message and reports whether it changed. Every other field
// of the message and every non-reasoning part is left as it is.
func scrubGenkitJSONMessage(message map[string]any, policy string) bool {
	parts, ok := message["content"].([]any)
	if !ok {
		return false
	}
	kept := make([]any, 0, len(parts))
	changed := false
	for _, item := range parts {
		part, ok := item.(map[string]any)
		if !ok {
			kept = append(kept, item)
			continue
		}
		reasoning, ok := part["reasoning"].(string)
		if !ok || reasoning == "" {
			kept = append(kept, item)
			continue
		}
		changed = true
		if policy == CaptureTruncated {
			if truncated, shortened := truncateReasoningString(reasoning); shortened {
				part["reasoning"] = truncated
			}
			kept = append(kept, part)
		}
	}
	if !changed {
		return false
	}
	if len(kept) == 0 {
		kept = append(kept, map[string]any{"text": reasoningOmittedText})
	}
	message["content"] = kept
	return true
}
