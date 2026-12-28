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
	"fmt"
	"strings"

	"dubbo-admin-ai/security"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Span names and attributes must stay metadata-only and bounded even when a
// model supplies the value (for example a tool name).
const maxSpanStringLen = 128

func safeSpanString(value string) string {
	if value == "" {
		return ""
	}
	value = security.DefaultSanitizer().SanitizeText(value).Value
	if runes := []rune(value); len(runes) > maxSpanStringLen {
		return string(runes[:maxSpanStringLen]) + "..."
	}
	return value
}

func TraceIDFromContext(ctx context.Context) string {
	spanContext := trace.SpanContextFromContext(ctx)
	if !spanContext.IsValid() {
		return ""
	}
	return spanContext.TraceID().String()
}

// NewTracingRegistration returns a complete context-deriving tracing
// registration. Its lifecycle events are intentionally not configurable so a
// partial registration cannot leak a span or end an unrelated parent span.
func NewTracingRegistration(tracer trace.Tracer, _ string) Registration {
	return Registration{
		Events:         AllEvents(),
		Tools:          []string{AllTools},
		CaptureContent: false,
		DerivesContext: true,
		lazyContent:    true,
		Hook:           newTracingHook(tracer, CaptureNone),
	}
}

func newTracingHook(tracer trace.Tracer, captureContent string) Hook {
	return func(ctx context.Context, state State) context.Context {
		if eventStartsSpan(state.Event) {
			attrs := stateAttributes(state)
			ctx, span := tracer.Start(ctx, spanName(state),
				trace.WithSpanKind(spanKind(state.Event)),
				trace.WithAttributes(attrs...),
			)
			if state.Event == EventModelCallStart && span.IsRecording() {
				span.SetAttributes(contextSizeAttributes(state)...)
			}
			return ctx
		}

		span := trace.SpanFromContext(ctx)
		span.SetAttributes(stateAttributes(state)...)
		if state.Error != "" {
			span.RecordError(errors.New("operation failed"))
			span.SetStatus(codes.Error, "operation failed")
		}
		switch state.Event {
		case EventInteractionEnd, EventIterationEnd, EventStageEnd, EventModelCallEnd, EventToolCallEnd:
			span.End()
		default:
			span.AddEvent(string(state.Event))
		}
		return ctx
	}
}

func eventStartsSpan(event Event) bool {
	switch event {
	case EventInteractionStart, EventIterationStart, EventStageStart, EventModelCallStart, EventToolCallStart:
		return true
	default:
		return false
	}
}

func spanName(state State) string {
	switch state.Event {
	case EventInteractionStart:
		return "invoke_agent"
	case EventIterationStart:
		return fmt.Sprintf("agent.iteration %d", state.Iteration)
	case EventStageStart:
		return "agent.stage " + safeSpanString(state.Stage)
	case EventModelCallStart:
		return "chat " + safeSpanString(modelName(state.Model))
	case EventToolCallStart:
		return "execute_tool " + safeSpanString(state.ToolName)
	default:
		return string(state.Event)
	}
}

func spanKind(event Event) trace.SpanKind {
	if event == EventModelCallStart {
		return trace.SpanKindClient
	}
	return trace.SpanKindInternal
}

func stateAttributes(state State) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 14)
	if state.InteractionID != "" {
		attrs = append(attrs, attribute.String("agent.interaction.id", state.InteractionID))
	}
	if state.SessionID != "" {
		attrs = append(attrs,
			attribute.String("gen_ai.conversation.id", state.SessionID),
			attribute.String("session.id", state.SessionID),
		)
	}
	if state.Iteration > 0 {
		attrs = append(attrs, attribute.Int("agent.iteration", state.Iteration))
	}
	if state.Stage != "" {
		attrs = append(attrs, attribute.String("agent.stage", safeSpanString(state.Stage)))
	}
	switch state.Event {
	case EventInteractionStart, EventInteractionEnd:
		attrs = append(attrs, attribute.String("gen_ai.operation.name", "invoke_agent"))
	case EventModelCallStart, EventModelCallEnd:
		attrs = append(attrs, attribute.String("gen_ai.operation.name", "chat"))
		if state.Model != "" {
			attrs = append(attrs, attribute.String("gen_ai.request.model", safeSpanString(modelName(state.Model))))
		}
		if provider := providerName(state.Model); provider != "" {
			attrs = append(attrs, attribute.String("gen_ai.provider.name", safeSpanString(provider)))
		}
	case EventToolCallStart, EventToolCallEnd:
		attrs = append(attrs, attribute.String("gen_ai.operation.name", "execute_tool"))
	}
	if state.Event.toolCall() {
		if state.ToolName != "" {
			attrs = append(attrs, attribute.String("gen_ai.tool.name", safeSpanString(state.ToolName)))
		}
		if state.ToolCallID != "" {
			attrs = append(attrs, attribute.String("gen_ai.tool.call.id", safeSpanString(state.ToolCallID)))
		}
	}
	if state.Degraded {
		attrs = append(attrs, attribute.Bool("agent.degraded", true))
	}
	if state.FallbackUsed {
		attrs = append(attrs, attribute.Bool("agent.fallback.used", true))
	}
	if state.FallbackReason != "" {
		attrs = append(attrs, attribute.String("agent.fallback.reason", safeSpanString(state.FallbackReason)))
	}
	if state.ErrorType != "" {
		attrs = append(attrs, attribute.String("error.type", state.ErrorType))
	}
	if state.EstimatorVersion != "" {
		attrs = append(attrs, attribute.Int("ai.context.estimated_input_tokens", state.EstimatedInputTokens), attribute.String("ai.context.template_ref", state.TemplateRef), attribute.String("ai.context.compiler_version", state.CompilerVersion), attribute.String("ai.context.estimator_version", state.EstimatorVersion))
	}
	if state.Event == EventModelCallEnd && state.InputTokens > 0 {
		attrs = append(attrs, attribute.Int("gen_ai.usage.input_tokens", state.InputTokens))
	}
	if state.Event == EventModelCallEnd && state.OutputTokens > 0 {
		attrs = append(attrs, attribute.Int("gen_ai.usage.output_tokens", state.OutputTokens))
	}
	if state.TotalTokens > 0 {
		attrs = append(attrs, attribute.Int("agent.usage.total_tokens", state.TotalTokens))
	}
	return attrs
}

func contextSizeAttributes(state State) []attribute.KeyValue {
	size, ok := state.ContextSize()
	if !ok {
		return nil
	}
	attrs := []attribute.KeyValue{attribute.Int("agent.context.message_count", size.Messages)}
	if size.JSONBytes >= 0 {
		attrs = append(attrs, attribute.Int("agent.context.json_bytes", size.JSONBytes))
	}
	if size.EstimatedTokens >= 0 {
		attrs = append(attrs, attribute.Int("agent.context.estimated_tokens", size.EstimatedTokens))
	}
	return attrs
}

func providerName(model string) string {
	provider, _, ok := strings.Cut(model, "/")
	if !ok {
		return ""
	}
	return provider
}

func modelName(model string) string {
	_, name, ok := strings.Cut(model, "/")
	if ok {
		return name
	}
	return model
}
