# Config Required Fields Matrix

This document defines required-field policy for configuration schemas.

## Main Config (`config.yaml`)

| Field | Required | Notes |
|---|---|---|
| `project` | yes | Non-empty string. |
| `version` | yes | Non-empty string. |
| `components` | yes | Object with at least one entry. |
| `components.<name>` | yes | Must be `string` or `array[string]`. |

## Logger Component (`component/logger/logger.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `logger`. |
| `spec` | yes | Object. |
| `spec.level` | no | Default: `info`. |

## Memory Component (`component/memory/memory.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `memory`. |
| `spec` | yes | Object. |
| `spec.backend` | no | Default: `memory`; supported values: `memory`, `gorm`. |
| `spec.history_key` | no | Default: `chat_history`. |
| `spec.max_turns` | no | Default: `100`, must be `>= 1` when set. |
| `spec.database` | conditional | Required when `spec.backend=gorm`. |
| `spec.database.driver` | conditional | Required for Gorm; `mysql` or `postgres`. |
| `spec.database.dsn` | conditional | Required for Gorm; non-empty string. |
| `spec.database.max_open_conns` | no | Default: `100`, must be `>= 1`. |
| `spec.database.max_idle_conns` | no | Default: `10`, must be `>= 1` and no greater than `max_open_conns`. |
| `spec.usage_audit.retention_seconds` | no | Default: `2592000` (30 days), must be `>= 1`. |
| `spec.usage_audit.max_usage_events` | no | Default: `100000`, must be `>= 1`. |
| `spec.usage_audit.max_audit_events` | no | Default: `100000`, must be `>= 1`. |
| `spec.usage_audit.cleanup_batch_size` | no | Default: `1000`, must be `>= 1`. |

## Models Component (`component/models/models.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `models`. |
| `spec` | yes | Object. |
| `spec.default_model` | yes | Non-empty string. |
| `spec.default_embedding` | yes | Non-empty string. |
| `spec.providers` | yes | Object with at least one provider. |
| `spec.providers.<provider>.base_url` | yes | Non-empty string. |
| `spec.providers.<provider>.api_key` | no | May be empty in some environments. |
| `spec.providers.<provider>.models[]` | no | Defaults to empty array. |
| `spec.providers.<provider>.embedders[]` | no | Defaults to empty array. |
| `spec.providers.<provider>.models[].name` | yes | Non-empty string. |
| `spec.providers.<provider>.models[].key` | yes | Non-empty string. |
| `spec.providers.<provider>.models[].type` | no | Default: `chat`. |
| `spec.providers.<provider>.embedders[].name` | yes | Non-empty string. |
| `spec.providers.<provider>.embedders[].key` | yes | Non-empty string. |
| `spec.providers.<provider>.embedders[].dimensions` | yes | Integer `>= 1`. |
| `spec.providers.<provider>.embedders[].type` | no | Default: `text`. |

## Tools Component (`component/tools/tools.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `tools`. |
| `spec` | yes | Object. |
| `spec.enable_mock_tools` | no | Default: `true`. |
| `spec.enable_internal_tools` | no | Default: `true`. |
| `spec.enable_mcp_tools` | no | Default: `true`. |
| `spec.mcp_host_name` | conditional | Required when `spec.enable_mcp_tools=true`. |
| `spec.mcp_timeout` | no | Default: `30`, integer `>= 1`. |
| `spec.mcp_max_retries` | no | Default: `3`, integer `>= 0`. |

## Server Component (`component/server/server.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `server`. |
| `spec` | yes | Object. |
| `spec.port` | no | Default: `8888`, range `1..65535`. |
| `spec.host` | no | Default: `127.0.0.1`. Static authentication is loopback-only unless explicitly overridden. |
| `spec.debug` | no | Default: `false`. |
| `spec.cors_origins` | no | Default: `[]`; trusted browser origins must be listed explicitly. |
| `spec.read_timeout` | no | Default: `30`, integer `>= 1`. |
| `spec.write_timeout` | no | Default: `30`, integer `>= 1`. |
| `spec.features.usage_persistence` | no | Default: `true`; persist privacy-safe usage metadata. |
| `spec.features.audit_events` | no | Default: `true`; persist privacy-safe audit metadata. |
| `spec.auth.enabled` | no | Default: `false`; enable Admin RS256/JWKS bearer authentication. |
| `spec.auth.jwks_url`, `spec.auth.issuer`, `spec.auth.audience` | when enabled | Admin JWKS HTTP(S) URL and expected token issuer/audience. |
| `spec.auth.tenant_id` | no | Default: `default`; trusted single-tenant deployment identity. JWT issuer is not used as a tenant identifier. |
| `spec.authentication.allow_insecure_static_auth` | no | Default: `false`; development-only opt-in for non-loopback static authentication. |
| `spec.authentication.adopt_legacy_sessions` | no | Default: `false`; explicitly runs legacy ownership adoption. |

