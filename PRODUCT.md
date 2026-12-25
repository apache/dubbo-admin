# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Primary users are backend developers, SREs, and platform engineers operating Apache Dubbo 3.x microservice deployments across development, staging, and production clusters. They use the console during routine service inspection, traffic rule rollout and rollback, online RPC debugging, and live incident triage.

## Product Purpose

Dubbo Admin is the official web control-plane console for Apache Dubbo. It exists to provide a unified, reliable interface for inspecting Dubbo workloads and governing live RPC traffic across heterogeneous infrastructure without requiring operators to hand-edit raw registry or configuration center entries. Success means an operator can locate an application, service, or instance within seconds, safely review and roll out traffic rules with clear version diff and rollback safeguards, invoke methods online, and correlate metrics, traces, and logs without leaving their workflow.

## Positioning

Unlike generic Kubernetes dashboards or standalone configuration-center UIs, Dubbo Admin models Dubbo 3.x native concepts end-to-end—bridging multiple discovery backends (Zookeeper, Nacos, Kubernetes, and upstream Istio xDS) with Dubbo-specific traffic governance (condition, tag, affinity, script routing, dynamic configurators, version history, and rollback), reflection-backed Triple/Hessian2 generic invocation, and Dubbo-aware observability dashboards in one console.

## Operating Context

- Desktop and laptop browsers (common 1280×720, 1440×900, and 1920×1080 viewports) during daily operations and on-call troubleshooting.
- Multi-registry switching via a global mesh/registry selector in the console shell.
- Dual-mode configuration editing (structured Form view synchronized with Monaco YAML view) and side-by-side/inline version diff inspection before rollback.
- Embedded Grafana dashboards (metrics, Jaeger traces, Loki/Elasticsearch logs) integrated into resource detail tabs alongside native Vue 3 views.
- Authentication supporting local password sessions as well as OAuth2/OIDC SSO providers.

## Capabilities and Constraints

- **Core domains:** Cluster Overview, Resource Management (Applications, Instances, Services, Topology, Scene Config, Event Timeline, Generic/Triple RPC Debug), Traffic Governance (Condition Routing, Tag Routing, Affinity Routing, Script Routing, Dynamic Configuration, Managed Services / Istio xDS, Rule Version History & Rollback), and Observability (Metrics, Tracing, Logs).
- **Technical stack:** Vue 3 + TypeScript + Ant Design Vue 4 + Pinia + Vue Router + Monaco Editor + AntV G2/G6, backed by a Go + Gin Console API under `/api/v1`.
- **Bilingual parity:** Complete English (`en.ts`) and Simplified Chinese (`zh.ts`) localization is a hard requirement for all user-facing copy.
- **Customizable primary accent:** Users can customize the primary accent color in account preferences (defaulting to Dubbo Teal `#17b392`, persisted in local storage), and all primary controls and interactive highlights must respect it.
- **License & governance:** Apache License 2.0; all source files carry the ASF license header.
- **Undecided product facts:** Full dark-mode support is not yet committed and remains undecided for future work.

## Brand Commitments

- **Product name:** Dubbo Admin (Apache Dubbo official ecosystem project).
- **Brand assets:** Official Dubbo Admin logo (`ui-vue3/src/assets/logo.png`) and Dubbo emblem (`ui-vue3/src/assets/dubbo.png`).
- **Voice:** Clear, direct, engineering-grade operational terminology; avoid marketing hype or ambiguous labels on high-stakes production actions.

## Evidence on Hand

- Frontend application codebase under `ui-vue3/` with MSW mock mode (`yarn dev:mock`) and Vitest unit tests (`yarn test`).
- Established console UI baseline introduced in PR #1667 (`ui-vue3/src/views/home/index.vue`, `ui-vue3/src/components/ConfigPage.vue`, `ui-vue3/src/components/EventTimeline.vue`, `ui-vue3/src/views/resources/services/tabs/debug.vue`, `ui-vue3/src/layout/index.vue`, `ui-vue3/src/layout/header/layout_header.vue`).
- Official documentation referenced from the console help link (`https://cn.dubbo.apache.org/zh-cn/overview/mannual/admin/`).

## Product Principles

1. **Operational clarity over ornament:** Every view exists to help an engineer read cluster state or execute a safe change with minimum friction.
2. **Consistency across subsystems:** Resource inspection, traffic governance, debugging, and observability must share one coherent mental model, terminology, and interaction grammar.
3. **Safety at high-stakes moments:** Traffic rule creation, editing, deletion, and rollback must surface clear summaries, validation feedback, and before/after diffs before applying changes.
4. **Bilingual and theme-resilient by construction:** Every user-facing string belongs in both `en.ts` and `zh.ts`, and interactive accents adapt cleanly to the user's chosen primary color.
