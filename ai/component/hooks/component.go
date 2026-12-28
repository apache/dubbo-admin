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
	"log/slog"
	"sync"
	"time"

	"dubbo-admin-ai/runtime"
	conversationstore "dubbo-admin-ai/store"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type LoggingSpec struct {
	Enabled bool `yaml:"enabled"`
}

const (
	CaptureNone      = "none"
	CaptureTruncated = "truncated"
	CaptureFull      = "full"
	// GenkitSpansKeep exports the spans Genkit opens for its own actions;
	// GenkitSpansDrop removes them.
	GenkitSpansKeep = "keep"
	GenkitSpansDrop = "drop"
	ProtocolGRPC    = "grpc"
	ProtocolHTTP    = "http/protobuf"
)

type TracingSpec struct {
	Enabled          bool    `yaml:"enabled"`
	Protocol         string  `yaml:"protocol"`
	ServiceName      string  `yaml:"service_name"`
	SampleRatio      float64 `yaml:"sample_ratio"`
	CaptureContent   string  `yaml:"capture_content"`
	CaptureReasoning string  `yaml:"capture_reasoning"`
	GenkitSpans      string  `yaml:"genkit_spans"`
}

type Component struct {
	instanceName string
	spec         Spec
	manager      *Manager
	provider     *sdktrace.TracerProvider
	usageStore   conversationstore.UsageAuditStore
	usageOptions UsageAuditOptions
	usageMu      sync.RWMutex
	usageWriter  *usageAuditWriter
	initialized  bool
}

type tracerProviderLifecycle interface {
	ForceFlush(context.Context) error
	Shutdown(context.Context) error
}

func NewComponent(spec Spec) *Component {
	return &Component{spec: spec, manager: NewManager(nil), usageOptions: DefaultUsageAuditOptions()}
}

func (c *Component) Name() string {
	if c.instanceName != "" {
		return c.instanceName
	}
	return "hooks"
}

func (c *Component) SetName(name string) { c.instanceName = name }

func (c *Component) Validate() error {
	_, err := c.spec.normalizedHooks()
	return err
}

func (s TracingSpec) validate() error {
	if s.ServiceName == "" {
		return fmt.Errorf("tracing service_name is required")
	}
	if s.SampleRatio < 0 || s.SampleRatio > 1 {
		return fmt.Errorf("tracing sample_ratio must be between 0 and 1")
	}
	switch s.exportProtocol() {
	case ProtocolGRPC, ProtocolHTTP:
	default:
		return fmt.Errorf("tracing protocol must be %q or %q", ProtocolGRPC, ProtocolHTTP)
	}
	// capture_content accepts none, truncated and full. The shipped
	// configuration defaults to none; content capture is an explicit opt-in.
	switch s.captureContentPolicy() {
	case CaptureNone, CaptureTruncated, CaptureFull:
	default:
		return fmt.Errorf("tracing capture_content must be one of %q, %q, or %q", CaptureNone, CaptureTruncated, CaptureFull)
	}
	switch s.captureReasoningPolicy() {
	case CaptureNone, CaptureTruncated, CaptureFull:
	default:
		return fmt.Errorf("tracing capture_reasoning must be one of %q, %q, or %q", CaptureNone, CaptureTruncated, CaptureFull)
	}
	switch s.genkitSpansPolicy() {
	case GenkitSpansKeep, GenkitSpansDrop:
	default:
		return fmt.Errorf("tracing genkit_spans must be %q or %q", GenkitSpansKeep, GenkitSpansDrop)
	}
	return nil
}

// genkitSpansPolicy returns whether the spans Genkit opens for its own
// actions are exported. An unset value keeps them.
func (s TracingSpec) genkitSpansPolicy() string {
	if s.GenkitSpans == "" {
		return GenkitSpansKeep
	}
	return s.GenkitSpans
}

// captureContentPolicy returns the configured content capture policy. An
// unset value defaults to CaptureNone so content is never exported unless the
// operator explicitly opts in.
func (s TracingSpec) captureContentPolicy() string {
	if s.CaptureContent == "" {
		return CaptureNone
	}
	return s.CaptureContent
}

// captureReasoningPolicy returns the configured reasoning capture policy.
// An unset value defaults to CaptureNone so reasoning content is never
// exported unless the operator explicitly opts in.
func (s TracingSpec) captureReasoningPolicy() string {
	if s.CaptureReasoning == "" {
		return CaptureNone
	}
	return s.CaptureReasoning
}

