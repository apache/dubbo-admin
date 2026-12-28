# Agent hooks and tracing

The `hooks` component observes stable Agent lifecycle events without coupling
the ReAct strategy to a telemetry backend. Logging and OTLP tracing are the
initial observers.

```yaml
type: hooks
spec:
  hooks:
    - name: lifecycle-log
      type: logging
      enabled: true
      config:
        level: info # debug | info | warn | error
    - name: otel-tracing
      type: tracing
      enabled: true
      config:
        protocol: grpc # grpc | http/protobuf
        service_name: dubbo-admin-ai
        sample_ratio: 1.0
        capture_content: none # none | truncated | full; defaults to none
        capture_reasoning: none # none | truncated | full; independent reasoning policy
```

## Configuration-based registration

`spec.hooks` registers the listed built-in observers at startup. `name` is a
unique instance name and `type` selects `logging` or `tracing`. Multiple logging
instances may subscribe to different events and tools. Hook implementations are
built into the binary; this configuration does not load plugins or scripts.
Custom Go hooks can still register through `GetManager().Register(...)`.

Each entry defaults to `enabled: true`. Omitting `events` selects all supported
events, and omitting `tools` selects all tools (`["*"]`). Explicit empty selector
arrays are rejected; use `enabled: false` to disable an entry. `spec: {hooks: []}`
disables all configured observers, while leaving programmatic registration
available. Unknown types, events, options, duplicate names/selectors and blank
names are errors, including in disabled entries.

For example, register a warning-level observer for failures of one tool:

```yaml
type: hooks
spec:
  hooks:
    - name: service-tool-failures
      type: logging
      events: [tool_call.error]
      tools: [get_service_detail]
      config:
        level: warn
```

Logging defaults to `info`, respects the application's log-level threshold,
and includes the configured instance name as `hook`. It records metadata only;
`logging.config.capture_content` is not supported. The existing Go
`NewLoggingHook` API continues to use the info level.

Only one tracing entry may be configured, even if disabled. It always observes
all lifecycle events and tools to preserve complete span trees. Omit its
`events` and `tools` selectors, or provide the full event set and `["*"]`.
Partial selections are rejected before creating an exporter. Tracing parameters
default to gRPC, service name `dubbo-admin-ai`, sampling ratio `1.0`, content
capture `none`, and reasoning capture `none`. An explicit
sampling ratio of `0` is preserved.

### Compatibility with the previous configuration

Existing `spec.logging` and `spec.tracing` configurations remain supported:

```yaml
type: hooks
spec:
  logging:
    enabled: true
  tracing:
    enabled: false
```

The configuration loader preserves legacy defaults: `spec: {}` enables logging
and disables tracing. New-list entries do not inherit an extra legacy logger.
Do not combine `hooks` with `logging` or `tracing` in the same `spec`; mixed
formats are rejected even when the legacy block is empty or disabled. Both
formats use the same registration and shutdown paths. Direct Go construction
retains its existing zero-value behavior: `NewComponent(Spec{})` enables neither
built-in observer.

## Exporting traces

The exporter reads standard OpenTelemetry environment variables. Use `grpc`
for an OpenTelemetry Collector or Jaeger OTLP endpoint. Use `http/protobuf`
for an OTLP/HTTP endpoint, including direct Langfuse ingestion.
Keep credentials outside YAML and provide them through variables such as:

```shell
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317
export OTEL_EXPORTER_OTLP_HEADERS=authorization=Bearer%20token
```

The default ports are conventionally 4317 for gRPC and 4318 for HTTP/protobuf.

`capture_content` accepts `none`, `truncated`, and `full`, and defaults to
`none` in the shipped configuration. Content capture is an explicit opt-in;
see `docs/examples/observability/hooks-full-content.yaml` for a local
review/testing override. The policy governs every content attribute the hooks
component emits, including model messages, model output, tool arguments and
results, and the Genkit attributes and exception text described below:

- `none` drops the content attributes and keeps the spans metadata-only.
- `truncated` exports the content attributes with the document shortened to the
  content budget and the reasoning policy applied first.
- `full` exports the content attributes verbatim, with the reasoning policy
  still applied to message documents.

