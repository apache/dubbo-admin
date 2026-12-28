# ADR 0002: AI Sensitive-Data Controls

## Status

Accepted for Issue #1539 Phase 1, PR 2.

## Context

AI inputs and outputs may contain credentials, private configuration, user data,
and tool evidence. The same content currently crosses canonical conversation
storage, model calls, logs, traces, and RAG indexes, but those destinations do
not have the same purpose or retention boundary.

## Decision

- Classify data as canonical data, operational telemetry, derived index data,
  or an ephemeral model-input view.
- Preserve canonical conversation messages without applying the generic
  Sanitizer. Session ownership remains the access-control boundary. Retention
  belongs to PR 3.
- Apply the versioned baseline Sanitizer to all AI log attributes and dynamic
  error strings. Findings contain stable rule IDs, paths, and counts, never the
  matched secret or a reversible fingerprint.
- Keep normal OpenTelemetry spans metadata-only. `capture_content` is fixed to
  `none`; model messages, model output, tool arguments, and tool results require
  a future controlled diagnostic channel with explicit authorization and TTL.
  Enforce this at the configured exporter as well as the application hook so
  Genkit SDK input/output attributes, error status descriptions, and exception
  diagnostics cannot bypass the boundary. Genkit action Debug logs likewise
  omit input, output, and error payload attributes rather than retaining a
  reversible encoding, keeping only error type metadata.
- Keep operational storage and HTTP logs metadata-only. GORM logs may contain
  timing, row counts, and error types, but not bound values, conversation SQL,
  or raw driver diagnostics. Gin access logs use the route template, status,
  method, and timing without URL query values.
- Build a deep-copied, filtered message view immediately before each model call.
  Never write that view back to canonical conversation storage.
- Apply the same ephemeral model-input policy to RAG query understanding,
  embedding, and reranking providers. Provider calls must never receive the
  raw user query, even when they are outside the ReAct path.
- Allow only documented metadata fields into RAG indexes. Validate complete
  source documents before splitting and validate every derived chunk again at
  the index boundary. Reject a complete document or chunk, including its
  external identifier, when secret detection matches instead of silently
  changing the indexed evidence. Rejection errors identify only the batch
  position and rule, never the external identifier.
- Keep baseline redaction and derived-data rejection always enabled. Feature
  flags cannot disable them.
- Treat secret detection as defense in depth, not as a replacement for identity,
  authorization, encryption, or retention.
- Keep the Phase 1 rule set built in and always enabled. Runtime-configurable
  custom rules are deferred until the project has a rule validation, versioning,
  and rollout contract; deployments can extend the baseline only through a
  future explicitly versioned mechanism.

## Initial Rules

The first rule version covers authorization and cookie headers, token/API-key/
password assignments (including quoted, escaped, bracket-delimited, and
structured values), private-key PEM blocks, JWTs, kubeconfig credential fields,
YAML single-quoted keys and block scalars, sensitive URL parameters, and bounded
encoded-secret inspection.

## Supported Detection Contract

The baseline Sanitizer is a defense-in-depth control, not a general DLP engine.
Its guarantees depend on the boundary.

### Hard guarantees (fail-closed)

These boundaries reject or redact a whole value when inspection fails or a
budget is exhausted:

- values declared as JSON (`SanitizeJSONPart`), including tool-output envelopes
  and persisted JSON parts; whole-value fallback is the valid JSON string
  `"[REDACTED]"`, never bare non-JSON text;
- structured values and metadata (`SanitizeStructured`);
- HTTP headers and URLs (`SanitizeHeaders`, `SanitizeURL`);
- RAG index documents and metadata, which are rejected rather than silently
  modified when a supported detector matches.

### Best-effort free text

Free text is inspected with the versioned rules below. The listed forms are the
contract; anything not listed is not promised:

- assignments using `:`, `=`, or `%3D`, with double-quoted, single-quoted,
  escaped, unterminated, or unquoted values; unquoted values may contain
  brackets, and a value that starts with a bracket is redacted to the end of the
  record;
