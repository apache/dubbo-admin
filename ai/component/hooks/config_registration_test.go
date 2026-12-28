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
	"log/slog"
	"strings"
	"testing"

	"dubbo-admin-ai/runtime"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"gopkg.in/yaml.v3"
)

func componentFromHookYAML(t *testing.T, text string) (*Component, error) {
	t.Helper()
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(text), &node); err != nil {
		t.Fatal(err)
	}
	raw, err := HookFactory(node.Content[0])
	if err != nil {
		return nil, err
	}
	c := raw.(*Component)
	return c, c.Validate()
}

func TestConfiguredTracingLifecycle(t *testing.T) {
	oldProvider, oldPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		otel.SetTextMapPropagator(oldPropagator)
	})
	for _, protocol := range []string{ProtocolGRPC, ProtocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			c, err := componentFromHookYAML(t, "hooks: [{name: trace, type: tracing, config: {protocol: '"+protocol+"', sample_ratio: 0}}]")
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Init(runtime.NewRuntime()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := c.Stop(); err != nil {
					t.Errorf("Stop() error: %v", err)
				}
			})
			manager := c.GetActiveManager()
			if c.provider == nil || manager == nil || len(manager.registrations) != 1 {
				t.Fatal("tracing resources were not initialized")
			}
			ctx := manager.Emit(context.Background(), State{Event: EventInteractionStart})
			span := trace.SpanFromContext(ctx)
			if !span.SpanContext().IsValid() || span.IsRecording() {
				t.Fatal("expected an unsampled trace context with sample_ratio: 0")
			}
			manager.Emit(ctx, State{Event: EventInteractionEnd})
		})
	}
}

func TestConfiguredHookSelectionAndLoggingLevel(t *testing.T) {
	var output bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })
	c, err := componentFromHookYAML(t, `hooks:
  - name: tool-failures
    type: logging
    events: [tool_call.error]
    tools: [lookup_service]
    config: {level: warn}
  - name: completed
    type: logging
    events: [interaction.end]
  - name: disabled
    type: logging
    enabled: false
`)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Init(runtime.NewRuntime()); err != nil {
		t.Fatal(err)
	}
	manager := c.GetManager()
	for _, state := range []State{
		{Event: EventToolCallError, ToolName: "other_tool"},
		{Event: EventModelCallEnd},
		{Event: EventToolCallError, ToolName: "lookup_service", Input: "secret-input", Output: "secret-output"},
		{Event: EventInteractionEnd},
	} {
		manager.Emit(context.Background(), state)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two selected events, got %s", output.String())
	}
	if !strings.Contains(lines[0], `"level":"WARN"`) || !strings.Contains(lines[0], `"hook":"tool-failures"`) {
		t.Fatalf("wrong logging config: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"level":"INFO"`) || !strings.Contains(lines[1], `"hook":"completed"`) {
		t.Fatalf("wrong default logging config: %s", lines[1])
	}
	if manager.NeedsContent(EventToolCallError, "lookup_service") || strings.Contains(output.String(), "secret-") {
		t.Fatal("logging unexpectedly captured payloads")
	}
	calls := 0
	if err := manager.Register(Registration{Events: []Event{EventStageStart}, Hook: func(ctx context.Context, _ State) context.Context { calls++; return ctx }}); err != nil {
		t.Fatal(err)
	}
	manager.Emit(context.Background(), State{Event: EventStageStart})
	if calls != 1 {
		t.Fatal("programmatic registration stopped working")
	}
}

