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

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type metadataOnlySpanExporter struct {
	next sdktrace.SpanExporter
}

func newMetadataOnlySpanExporter(next sdktrace.SpanExporter) sdktrace.SpanExporter {
	if next == nil {
		panic("hooks: nil span exporter")
	}
	return &metadataOnlySpanExporter{next: next}
}

func (e *metadataOnlySpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	filtered := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, span := range spans {
		filtered[i] = metadataOnlySpan{ReadOnlySpan: span}
	}
	return e.next.ExportSpans(ctx, filtered)
}

func (e *metadataOnlySpanExporter) Shutdown(ctx context.Context) error {
	return e.next.Shutdown(ctx)
}

type metadataOnlySpan struct {
	sdktrace.ReadOnlySpan
}

func (s metadataOnlySpan) Attributes() []attribute.KeyValue {
	return withoutPayloadAttributes(s.ReadOnlySpan.Attributes())
}

func (s metadataOnlySpan) Links() []sdktrace.Link {
	links := s.ReadOnlySpan.Links()
	filtered := make([]sdktrace.Link, len(links))
	for i, link := range links {
		link.Attributes = withoutPayloadAttributes(link.Attributes)
		filtered[i] = link
	}
	return filtered
}

func (s metadataOnlySpan) Events() []sdktrace.Event {
	events := s.ReadOnlySpan.Events()
	filtered := make([]sdktrace.Event, len(events))
	for i, event := range events {
		event.Attributes = withoutPayloadAttributes(event.Attributes)
		filtered[i] = event
	}
	return filtered
}

// Status keeps the error classification while omitting the SDK's error
// description, which contains the error text and may carry tool diagnostics.
func (s metadataOnlySpan) Status() sdktrace.Status {
	status := s.ReadOnlySpan.Status()
	status.Description = ""
	return status
}

func withoutPayloadAttributes(attributes []attribute.KeyValue) []attribute.KeyValue {
	filtered := make([]attribute.KeyValue, 0, len(attributes))
	for _, attr := range attributes {
		switch attr.Key {
		case "genkit:input", "genkit:output", "exception.message", "exception.stacktrace":
			continue
		default:
			filtered = append(filtered, attr)
		}
	}
	return filtered
}