func (c *Component) Init(rt *runtime.Runtime) error {
	if rt == nil {
		return fmt.Errorf("runtime is required")
	}
	entries, err := c.spec.normalizedHooks()
	if err != nil {
		return err
	}
	c.manager = NewManager(rt.GetLogger())
	if c.usageStore == nil {
		if memoryComponent, err := rt.GetComponent("memory"); err == nil {
			if provider, ok := memoryComponent.(interface {
				GetStore() (conversationstore.Store, error)
			}); ok {
				if store, storeErr := provider.GetStore(); storeErr == nil {
					if usageStore, ok := store.(conversationstore.UsageAuditStore); ok {
						c.usageStore = usageStore
					}
				}
			}
		}
	}
	if c.usageStore != nil {
		c.usageWriter = newUsageAuditWriter(c.usageStore, rt.GetLogger(), usageAuditQueueSize)
		if err := c.manager.Register(newAsyncUsageAuditRegistration(c.usageWriter, rt.GetLogger(), c.usageAuditSnapshot)); err != nil {
			return fmt.Errorf("register usage and audit hook: %w", err)
		}
	}
	c.initialized = true
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	for _, entry := range entries {
		if !entry.enabled {
			continue
		}
		switch entry.kind {
		case "logging":
			if err := c.manager.Register(Registration{
				Events: entry.events, Tools: entry.tools,
				Hook: newLoggingHook(rt.GetLogger().With("hook", entry.name), entry.level),
			}); err != nil {
				return fmt.Errorf("register logging hook %q: %w", entry.name, err)
			}
		case "tracing":
			if err := c.initTracing(rt, entry.tracing); err != nil {
				return fmt.Errorf("register tracing hook %q: %w", entry.name, err)
			}
		}
	}
	if c.usageWriter != nil {
		c.usageWriter.Start()
	}
	return nil
}

func (c *Component) initTracing(rt *runtime.Runtime, spec TracingSpec) error {
	captureContent := spec.captureContentPolicy()
	// With capture_content: none no content reaches the spans, and the models
	// component resolves the reasoning policy to none because the tracing
	// registration does not capture content. capture_reasoning is still a
	// valid configuration axis, but it has no effect in that combination, so
	// say so at startup instead of letting the operator believe the reasoning
	// is being captured.
	if captureContent == CaptureNone && spec.captureReasoningPolicy() != CaptureNone {
		rt.GetLogger().Warn("tracing capture_reasoning has no effect while capture_content is none",
			"capture_reasoning", spec.captureReasoningPolicy(), "capture_content", captureContent)
	}
	exporter, err := newTraceExporter(rt.GetContext(), spec.exportProtocol())
	if err != nil {
		return fmt.Errorf("create OTLP trace exporter: %w", err)
	}
	// Genkit records the request and the response of a model call on the span
	// of its own action, and those attributes never reach the Manager. The
	// exporter applies the capture policies to them, so the policies hold for
	// the whole trace.
	scrubbing := &contentScrubbingExporter{
		inner:            exporter,
		captureContent:   captureContent,
		captureReasoning: spec.captureReasoningPolicy(),
		dropGenkitSpans:  spec.genkitSpansPolicy() == GenkitSpansDrop,
	}
	// An explicit content capture policy opts into the configured diagnostic
	// content. With the default none policy the metadata-only exporter adds
	// defense in depth over the scrubbing exporter, matching the baseline
	// sensitive-data boundary even if a new Genkit attribute is introduced.
	var exported sdktrace.SpanExporter = scrubbing
	if captureContent == CaptureNone {
		exported = newMetadataOnlySpanExporter(scrubbing)
	}
	res := resource.NewSchemaless(attribute.String("service.name", spec.ServiceName))
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exported), sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(spec.SampleRatio))),
	)
	registration := NewTracingRegistration(provider.Tracer("dubbo-admin-ai/hooks"), captureContent)
	registration.CaptureReasoning = spec.captureReasoningPolicy()
	if err := c.manager.Register(registration); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return errors.Join(err, provider.Shutdown(ctx))
	}
	c.provider = provider
	otel.SetTracerProvider(provider)
	return nil
}

func (s TracingSpec) exportProtocol() string {
	if s.Protocol == "" {
		return ProtocolGRPC
	}
	return s.Protocol
}

func newTraceExporter(ctx context.Context, protocol string) (sdktrace.SpanExporter, error) {
	switch protocol {
	case ProtocolGRPC:
		return otlptracegrpc.New(ctx)
	case ProtocolHTTP:
		return otlptracehttp.New(ctx)
	default:
		return nil, fmt.Errorf("unsupported OTLP trace protocol %q", protocol)
	}
}

