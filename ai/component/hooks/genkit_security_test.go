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
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"dubbo-admin-ai/security"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type genkitSinkProbe struct {
	logs     *bytes.Buffer
	exporter *tracetest.InMemoryExporter
	provider *sdktrace.TracerProvider
}

func newGenkitSinkProbe(t *testing.T) *genkitSinkProbe {
	t.Helper()
	logs := &bytes.Buffer{}
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(security.NewRedactingHandler(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))))

	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(
		sdktrace.NewSimpleSpanProcessor(newMetadataOnlySpanExporter(exporter)),
	))
	previousProvider := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		_ = provider.Shutdown(context.Background())
		otel.SetTracerProvider(previousProvider)
		slog.SetDefault(previousLogger)
	})
	return &genkitSinkProbe{logs: logs, exporter: exporter, provider: provider}
}

func TestGenkitToolPayloadsStayOutOfConfiguredTraceAndDebugSinks(t *testing.T) {
	const inputSecret = "genkit-tool-input-payload"
	const outputSecret = "genkit-tool-output-payload"
	probe := newGenkitSinkProbe(t)

	registry := genkit.Init(context.Background())
	tool := genkit.DefineTool(registry, "payload_probe", "payload probe",
		func(_ *ai.ToolContext, input map[string]any) (map[string]any, error) {
			return map[string]any{"echo": input["payload"], "result": outputSecret}, nil
		})
	if _, err := tool.RunRaw(context.Background(), map[string]any{"payload": inputSecret}); err != nil {
		t.Fatal(err)
	}
	if err := probe.provider.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}

	spans := probe.exporter.GetSpans()
	if len(spans) == 0 {
		t.Fatal("Genkit tool emitted no spans")
	}
	if !assertGenkitSpansSafe(t, spans, inputSecret, outputSecret) {
		t.Fatal("metadata-only exporter removed Genkit operational metadata")
	}
	logs := probe.logs.String()
	if !strings.Contains(logs, "Action.Run") {
		t.Fatalf("Genkit Debug action log was not exercised: %s", logs)
	}
	if strings.Contains(logs, inputSecret) || strings.Contains(logs, outputSecret) {
		t.Fatalf("Genkit Debug log leaked tool payloads: %s", logs)
	}
	if strings.Contains(logs, `"input":`) || strings.Contains(logs, `"output":`) {
		t.Fatalf("Genkit content attributes were retained: %s", logs)
	}
}

func TestGenkitToolErrorPayloadsStayOutOfConfiguredTraceAndDebugSinks(t *testing.T) {
	const inputSecret = "genkit-tool-failed-input-payload"
	const diagnostic = "genkit-tool-failed-upstream-diagnostic"
	probe := newGenkitSinkProbe(t)

	registry := genkit.Init(context.Background())
	tool := genkit.DefineTool(registry, "failing_payload_probe", "failing payload probe",
		func(_ *ai.ToolContext, input map[string]any) (map[string]any, error) {
			return nil, fmt.Errorf("upstream diagnosed %v: %s", input["payload"], diagnostic)
		})
	if _, err := tool.RunRaw(context.Background(), map[string]any{"payload": inputSecret}); err == nil {
		t.Fatal("failing tool unexpectedly succeeded")
	}
	if err := probe.provider.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}

	spans := probe.exporter.GetSpans()
	if len(spans) == 0 {
		t.Fatal("Genkit failing tool emitted no spans")
	}
	if !assertGenkitSpansSafe(t, spans, inputSecret, diagnostic) {
		t.Fatal("metadata-only exporter removed Genkit operational metadata")
	}
	errorStatusFound := false
	for _, span := range spans {
		if span.Status.Code == codes.Error {
			errorStatusFound = true
			if span.Status.Description != "" {
				t.Fatalf("span %q retained error status description: %q", span.Name, span.Status.Description)
			}
		}
	}
	if !errorStatusFound {
		t.Fatal("failing Genkit tool did not record an error span status")
	}
	logs := probe.logs.String()
	if !strings.Contains(logs, "Action.Run") {
		t.Fatalf("Genkit Debug action log was not exercised: %s", logs)
	}
	if strings.Contains(logs, inputSecret) || strings.Contains(logs, diagnostic) {
		t.Fatalf("Genkit Debug log leaked failed tool payload: %s", logs)
	}
	if strings.Contains(logs, `"input":`) || strings.Contains(logs, `"output":`) || strings.Contains(logs, `"err":`) {
		t.Fatalf("Genkit content attributes were retained: %s", logs)
	}
	if !strings.Contains(logs, `"err_type":`) {
		t.Fatalf("Genkit Debug error log omitted error type metadata: %s", logs)
	}
}

func assertGenkitSpansSafe(t *testing.T, spans tracetest.SpanStubs, secrets ...string) bool {
	t.Helper()
	metadataFound := false
	for _, span := range spans {
		assertNoGenkitPayload(t, span.Name, span.Attributes, secrets...)
		for _, link := range span.Links {
			assertNoGenkitPayload(t, span.Name, link.Attributes, secrets...)
		}
		for _, event := range span.Events {
			assertNoGenkitPayload(t, span.Name, event.Attributes, secrets...)
		}
		if span.Status.Description != "" {
			t.Fatalf("span %q retained error status description: %q", span.Name, span.Status.Description)
		}
		for _, attr := range span.Attributes {
			if attr.Key == "genkit:name" {
				metadataFound = true
			}
		}
	}
	return metadataFound
}

func assertNoGenkitPayload(t *testing.T, spanName string, attributes []attribute.KeyValue, secrets ...string) {
	t.Helper()
	for _, attr := range attributes {
		switch attr.Key {
		case "genkit:input", "genkit:output", "exception.message", "exception.stacktrace":
			t.Fatalf("span %q retained payload attribute %s", spanName, attr.Key)
		}
		for _, secret := range secrets {
			if strings.Contains(attr.Value.Emit(), secret) {
				t.Fatalf("span %q leaked a tool payload", spanName)
			}
		}
	}
}