- header lines for `Cookie`, `Set-Cookie`, `Authorization`, and
  `Proxy-Authorization`, redacted to the end of the line;
- JSON fragments embedded in mixed text, including escaped and nested JSON;
- YAML single-quoted keys and block scalars (`|`/`>` with optional chomping and
  indentation indicators, in mapping and sequence entries);
- private-key PEM blocks, JWTs, well-known API-key shapes, bare bearer tokens
  with credential length, and URL userinfo;
- bounded percent-encoding and base64 inspection.

Free-text inspection is bounded by `maxStructuredBytes` (1 MiB per fragment),
`maxStructuredDepth` (32 structured levels), `maxJSONParseDepth` (256 parser
levels), and `maxJSONFragmentAttempts` (256 embedded JSON fragments per
top-level sanitizer call). When a remaining fragment cannot be inspected
because a bound is exhausted, the value fails closed.

### Out of scope

The following are intentionally not guaranteed by this rule version and belong
to follow-up hardening:

- `pass:`/`pwd:` values written as plain, unquoted YAML scalars. Weak keys are
  credentials only with `=`, a quoted value or key, or a structured or
  block-scalar value.
- Full YAML semantics: anchors, aliases, tags, merge keys, and multi-document
  streams. Block scalars are handled; the rest is not parsed as YAML.
- XML, TOML, Java properties, INI, and other configuration grammars.
- Vendor-specific token prefixes that do not match the built-in patterns.
- Encodings beyond the bounded percent/base64 inspection, including nested or
  custom encodings.
- Media parts (`PartMedia`), which hold opaque binary content and are not
  text-scanned.
- General-purpose DLP, malware scanning, or identification of arbitrary
  credential formats.

Within structured JSON, benign non-string scalar values of weak keys such as
`{"pass": true}`, `{"pwd": 3}`, and `{"pass": null}` are preserved. Object and
array values of those keys are credentials and are redacted as a whole. JSON
numbers retain their exact representation across structured sanitization and
model-input copying.

A new credential shape, encoding, or vendor prefix requires a corpus entry and
a deliberate rule-version change; it is not implied by the existing contract.

### Regression corpus

The shared corpus lives in `ai/internal/corpus/corpus`. Every supported form is
exercised at all applicable exits: `SanitizeText`, `modelInputView`,
`RedactingHandler`, `KnowledgeIndexPolicy.Prepare`, and the structured
`SanitizeJSONPart`/`SanitizeURL`/`SanitizeHeaders` boundaries. Benign entries
(source code, Markdown, logs, non-sensitive YAML) must pass through
byte-for-byte, and sensitive outputs must be idempotent under a second
sanitization pass.

## Encryption Boundary

PR 2 does not introduce application-managed field encryption because the
project has no key-provider, rotation, or ciphertext-migration contract. TLS and
storage encryption remain deployment requirements. Application-managed
encryption requires a separate ADR and migration plan.

## Consequences

- Existing tracing configurations using `truncated` or `full` content capture
  fail validation and must switch to `none`.
- A document containing a detected secret fails indexing with a stable error;
  operators must clean the source rather than receiving a modified index copy.
- The Sanitizer may produce false positives. Stable rule IDs and match counts
  support diagnosis without exposing the matching value.
- Free-text detection is bounded best-effort. The supported forms and the
  out-of-scope list above are the review contract; a new form that is not listed
  should become a follow-up issue rather than an open-ended merge blocker.
- Benign brace-heavy text (source code, Markdown, logs) is preserved by the
  JSON-fragment start prefilter. Text containing many JSON-looking fragments may
  still exhaust the fragment budget and fail closed.
- Any rule change must add or update corpus entries, pass the full corpus
  matrix, and bump `SanitizerRuleVersion`.
- URL-encoded text is currently redacted as a whole value when its decoded form
  contains a secret. More precise range-preserving replacement is deferred
  because it requires maintaining encoded-to-decoded offset mappings.