func (c *Component) Start() error { return nil }

func (c *Component) Stop() error {
	var errs []error
	if c.usageWriter != nil {
		c.usageWriter.Close()
	}
	if c.provider != nil {
		errs = append(errs, stopTracerProvider(c.provider, 5*time.Second))
	}
	return errors.Join(errs...)
}

// FlushUsageAudit waits for queued metadata writes to reach the Store. The
// recorder is asynchronous by design; callers that need a quiescent view (tests
// or an orderly shutdown) can use this instead of polling.
func (c *Component) FlushUsageAudit(ctx context.Context) error {
	if c == nil || c.usageWriter == nil {
		return nil
	}
	return c.usageWriter.Flush(ctx)
}

func (c *Component) UsageAuditStats() UsageAuditStats {
	if c == nil || c.usageWriter == nil {
		return UsageAuditStats{}
	}
	return c.usageWriter.Stats()
}

func stopTracerProvider(provider tracerProviderLifecycle, timeout time.Duration) error {
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), timeout)
	flushErr := provider.ForceFlush(flushCtx)
	cancelFlush()

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), timeout)
	shutdownErr := provider.Shutdown(shutdownCtx)
	cancelShutdown()
	return errors.Join(flushErr, shutdownErr)
}

func (c *Component) GetManager() *Manager { return c.manager }

// ReasoningPolicy reports the widest reasoning capture policy the registered
// hooks that capture content declare, or CaptureNone when no hook captures
// content or reasoning.
//
// The models component resolves this policy at initialization to decide
// whether a reasoning part may enter a model response at all. With
// CaptureNone - the value when tracing is disabled or when capture_content is
// none - the reasoning content of a provider response never leaves the models
// component, so consumers outside this component's scrubbing exporter (the
// development trace store, other SpanProcessors) cannot see it.
// CaptureTruncated and CaptureFull keep the part in the response; the capture
// policy then governs what reaches a span.
//
// The hooks component initializes before the models component (see
// registerFactorys in main.go), so the tracing registration is already in the
// manager when the models component asks.
func (c *Component) ReasoningPolicy() string {
	if c == nil {
		return CaptureNone
	}
	return c.manager.ReasoningPolicy()
}

// SetUsageAuditStore connects the privacy-safe recorder to a durable store.
// It must be called before Init; the runtime owns component initialization.
func (c *Component) SetUsageAuditStore(store conversationstore.UsageAuditStore) error {
	if c == nil || c.initialized {
		return fmt.Errorf("usage store must be configured before hooks Init")
	}
	c.usageStore = store
	return nil
}

// SetUsageAuditFeatures updates rollout switches without replacing provenance.
func (c *Component) SetUsageAuditFeatures(usagePersistence, auditEvents bool) {
	if c == nil {
		return
	}
	c.usageMu.Lock()
	defer c.usageMu.Unlock()
	c.usageOptions.UsagePersistence = usagePersistence
	c.usageOptions.AuditEvents = auditEvents
}

func (c *Component) usageAuditSnapshot() UsageAuditOptions {
	c.usageMu.RLock()
	defer c.usageMu.RUnlock()
	return c.usageOptions
}

// GetActiveManager is used by the agent hot path. The component retains its
// manager for later registrations, but injects nil when no hooks are active.
func (c *Component) GetActiveManager() *Manager {
	if !c.manager.HasHooks() {
		return nil
	}
	return c.manager
}

func NewLoggingHook(logger *slog.Logger) Hook {
	return newLoggingHook(logger, slog.LevelInfo)
}

func newLoggingHook(logger *slog.Logger, level slog.Level) Hook {
	if logger == nil {
		logger = slog.Default()
	}
	return func(ctx context.Context, state State) context.Context {
		attrs := []any{
			"event", state.Event,
			"interaction_id", state.InteractionID,
			"session_id", state.SessionID,
			"iteration", state.Iteration,
			"stage", state.Stage,
			"model", state.Model,
			"tool", state.ToolName,
			"tool_call_id", state.ToolCallID,
			"degraded", state.Degraded,
			"fallback_used", state.FallbackUsed,
		}
		if state.FallbackReason != "" {
			attrs = append(attrs, "fallback_reason", state.FallbackReason)
		}
		if state.Error != "" {
			attrs = append(attrs, "error_present", true)
		}
		if state.ErrorType != "" {
			attrs = append(attrs, "error_type", state.ErrorType)
		}
		logger.Log(ctx, level, "Agent hook event", attrs...)
		return ctx
	}
}