func TestConfiguredHooksValidateBeforeInitialization(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"mixed", "hooks: []\nlogging: {enabled: false}", "cannot combine"},
		{"mixed empty legacy", "hooks: []\ntracing: {}", "cannot combine"},
		{"null list", "hooks: null", "sequence"},
		{"unknown hook", "hooks: [{name: custom, type: unknown}]", "unsupported hook type"},
		{"empty name", "hooks: [{name: ' ', type: logging}]", "name"},
		{"duplicate name", "hooks: [{name: log, type: logging}, {name: log, type: logging}]", "duplicate hook name"},
		{"unknown event", "hooks: [{name: log, type: logging, events: [model_call.chunk]}]", "unsupported hook event"},
		{"empty events", "hooks: [{name: log, type: logging, events: []}]", "events"},
		{"duplicate events", "hooks: [{name: log, type: logging, events: [interaction.end, interaction.end]}]", "duplicate event"},
		{"empty tools", "hooks: [{name: log, type: logging, tools: []}]", "tools"},
		{"blank tool", "hooks: [{name: log, type: logging, tools: [' ']}]", "tool"},
		{"duplicate tools", "hooks: [{name: log, type: logging, tools: [x, x]}]", "duplicate tool"},
		{"logging options", "hooks: [{name: log, type: logging, config: {capture_content: full}}]", "capture_content"},
		{"logging level", "hooks: [{name: log, type: logging, config: {level: invalid}}]", "level"},
		{"tracing options", "hooks: [{name: trace, type: tracing, config: {level: info}}]", "level"},
		{"tracing content", "hooks: [{name: trace, type: tracing, config: {capture_content: raw}}]", "capture_content"},
		{"partial tracing", "hooks: [{name: trace, type: tracing, events: [interaction.start, interaction.end]}]", "all lifecycle events"},
		{"tracing tool filter", "hooks: [{name: trace, type: tracing, tools: [lookup]}]", "all tools"},
		{"multiple tracing", "hooks: [{name: trace1, type: tracing}, {name: trace2, type: tracing}]", "one tracing"},
		{"invalid disabled entry", "hooks: [{name: log, type: logging, enabled: false, events: [bad]}]", "unsupported hook event"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := componentFromHookYAML(t, tt.yaml)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
	// Direct Go construction is validated too, before allocating exporters.
	c := NewComponent(Spec{Hooks: []HookSpec{{Name: "bad", Type: "unknown"}}})
	originalManager := c.GetManager()
	if err := c.Init(runtime.NewRuntime()); err == nil {
		t.Fatal("Init accepted an unknown hook type")
	}
	if c.GetManager() != originalManager || c.provider != nil {
		t.Fatal("invalid configuration changed component resources")
	}
}

func TestConfiguredHookDefaultsAndLegacyCompatibility(t *testing.T) {
	for _, input := range []string{"hooks: []", "hooks: [{name: log, type: logging, enabled: false}]", "logging: {enabled: false}\ntracing: {enabled: false}"} {
		c, err := componentFromHookYAML(t, input)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Init(runtime.NewRuntime()); err != nil {
			t.Fatal(err)
		}
		if c.GetActiveManager() != nil {
			t.Fatalf("unexpected active hooks for %s", input)
		}
	}
	for _, input := range []string{"logging: {enabled: true}", "hooks: [{name: logging, type: logging}]"} {
		c, err := componentFromHookYAML(t, input)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Init(runtime.NewRuntime()); err != nil {
			t.Fatal(err)
		}
		regs := c.GetManager().registrations
		if len(regs) != 1 || len(regs[0].events) != len(AllEvents()) || !regs[0].allTools {
			t.Fatalf("wrong defaults for %s: %+v", input, regs)
		}
	}
	c, err := componentFromHookYAML(t, "hooks: [{name: trace, type: tracing, config: {sample_ratio: 0}}]")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := c.spec.normalizedHooks()
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].tracing.SampleRatio != 0 || entries[0].tracing.ServiceName != "dubbo-admin-ai" || entries[0].tracing.CaptureContent != CaptureNone || entries[0].tracing.CaptureReasoning != CaptureNone {
		t.Fatalf("wrong tracing defaults: %+v", entries[0].tracing)
	}
}