The same policy governs `exception.message` on the GenAI exception events. Under
`capture_content: none` a failing model, tool, or agent span records only
`exception.type` (plus the span status and `error.type`). Under `truncated` or
`full` the exception event carries a bounded `exception.message`. A provider or
tool error can echo request fragments or business strings, so operators that do
not want that text in telemetry should set `capture_content: none`.
`exception.stacktrace` is never recorded on the exception events the hook
writes; the hook only sees the error text, so a stack captured at this boundary
would not identify where the failure happened.

The GenAI operation spans (`chat`, `execute_tool`, `invoke_agent`) record their
operation-specific exception event only. An interaction cancellation records
`gen_ai.invoke_agent.exception` like an interaction error, and the following
`interaction.end` is deduplicated against it. The standard `exception` event is
reserved for the spans that are not GenAI operations (iteration and stage), so
a failure is reported exactly once and is not duplicated for compatibility.

`capture_reasoning` is an independent axis that controls only the model
reasoning (thinking) content carried inside the message parts, which the
OpenTelemetry generative AI conventions model as a `reasoning` part of
`gen_ai.input.messages` and `gen_ai.output.messages`. It defaults to `none`.
It is orthogonal to `capture_content`:

| `capture_content` | `capture_reasoning` | Effect |
| --- | --- | --- |
| `none` | any | No content attribute is exported at all; reasoning has no effect |
| `truncated` / `full` | `none` | Messages are exported without any reasoning part |
| `truncated` / `full` | `truncated` | Reasoning parts are kept, their content is truncated |
| `truncated` / `full` | `full` | Reasoning parts are kept verbatim |

When `capture_content` is `none`, `capture_reasoning` has no effect and the
models component resolves the reasoning policy to `none`, so reasoning parts
are not injected into model responses. Setting `capture_content: none` with a
non-`none` `capture_reasoning` logs a startup warning so the operator does not
believe reasoning is being captured.

The reasoning policy is applied before the overall content truncation, so
removing the reasoning parts also frees the content budget.

The policies govern the whole trace, not only the spans the hook owns. Genkit
records the request and the response of a model call on the span of its own
action, and those attributes never reach the hook, so the exporter applies the
same policies to them: a content attribute of Genkit is dropped when
`capture_content` is `none`, its reasoning parts follow the `capture_reasoning`
policy for both ModelResponse payloads and payloads with a top-level `messages`
array, and a `truncated` policy shortens the document to the content budget.
Genkit also records raw error text on its failing spans through the standard
exception event and span status description; the exporter drops
`exception.message` and `exception.stacktrace` under `capture_content: none`,
redacts the status description, and keeps `exception.type` and the Error status
for diagnostics. Under `truncated` or `full` it keeps the bounded exception
text and status description.

The reasoning policy is applied to the messages of a model and to nothing
else. The arguments and the result of a tool call are business data: a tool
that uses the field names of a message is reported in the trace as it was
passed, because a rewritten argument would report a call that never happened.

## Context size observations

Recording ReAct model-call spans include three numeric attributes for the
selected context:

- `agent.context.message_count` counts the selected messages.
- `agent.context.json_bytes` measures their UTF-8 Genkit JSON encoding.
- `agent.context.estimated_tokens` divides that byte count by four and rounds up.

The measurement includes selected tool results and any summaries or recalled
memory selected by the compiler. It excludes the system template, tool
definitions, and provider framing. The compiler's input estimate is available
under `ai.context.estimated_input_tokens`, and reported provider usage is
available under `gen_ai.usage.*`.

Tracing measures the messages already selected for the call and exports only
the numbers. A non-recording span skips the measurement. Custom hooks can read
it through `state.ContextSize()`, and observers of the same event share the
calculation. A JSON encoding failure leaves only the message count available.

## Available events

Hooks observe lifecycle events. `hooks.schema.json` enumerates these 16 values
for `events`; Go callers use the `Event` constants or `AllEvents()`:

- **Interaction**: `interaction.start`, `interaction.end`, `interaction.error`, `interaction.cancel`, `interaction.degrade`
- **Iteration**: `iteration.start`, `iteration.end`
- **Stage**: `stage.start`, `stage.end`, `stage.error`
- **Model call**: `model_call.start`, `model_call.end`, `model_call.error`
- **Tool call**: `tool_call.start`, `tool_call.end`, `tool_call.error`

