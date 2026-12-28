# The AI provider compatibility layer

`ai/component/models/compat.go` spells a request the way a given endpoint
expects. An endpoint that advertises itself as OpenAI-compatible still
diverges: the same thinking switch is `enable_thinking` on Qwen and `thinking`
on DeepSeek-V3.1, and `reasoning_effort` on OpenAI proper.

This document records the decisions behind that layer and, just as importantly,
**which of the declared capabilities actually reach the request today**. The
code refers to the sections here, so the reasoning survives a refactor instead
of living in a single line of Go comment.

## What reaches the request

`ApplyRequest` is the only place the compat block turns into bytes on the
wire. It reads these fields:

| Field | What it does |
| --- | --- |
| `thinking_format` | Picks the spelling of the thinking switch: `enable_thinking`, `thinking:{type}`, `reasoning_effort`, `reasoning:{effort}`, a top-level string, or `chat_template_kwargs`. |
| `thinking_budget_field` + `thinking_budget` | Caps thinking tokens under a named key. Unset keeps the provider value, an explicit `0` cancels a provider-level cap, and only a positive resolved value travels. |
| `chat_template_key` | The inner key of `chat_template_kwargs` that carries the thinking flag. |
| `max_tokens_field` | `max_tokens` or `max_completion_tokens`. |
| `enable_thinking` | When the boolean thinking switch travels. Defaults to `always`, so boolean-switch formats send the switch on every request — including `false` when no reasoning was requested. The shipped `dashscope` config sets it explicitly. |
| `preserve_thinking` | Whether the endpoint keeps the thinking content of an earlier turn in the conversation. Travels inside `chat_template_kwargs`, next to the thinking flag. Defaults to `true`. When set explicitly on `qwen-chat-template`, it is still sent if the thinking switch is suppressed by `enable_thinking` (`never`, or `when_requested` without a reasoning request). |
| `keep_sampling_params_with_reasoning` | Overrides whether `temperature` and `top_p` accompany a reasoning request. Unset follows the format default: `openai` and `openrouter` drop them, the others keep them. Read by the request builder before `ApplyRequest`, which is why it decides whether those fields are cleared. |

## When the thinking switch travels