// TestTracingDefaultsKeepSpansAndUsageWithoutContentMarkers pins the shipped
// security default: enabling tracing while omitting capture fields, or setting
// capture_content: none explicitly, keeps the complete 15-span tree and token
// usage but exports no prompt, tool argument/result, or reasoning marker.
func TestTracingDefaultsKeepSpansAndUsageWithoutContentMarkers(t *testing.T) {
	const (
		promptMarker     = "DEFAULT_TRACE_PROMPT_MARKER"
		toolArgMarker    = "DEFAULT_TRACE_TOOL_ARG_MARKER"
		toolResultMarker = "DEFAULT_TRACE_TOOL_RESULT_MARKER"
		reasoningMarker  = "DEFAULT_TRACE_REASONING_MARKER"
	)
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{
			name: "omitted capture fields",
			yaml: "hooks: [{name: trace, type: tracing, config: {sample_ratio: 1}}]",
		},
		{
			name: "explicit capture none",
			yaml: "hooks: [{name: trace, type: tracing, config: {sample_ratio: 1, capture_content: none}}]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := componentFromHookYAML(t, tc.yaml)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := c.spec.normalizedHooks()
			if err != nil {
				t.Fatal(err)
			}
			spec := entries[0].tracing
			if spec.captureContentPolicy() != CaptureNone || spec.captureReasoningPolicy() != CaptureNone {
				t.Fatalf("tracing capture policies = %q/%q, want none/none", spec.captureContentPolicy(), spec.captureReasoningPolicy())
			}

			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			manager := testManager()
			registration := NewTracingRegistration(provider.Tracer("default-policy"), spec.captureContentPolicy())
			registration.CaptureReasoning = spec.captureReasoningPolicy()
			if err := manager.Register(registration); err != nil {
				t.Fatal(err)
			}

			messages := func(marker string) any {
				return []map[string]any{{
					"role": "assistant",
					"parts": []map[string]any{
						{"type": "reasoning", "content": reasoningMarker},
						{"type": "text", "content": marker},
					},
				}}
			}
			interactionCtx := manager.Emit(context.Background(), State{
				Event: EventInteractionStart, InteractionID: "interaction", SessionID: "session",
			})
			for i := 1; i <= 4; i++ {
				iterCtx := manager.Emit(interactionCtx, State{
					Event: EventIterationStart, InteractionID: "interaction", SessionID: "session", Iteration: i,
				})
				stageCtx := manager.Emit(iterCtx, State{
					Event: EventStageStart, InteractionID: "interaction", SessionID: "session", Iteration: i, Stage: "reasonAct",
				})
				modelStart := State{
					Event: EventModelCallStart, InteractionID: "interaction", SessionID: "session",
					Iteration: i, Stage: "reasonAct", Model: "test/model",
				}.WithInputContent(func() any { return messages(promptMarker) })
				modelCtx := manager.Emit(stageCtx, modelStart)
				modelEnd := State{
					Event: EventModelCallEnd, InteractionID: "interaction", SessionID: "session",
					Iteration: i, Stage: "reasonAct", Model: "test/model",
					InputTokens: 5, OutputTokens: 2, TotalTokens: 7, UsagePresent: true,
				}.WithOutputContent(func() any { return messages(promptMarker) })
				manager.Emit(modelCtx, modelEnd)
				if i <= 2 {
					toolStart := State{
						Event: EventToolCallStart, InteractionID: "interaction", SessionID: "session",
						Iteration: i, Stage: "reasonAct", Model: "test/model",
						ToolName: "lookup", ToolCallID: "call-1",
					}.WithInputContent(func() any {
						return map[string]any{"argument": toolArgMarker}
					})
					toolCtx := manager.Emit(stageCtx, toolStart)
					toolEnd := State{
						Event: EventToolCallEnd, InteractionID: "interaction", SessionID: "session",
						Iteration: i, Stage: "reasonAct", Model: "test/model",
						ToolName: "lookup", ToolCallID: "call-1",
					}.WithOutputContent(func() any {
						return map[string]any{"result": toolResultMarker}
					})
					manager.Emit(toolCtx, toolEnd)
				}
				manager.Emit(stageCtx, State{
					Event: EventStageEnd, InteractionID: "interaction", SessionID: "session", Iteration: i, Stage: "reasonAct",
				})
				manager.Emit(iterCtx, State{
					Event: EventIterationEnd, InteractionID: "interaction", SessionID: "session", Iteration: i,
				})
			}
			manager.Emit(interactionCtx, State{
				Event: EventInteractionEnd, InteractionID: "interaction", SessionID: "session",
				InputTokens: 34, OutputTokens: 10, TotalTokens: 44, UsagePresent: true,
			})

			spans := recorder.Ended()
			if len(spans) != 15 {
				t.Fatalf("ended spans = %d, want 15", len(spans))
			}
			var root sdktrace.ReadOnlySpan
			modelSpans := 0
			for _, span := range spans {
				if span.Name() == "invoke_agent "+AgentName {
					root = span
				}
				if span.Name() == "chat model" {
					modelSpans++
				}
			}
			if root == nil {
				t.Fatal("missing invoke_agent root span")
			}
			assertSpanIntAttribute(t, root.Attributes(), "gen_ai.usage.input_tokens", 34)
			assertSpanIntAttribute(t, root.Attributes(), "gen_ai.usage.output_tokens", 10)
			if modelSpans != 4 {
				t.Fatalf("model spans = %d, want 4", modelSpans)
			}
			// Span relationships stay intact: the stages are nested under their
			// iterations and the models/tools under the stages.
			var rootSpanID trace.SpanID
			rootSpanID = root.SpanContext().SpanID()
			for _, span := range spans {
				if span.Name() == "agent.iteration 1" && span.Parent().SpanID() != rootSpanID {
					t.Fatal("iteration span is not a child of the root span")
				}
			}
			for _, marker := range []string{promptMarker, toolArgMarker, toolResultMarker, reasoningMarker} {
				if exportedTraceContains(spans, marker) {
					t.Fatalf("trace leaked content marker %q under the default policy", marker)
				}
			}
			for _, span := range spans {
				for _, attr := range span.Attributes() {
					switch string(attr.Key) {
					case "gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.tool.call.arguments", "gen_ai.tool.call.result":
						t.Fatalf("default trace exported content attribute %s", attr.Key)
					}
				}
			}
		})
	}
}