`model_call.chunk` is reserved and is not emitted or accepted in subscriptions.

Error events (`*.error`) are emitted when an operation fails, before its
corresponding `.end` event. Cancel events are emitted when a context cancellation
causes an interaction to abort. Degrade events signal that an interaction
completed with degraded quality (tool failure or fallback model response).

The single ReAct loop emits one iteration and one stage per model call.
Stages are `reasonAct` while tools are available and `answer` on the forced
final iteration. There is no separate observe stage. An empty forced answer
uses `FallbackReason: empty_response`; model errors and timeouts propagate
as errors, while tool errors allow the next iteration to answer with degraded context.

Each `State` carries metadata (session/interaction ID, iteration, stage, model,
tool name) and optional fields like `Degraded`, `FallbackUsed`, `Error` to
provide additional context. Logging subscriptions can be selected in YAML or
in Go. Tracing keeps the complete event set; Go observers use
`Registration.Events` and `Registration.Tools`.

## Local Jaeger verification

Start an ephemeral Jaeger all-in-one instance:

```shell
docker run --rm --name dubbo-admin-jaeger \
  -p 16686:16686 -p 4317:4317 -p 4318:4318 \
  jaegertracing/all-in-one:1.76.0
```

Use `protocol: grpc`, set `OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317`,
start dubbo-admin, and complete one Agent interaction. Open
`http://localhost:16686`, select the configured `service_name`, and verify the
trace tree contains `invoke_agent dubbo-admin-sre-agent`, `chat <model>`, and any
`execute_tool <tool>` spans.

The opt-in integration test loads hook registrations through the configuration
loader, checks logging filters, flushes traces on shutdown, and verifies the
span tree through Jaeger's Query API:

```shell
DUBBO_ADMIN_OTEL_E2E=1 \
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317 \
go test -run TestJaegerOTLPEndToEnd -v ./component/hooks
```

To verify the HTTP exporter against the same Jaeger instance:

```shell
DUBBO_ADMIN_OTEL_E2E=1 \
DUBBO_ADMIN_OTEL_E2E_PROTOCOL=http/protobuf \
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 \
go test -run TestJaegerOTLPEndToEnd -v ./component/hooks
```

Set `JAEGER_QUERY_URL` when the query UI is served somewhere other than
`http://localhost:16686`.

## Langfuse verification

Langfuse accepts OTLP over HTTP, not gRPC. Create project API keys, then set:

```shell
export AUTH_STRING="$(printf '%s' 'pk-lf-...:sk-lf-...' | base64)"
export OTEL_EXPORTER_OTLP_ENDPOINT=https://cloud.langfuse.com/api/public/otel
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Basic ${AUTH_STRING},x-langfuse-ingestion-version=4"
```

Use `protocol: http/protobuf`, complete an Agent interaction, and verify that
Langfuse groups its model and tool spans beneath one trace. Other Langfuse
regions require their corresponding regional endpoint.

Use an OpenTelemetry Collector to fan traces out to multiple backends. The
streaming endpoint returns the active trace identifier in `X-Trace-ID`, and MCP
HTTP requests propagate the W3C `traceparent` and `tracestate` headers. To
verify downstream propagation, log the MCP server's inbound `traceparent` and
confirm its trace ID matches `X-Trace-ID` (the middle 32 hexadecimal digits).

Go tool-call registrations must explicitly select one or more exact tool names.
Use `hooks.AllTools` (`"*"`) when a hook intentionally observes every tool.

A registration that returns a context used by nested Agent work must set
`DerivesContext: true`. A Manager accepts one such registration because a Go
context can carry only one active span lineage; use an OpenTelemetry Collector
to fan that trace out to multiple backends. Contexts returned by ordinary
observational hooks are ignored. Context-deriving registrations must include
both the Start and End event for every selected lifecycle. Use
`hooks.NewTracingRegistration` for OpenTelemetry so the complete, paired event
set and content-capture behavior cannot be configured inconsistently.