## RAG Component (`component/rag/rag.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `rag`. |
| `spec` | yes | Object. |
| `spec.embedder` | yes | Object. |
| `spec.loader` | yes | Object. |
| `spec.splitter` | yes | Object. |
| `spec.indexer` | yes | Object. |
| `spec.retriever` | yes | Object. |
| `spec.reranker` | no | Optional object. |
| `spec.embedder.spec` | yes | Object. |
| `spec.embedder.spec.model` | yes | Non-empty string. |
| `spec.loader.spec` | yes | Object (may be empty). |
| `spec.splitter.spec` | yes | Object. |
| `spec.indexer.spec` | yes | Object. |
| `spec.retriever.spec` | yes | Object. |
| `spec.reranker.spec` | conditional | Required when `spec.reranker` exists. |
| `spec.reranker.spec.api_key` | conditional | Required when `spec.reranker.spec.enabled=true`. |

## Agent Component (`component/agent/agent.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `agent`. |
| `spec` | yes | Object. |
| `spec.context_window_turns` | no | Default: `10`, must be `>= 1`; limits completed turns injected before the current turn. |
| `spec.model` | yes | Non-empty string. |
| `spec.prompt_base_path` | yes | Non-empty string. |
| `spec.stages` | yes | Array with at least one stage. |
| `spec.agent_type` | no | Default: `react` (current supported value). |
| `spec.max_iterations` | no | Default: `5`, integer `>= 1`. |
| `spec.stage_channel_buffer_size` | no | Default: `5`, integer `>= 1`. |
| `spec.mcp_host_name` | no | Default: `mcp_host`. |
| `spec.stages[].name` | yes | Non-empty string. |
| `spec.stages[].flow_type` | yes | Enum: `think|act|observe|feedback`. |
| `spec.stages[].prompt_file` | yes | Non-empty string. |
| `spec.stages[].temperature` | no | Default: `0.7`, `(0,2]`. |
| `spec.stages[].top_p` | no | Default: `0.9`, `(0,1]`. |
| `spec.stages[].max_tokens` | no | Default: `4096`, integer `>= 1`. |
| `spec.stages[].timeout` | no | Default: `30`, integer `>= 1`. |
| `spec.stages[].enable_tools` | no | Default: `false`. |

## Skill Component (`component/skill/skill.yaml`)

| Field | Required | Notes |
|---|---|---|
| `type` | yes | Must be `skill`. |
| `spec` | yes | Object. |
| `spec.enabled` | no | Default: `true`; turns the whole skill mechanism off when `false`. |
| `spec.builtin` | no | Default: `true`; serves the skills carried by the binary. |
| `spec.enterprise_paths` | no | Default: `[]`; absolute paths of the customer architecture manual, earlier paths win over later ones. |
| `spec.customer_paths` | no | Default: `[]`; absolute paths of the skills the deployment accumulated, earlier paths win over later ones. |
| `spec.user_paths` | no | Default: `[]`; absolute paths of user-level skills, earlier paths win over later ones. `DUBBO_ADMIN_SKILLS_DIRS` (OS path-list separated) overrides this; blank entries are ignored and every non-blank entry must be absolute or validation fails. When neither is set, `~/.dubbo-admin/skills` is scanned. Missing directories are empty sources. A user-level skill that fails validation is logged at ERROR and skipped, so a lower-priority source with the same name (for example the built-in skill) can take over. |
| `spec.allowed_private_cidrs` | no | Default: `[]`; private IPv4 ranges (CIDR notation) that skills may mention without a sensitive-content finding, for example `10.96.0.0/12`. Applies to every source. |
| `spec.validation_allowlist` | no | Default: `[]`; skill names whose sensitive-content findings are logged as warnings and loaded instead of failing initialization. Parsing, name/directory agreement and reference checks still apply; applies to every source. Runtime reads of the named skill's reference files are re-checked and served with a warning. |
| `spec.catalog_mode` | no | Default: `auto`; supported values: `auto`, `inline`, `search`. |
| `spec.inline_threshold` | no | Default: `20`, integer `>= 0`; the catalog size at which `auto` stops inlining. |
| `spec.search_top_k` | no | Default: `5`, integer `>= 0`; the number of candidates the retrieval returns. |