The formats whose thinking switch is a boolean — `qwen`, `qwen-chat-template`,
`chat-template`, and `deepseek`, whose `thinking:{type}` is a boolean in a
different shape — send it on every request, whatever the turn asked for. A
request that does not set `reasoning_effort` therefore carries
`enable_thinking: false` (or the equivalent `false` shape for the other
formats), not an omitted switch. The reason is in
[What was measured](#what-was-measured): some endpoints reason by default, and
only an explicit `false` suppresses it.

That leaves no way to talk to a pure reasoning model, which may refuse a
request carrying the switch. `enable_thinking` makes the choice explicit:

| Value | The switch travels |
| --- | --- |
| `always` | On every request, including `false` when the turn did not ask for reasoning. The default. |
| `when_requested` | Only when the turn asked for reasoning. Otherwise the endpoint's own default applies. |
| `never` | Never. The endpoint decides on its own whether to reason. |

The setting has no effect on `openai`, `openrouter` and `string-thinking`:
their thinking switch is not a boolean. `deepseek` is gated like the other
boolean formats: `thinking:{type:"enabled"}` counts as on and
`thinking:{type:"disabled"}` as off.

`disabled` is not accepted by every deepseek-compatible endpoint: MiniMax's
`MiniMax-M3.1-Flash` requires adaptive thinking and rejects
`thinking:{type:"disabled"}` with HTTP 400. Use `thinking_format: openai` with
`reasoning_effort` for that endpoint, or set `enable_thinking` to
`when_requested` / `never` so the off switch is not sent. See the MiniMax
measurement below.

The default is `always`: an unset `enable_thinking` sends the boolean switch
on every request. That matches what the compat layer did before this setting
existed, but it is an intentional change from the request path before the
compat layer was added, which sent no thinking switch at all. The shipped
`dashscope` compat block sets `enable_thinking: "always"` explicitly so the
behavior is visible in configuration; set it to `when_requested` or `never`
to leave the endpoint's own default alone.

Everything else in `Compat` is **reserved**: parsed and validated, but not
applied. See [Reserved fields](#reserved-fields).

## The effort level is not always carried

`reasoning_effort` is an abstract level — `minimal`, `low`, `medium`, `high`,
`xhigh`, `max`. Only the formats that carry a level keep it: `openai` sends
`reasoning_effort`, `openrouter` sends `reasoning.effort`. The formats whose
switch is a plain boolean — `qwen`, `qwen-chat-template`, `chat-template`,
`deepseek` — receive "thinking on" and nothing more, so the level is dropped
on the way out.

Which levels an endpoint accepts is endpoint-specific: MiniMax-M3.1-Flash
accepts `max` (and `minimal`), for example, while an endpoint that does not
know a level rejects it itself.

That is a property of the endpoint, not a mistake in the config, but it is
worth knowing before reading a request log: `reasoning_effort: high` on a
Qwen endpoint produces `enable_thinking: true`, and the endpoint picks its own
budget.

## Sampling parameters alongside reasoning

The OpenAI and OpenRouter formats drop `temperature` and `top_p` when a
reasoning effort is requested, because those endpoints reject the sampling
parameters next to a reasoning effort; the Qwen, chat-template and deepseek
formats keep them. Some OpenAI-compatible endpoints accept both even though
they spell reasoning the OpenAI way — MiniMax-M3.1-Flash is one — so the
default can be overridden per provider or model:

| Value | Behaviour |
| --- | --- |
| unset | Follow the format default: `openai` and `openrouter` drop, the others keep. |
| `true` | Keep `temperature` and `top_p` even for the dropping formats. |
| `false` | Drop them even for the keeping formats. |

The startup warning fires only when the resolved setting actually drops the
parameters, so it is silent for an endpoint configured with `true`.

## Field naming by capability

A field states what the endpoint supports, and its doc comment states what
happens when it is disabled. It does not state how to achieve it — that is
the job of `thinking_format`, which is about spelling rather than capability.

The names of the thinking formats mix vendor names and format names: `qwen`,
`deepseek` and `openrouter` are vendors, `chat-template` and
`string-thinking` are spellings. Renaming them would break every existing
configuration, so the names stay and the list below is the reference:

| Format | The switch it sends |
| --- | --- |
| `openai` | `reasoning_effort` — carries the level. |
| `openrouter` | `reasoning:{effort}` — carries the level. |
| `string-thinking` | `thinking` — carries the level. |
| `qwen` | `enable_thinking` — a boolean, the level is dropped. |
| `qwen-chat-template` | `chat_template_kwargs:{enable_thinking,preserve_thinking}` — a boolean. |
| `chat-template` | `chat_template_kwargs:{<key>}` — a boolean, the key is configurable. |
| `deepseek` | `thinking:{type}` — a boolean in a different shape. `disabled` is not universal (see the MiniMax measurement below). |

Two capabilities that are often confused are therefore two fields:
`supports_forced_tool_choice` says whether a forced choice is accepted at all,
and `supports_forced_tool_choice_with_thinking` says whether it is accepted
while the model reasons. See
[Separate capability bits](#separate-capability-bits).

## Conservative defaults

An unset field picks the spelling the widest set of endpoints accepts, not the
one OpenAI happens to recommend today. `max_tokens_field` defaults to
`max_tokens` rather than `max_completion_tokens`, because the older spelling
is understood by more endpoints.

There is no base-URL sniffing. A gateway in front of a provider defeats it:
the URL says nothing about which vendor is behind it, and a wrong guess is
silent. The provider is configuration, so the quirks are configuration too.

## Two-level merge

A provider block and a model block merge field by field. The model overrides
only the fields it actually sets, and the fields it leaves unset keep the
provider value. There are two levels and not three — a separate profile layer
would be more structure than one protocol needs.

Tri-state booleans (`*bool`) make "unset" distinguishable from "explicitly
false" during the merge. Without that, a model could not turn off a provider
flag the provider had turned on: `override || base` would treat an explicit
false as unset.

`thinking_budget` is tri-state for the same reason, but as a `*int`: an unset
model field keeps the provider value, an explicit `0` cancels a provider-level
cap, and a positive value overrides it. Without the pointer, zero would mean
both "unset" and "no cap" after the merge, and a model could never take away a
cap its provider set. The cap is only sent when the resolved value is
positive, so an explicit zero leaves no key on the wire.

## Thinking field probe order

`ThinkingFields` lists `reasoning`, `reasoning_content` and `reasoning_text`,
most specific first, and the reader takes the first non-empty one.

This exists because vLLM renamed `reasoning_content` to `reasoning` and kept
the old name only as an input alias. A client that reads the old name from a
response gets an empty string — no error, no log line. Probing an ordered list
is immune to that rename, and to the endpoints that return both spellings with
identical content: taking the first non-empty value rather than concatenating
avoids duplicating it into the prompt.

The reader also reports **which** field the content came from, so a later turn
can replay it through the same field.

## Separate capability bits

`SupportsForced(thinking)` takes two inputs rather than one, because
endpoints differ in which restriction applies: some reject `tool_choice:
"required"` outright, others only while the model is thinking. Requests count
as thinking when the model reasons by default, not only when thinking was
explicitly requested.

The two bits stay separate so that an endpoint can be described exactly:
"a forced choice is fine, unless the model is thinking".

## Startup validation

`Validate` runs at startup and fails there rather than letting a
misconfiguration surface as an unexplained 400 in the middle of a
conversation. Every message names the offending provider and says how to fix
it.

The checks are the cross-field constraints a JSON Schema cannot express:
an unknown `thinking_format`, a `thinking_budget` without the field name that
carries it, a `chat_template_key` on a format that does not use one, a
`qwen-chat-template` whose `chat_template_key` is `preserve_thinking` (the
two would share the same `chat_template_kwargs` key), a `thinking_format: qwen`
combined with `supports_strict_mode: true` — two individually reasonable
settings that together always produce a 400.

A field that is configured but not applied is refused here too. That check
runs last, so a mistake with a more specific explanation is reported with
that explanation.

## Reserved fields

These fields are parsed and validated, but nothing applies them to the request
yet. The reason is the same in every case: the part of the request they would
change is built by genkit's `compat_oai` plugin, and that plugin takes a typed
request whose shape this layer cannot reach.

Configuring one is **rejected at startup**. A configuration that promises a
behaviour the request does not have is worse than one that refuses to start,
so the layer does not accept a switch that does nothing.

| Field | What it would do | Why it is reserved |
| --- | --- | --- |
| `thinking_field` | Which response field carries the thinking content. | `compat_oai` maps only the content and the tool calls of a response, so the reasoning field never reaches this layer. |
| `send_back_thinking` | Replays thinking content on later turns. DeepSeek-compatible endpoints answer 400 (`reasoning_content ... must be passed back`) when a tool-calling assistant message omits the field. | The replay would write into the message list, which the plugin builds. |
| `thinking_tags` | The XML delimiters used when thinking is embedded in the text stream. | Belongs to the replay, which is not wired up. |
| `ignore_leading_whitespace` | Drops leading whitespace from streamed content. | The whitespace is dropped while the response is streamed, and the plugin streams it. |
| `supports_developer_role` | Whether the endpoint accepts the `developer` role. | The message roles are chosen by genkit's prompt options. |
| `supports_strict_mode` | Whether tool definitions may carry `strict`. | The tool definitions are built by genkit's tool options. |
| `supports_store` | Whether the `store` field is accepted. LiteLLM-style proxies commonly reject it. | The plugin assembles the request and does not expose the field. |
| `supports_forced_tool_choice` | Whether `tool_choice: "required"` or a named tool is accepted. | The agent never forces a tool choice — it lets the endpoint pick — and the tool-choice value belongs to the plugin. |
| `supports_forced_tool_choice_with_thinking` | Whether a forced choice is accepted while the model reasons. | Same. |
| `requires_tool_result_name` | Whether tool-result messages must carry `name`. | The message list is built by the plugin. |
| `requires_assistant_after_tool_result` | Whether a synthetic assistant message is needed between tool results and the next user message. | Same. |
| `backfill_thinking_field` | Injects an empty thinking field into assistant messages that carry tool calls but are missing it — the cheap alternative to replaying the original text. | Same. |

The fields are kept in the struct rather than deleted, so the design is not
lost and wiring one up later is a matter of reading it. The merge rules stay
one-to-one with the configuration either way.

## Integration notes

`react.NewReActAgentWithStore` is exported and now takes a required
`compat models.ResolvedCompat` as its last argument. External callers of the
constructor must pass it explicitly — `models.ResolvedCompat{}` for the
conservative defaults, or the value from `ModelsComponent.CompatFor` for the
configured provider and model quirks.

Qwen receives `reasoning_effort` as the boolean `enable_thinking: true`,
because the format drops the level. Some non-streaming DashScope Qwen3
endpoints may reject that switch — the open-weight "only supports streaming"
limit — so the same abstract effort can work on one Qwen3 deployment and fail
on another. The hosted `qwen3.5-plus` measurement below returned HTTP 200 with
`stream: false`; treat non-streaming support as endpoint-specific.

## What was measured

### DashScope compatible-mode

Measured against DashScope compatible-mode with `qwen3.5-plus`, 2026-10-04.

**Thinking is on by default.** A request that never mentions thinking still
came back with `reasoning_content`, having burned 1648 reasoning tokens out of
the same `max_tokens` pool as the answer. Only `enable_thinking: false`
suppresses it. This is why the cap is sent even when reasoning was not
requested: gating it on an explicit effort would leave the default case
uncapped.

**`enable_thinking` works without streaming.** `enable_thinking: true` with
`stream: false` returned HTTP 200. The "only supports streaming" limit
applies to self-hosted open-weight Qwen3, not to this hosted model, so the
non-streaming agent call is fine.

**A forced tool choice is ignored, not rejected.** `tool_choice: "required"`
with a question that needs no tool produced a prose answer and no tool call —
identical to `auto`. Neither an error nor a tool call. An agent that relies on
forcing gets silence. This is more dangerous than an outright rejection, and
it is why the forced-choice bits are recorded rather than assumed.

**Only `system` is accepted.** `role: developer` returned HTTP 400
("developer is not one of ['system','assistant','user','tool','function']"),
so the plain `system` role is the only correct choice.

**The Qwen family rejects `strict`.** Tool definitions carrying `strict` are
refused, which is why `thinking_format: qwen` and `supports_strict_mode: true`
cannot be combined.

**The empty thinking block ahead of a tool call** was observed with Ollama and
Qwen3, not with this endpoint. It is what `ignore_leading_whitespace` exists
for, and it is unverified here.

### MiniMax Token Plan (`https://api.minimax.cn/v1`), measured 2026-12-26

Models: `MiniMax-M3.1-Flash`, `DeepSeek-Flash`.

**`reasoning_effort` is recognized and validated.** `low`, `medium`, `high`,
`xhigh` and `max` are accepted; `minimal` also returned HTTP 200 in testing.
`reasoning_effort: high` produced `reasoning_content` on both models.

**`thinking` is a typed object.** `{"type":"enabled"}` and
`{"type":"adaptive"}` are accepted on both models. `MiniMax-M3.1-Flash`
requires adaptive thinking and rejects `{"type":"disabled"}` with HTTP 400
(`requires adaptive thinking; thinking.type="disabled" ... is not allowed`);
`DeepSeek-Flash` accepts `disabled` and suppresses reasoning. So the
`deepseek` format suits `DeepSeek-Flash` but not `MiniMax-M3.1-Flash`.

**The other thinking spellings do not control MiniMax.** `enable_thinking`
and `chat_template_kwargs` / `preserve_thinking` are treated as unknown fields
and ignored (HTTP 200, no effect), so the `qwen`, `qwen-chat-template` and
`chat-template` formats are ineffective there. `thinking` as a string is
rejected with HTTP 400, so `string-thinking` is unusable. On `DeepSeek-Flash`,
`enable_thinking: false` does not stop reasoning either; only
`thinking.type=disabled` does.

**`thinking_budget`, `thinking_token_budget` and `thinking_budget_tokens` are
ignored.** The endpoint accepts them as unknown fields (even with a wrong
type) and applies no cap. Do not rely on a thinking-token cap here; use
`reasoning_effort` to choose the depth.

**Sampling parameters are accepted alongside reasoning.** `reasoning_effort:
high` with `temperature: 0.7` and `top_p: 0.9` returned HTTP 200 on both
models, so an OpenAI-format MiniMax profile should set
`keep_sampling_params_with_reasoning: true`.

**Both `max_tokens` and `max_completion_tokens` are accepted and enforced.**

**Native tool calls and multi-turn tool results work on both models.** In
these tests the endpoint did not require replaying `reasoning_content` in the
tool-result turn.

Recommended configuration:

```yaml
providers:
  minimax:
    api_key: "${MINIMAX_API_KEY}"
    base_url: "https://api.minimax.cn/v1"
    compat:
      thinking_format: "openai"          # MiniMax-M3.1-Flash
      max_tokens_field: "max_tokens"
      keep_sampling_params_with_reasoning: true
    models:
      - name: "MiniMax-M3.1-Flash"
        key: "MiniMax-M3.1-Flash"
        type: "chat"
      - name: "DeepSeek-Flash"
        key: "DeepSeek-Flash"
        type: "chat"
        compat:
          thinking_format: "deepseek"    # model-level override
          enable_thinking: "always"
          max_tokens_field: "max_completion_tokens"
```

## What is not implemented

The read side of the thinking story is not implemented either. `ExtractThinking`
knows how to pull thinking content out of a raw response and which field it
came from, but nothing calls it: `compat_oai` does not hand the reasoning
field over. Neither reading thinking back nor replaying it on a later turn
works today.

The three ways out, none of them taken here:

1. teach genkit's `compat_oai` to map the reasoning field — an upstream change;
2. define the model ourselves instead of going through the plugin — gives up
   the plugin's conveniences;
3. keep a separate channel for the thinking content — a second request shape
   to maintain.

The first is the cheapest and the least duplicative, but it is not this
layer's to make.
