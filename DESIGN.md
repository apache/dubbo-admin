---
name: Dubbo Admin Console
description: Precision control-plane visual language for Apache Dubbo 3.x microservice governance and observability
colors:
  dubbo-teal: "#17b392"
  canvas-mist: "#f5f7fa"
  pure-surface: "#ffffff"
  subtle-chrome: "#fafbfc"
  hover-slate: "#f1f5f9"
  hairline-border: "#eef0f4"
  control-border: "#e2e8f0"
  strong-border: "#cbd5e1"
  ink-primary: "#0f172a"
  ink-default: "#1f2937"
  ink-secondary: "#475569"
  ink-muted: "#64748b"
  ink-faint: "#94a3b8"
  status-success: "#15803d"
  status-success-bg: "#f0fdf4"
  status-warning: "#b45309"
  status-warning-bg: "#fffbeb"
  status-danger: "#b91c1c"
  status-danger-bg: "#fef2f2"
  status-info: "#1d4ed8"
  status-info-bg: "#eff6ff"
typography:
  display:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif"
    fontSize: "1.75rem"
    fontWeight: 600
    lineHeight: 1.2
    letterSpacing: "-0.015em"
    fontFeature: "tnum"
  headline:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif"
    fontSize: "1.25rem"
    fontWeight: 600
    lineHeight: 1.3
    letterSpacing: "-0.015em"
  title:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif"
    fontSize: "0.9375rem"
    fontWeight: 600
    lineHeight: 1.35
    letterSpacing: "0em"
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif"
    fontSize: "0.84375rem"
    fontWeight: 400
    lineHeight: 1.5
    letterSpacing: "0em"
  label:
    fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif"
    fontSize: "0.78125rem"
    fontWeight: 500
    lineHeight: 1.4
    letterSpacing: "0em"
  mono:
    fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Liberation Mono', monospace"
    fontSize: "0.78125rem"
    fontWeight: 400
    lineHeight: 1.5
    letterSpacing: "0em"
    fontFeature: "tnum"
rounded:
  sm: "6px"
  md: "8px"
  lg: "10px"
  xl: "12px"
  pill: "999px"
spacing:
  xs: "6px"
  sm: "10px"
  md: "14px"
  lg: "18px"
  xl: "24px"
components:
  button-primary:
    backgroundColor: "{colors.dubbo-teal}"
    textColor: "{colors.pure-surface}"
    rounded: "{rounded.sm}"
    padding: "5px 14px"
  button-secondary:
    backgroundColor: "{colors.pure-surface}"
    textColor: "{colors.ink-default}"
    rounded: "{rounded.sm}"
    padding: "5px 14px"
  panel-card:
    backgroundColor: "{colors.pure-surface}"
    textColor: "{colors.ink-default}"
    rounded: "{rounded.lg}"
    padding: "18px"
  panel-header:
    backgroundColor: "{colors.subtle-chrome}"
    textColor: "{colors.ink-primary}"
    padding: "13px 18px"
  meta-chip:
    backgroundColor: "{colors.hover-slate}"
    textColor: "{colors.ink-secondary}"
    rounded: "5px"
    padding: "1px 8px"
  status-badge-active:
    backgroundColor: "{colors.status-success-bg}"
    textColor: "{colors.status-success}"
    rounded: "{rounded.pill}"
    padding: "1px 9px"
  input-field:
    backgroundColor: "{colors.pure-surface}"
    textColor: "{colors.ink-default}"
    rounded: "{rounded.sm}"
    padding: "4px 11px"
  nav-item-active:
    backgroundColor: "{colors.hover-slate}"
    textColor: "{colors.dubbo-teal}"
    rounded: "{rounded.sm}"
    padding: "9px 12px"
---

# Design System: Dubbo Admin Console

## Overview

**Creative North Star: "The Precision Control Plane"**

Dubbo Admin Console is a high-density operational interface built for engineers who inspect live microservice fleets and ship sensitive traffic rules under pressure. Its aesthetic philosophy is refined and restrained: quiet Slate neutral layers establish clear spatial hierarchy while the dynamic Dubbo Teal primary accent signals primary actions, active navigation, and live selection without competing against cluster telemetry or YAML diffs.

Every screen adheres to Operate-mode discipline. Surfaces stay flat at rest, delineated by crisp hairline borders rather than heavy drop shadows. Identifiers, IP addresses, service interfaces, and rule versions are typeset in crisp monospace with tabular numerals so columns align down the eye-line. Motion is fast and functional (150ms) to confirm state transitions without delaying operator flow.

**Key Characteristics:**
- Three-tier light neutral canvas (`Canvas Mist` → `Pure Surface` → `Subtle Chrome`) paired with a single dynamic brand accent (`Dubbo Teal`, user-customizable via `--da-primary`).
- Flat-by-default containers framed by `1px` hairlines (`#eef0f4`) with soft shadows reserved strictly for overlays, popovers, and hover lift.
- Monospace + tabular-numeral precision for all operational identifiers, IPs, ports, timestamps, version numbers, and metrics.
- Shared workbench anatomy across Cluster Overview, Resource Details, Service Debug, Traffic Governance, and Version Diff views.

## Colors

The palette is built on cool Slate neutrals and a single dynamic Dubbo Teal accent, with muted semantic tints strictly reserved for operational states.

### Primary
- **Dubbo Teal** (`--da-primary`, default `#17b392`): Used exclusively for primary call-to-action buttons, active navigation indicators, clickable entity links, focus rings, top progress bar, and soft-tinted rule chips (`color-mix` at 10% over white). Users can customize this accent in Account Preferences; contrast text (`--da-primary-contrast`) automatically adapts to pure white or deep ink.

### Neutral
- **Canvas Mist** (`#f5f7fa`): Application viewport canvas behind main content panels and the Login stage.
- **Pure Surface** (`#ffffff`): Primary content panels, tables, sidebar rail, top header bar, and modal/drawer bodies.
- **Subtle Chrome** (`#fafbfc`): Toolbar strips, table headers, panel headers, key-value label cells, sidebar sub-navigation, and sticky action footers.
- **Hover Slate** (`#f1f5f9`): Interactive hover fills for icon buttons, menu items, and neutral metadata capsules.
- **Hairline Border** (`#eef0f4`): Structural panel boundaries, table row dividers, and internal section separators.
- **Control Border** (`#e2e8f0`): Input fields, Monaco editor frames, secondary buttons, and metadata chip outlines.
- **Strong Border** (`#cbd5e1`): Interactive hover border emphasis on cards and inputs.
- **Ink Primary** (`#0f172a`): Page titles, KPI figures, panel headings, and active breadcrumb targets.
- **Ink Default** (`#1f2937`): Standard table cell values, prose, and form values.
- **Ink Secondary** (`#475569`): Form labels, table header labels, and metadata tag copy.
- **Ink Muted** (`#64748b`): Key-value keys, timestamps, breadcrumbs, and secondary hints.
- **Ink Faint** (`#94a3b8`): Empty cell placeholders (`—`), footer copyright, and subtle chrome icons.

### Semantic Status
- **Status Success** (`#15803d` on `#f0fdf4`): Enabled rules, registered instances, active probes, and latest recorded version cards.
- **Status Warning** (`#b45309` on `#fffbeb`): Starting/draining states and unconfigured dashboard notices.
- **Status Danger** (`#b91c1c` on `#fef2f2`): Destructive actions (delete, logout), failed invocations, and error states.
- **Status Info** (`#1d4ed8` on `#eff6ff`): Informational banners and version badges.

### Named Rules
**The One-Accent Restraint Rule.** The primary accent (`--da-primary`) never appears as solid-filled decoration on cluster tags, labels, or inactive badges. Metadata tags use neutral `Hover Slate`; high-saturation accent stays reserved for primary CTAs, active selection, and entity links.

**The Live-Token Rule.** Never hardcode link blues (`#0a90d5`) or static accent hexes in components; always bind to `var(--da-primary)` or `var(--da-primary-soft)` so custom user themes propagate everywhere without seams.

## Typography

**Display & Body Font:** System sans-serif stack (`-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif`) for crisp native rendering across English and Simplified Chinese.
**Label / Code / Identifier Font:** Monospace stack (`ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Liberation Mono', monospace`).

**Character:** Tight, utilitarian, and instantly legible across dense bilingual tables. Fixed pixel/rem steps avoid fluid heading distortion inside sidebars and split panes.

### Hierarchy
- **Display** (600, `28px`, line-height `1.2`, tabular-nums): Cluster Overview KPI figures only.
- **Headline** (600, `18px–20px`, line-height `1.3`, tracking `-0.015em`): Login title and top-level workbench headings (`Managed Services`).
- **Title** (600, `14px–15.5px`, line-height `1.35`): Panel headers, tab detail entity names, and section headers.
- **Body** (400, `13.5px`, line-height `1.5`): Table cells, form values, and operational copy.
- **Label** (500, `12px–13px`, line-height `1.4`): Form labels, table column headers, key-value keys, and status pills.
- **Mono** (400/500, `12.5px`, tabular-nums): Service interfaces, rule names, IP addresses, ports, timestamps, version badges (`v1`), and YAML/JSON code.

### Named Rules
**The Tabular Telemetry Rule.** Every numeric column (instance counts, QPS, RT, totals, ports, percentages, timestamps) must use `font-variant-numeric: tabular-nums` (`.da-tabular`) so values scan vertically without jitter.

## Layout

The application shell uses a persistent fixed-height viewport frame (`100vh`) with a collapsible `240px` light sidebar rail on the left (hosting account preferences and the documentation link in its footer), a `60px` three-zone header bar (collapse trigger, global search, registry context switcher), a compact breadcrumb bar, a single vertically scrollable `.layout-content` canvas (`padding: 12px 20px 18px`), and a quiet centered footer.

- **Page Rhythm:** Sibling panels stack with a `14px–16px` vertical gap; inner panel bodies use `16px–18px` padding; panel headers use `13px 18px`.
- **Responsive Breakpoints:**
  - `≤ 1024px`: Three-column overview KPI/chart grids and two-column key-value grids collapse cleanly to single column.
  - `≤ 960px`: Key-value detail grids collapse to 1 column; Rule Diff Editor defaults to Inline view instead of Split Side-by-Side.
  - `≤ 900px`: Top header hides the registry switcher text label and narrows global search width; xDS master-detail workspace stacks vertically.
  - `≤ 768px`: Config workbench side navigation collapses into a horizontal wrapped pill row above the form.
- **Single-Scroller Discipline:** `.layout-content` owns page scrolling; nested list containers and overview wrappers avoid redundant inner vertical scrollbars, while `GrafanaPage` dynamically calculates height against its active scroll boundary with a `420px` usable floor.

## Elevation & Depth

Surfaces are **flat by default**. Spatial separation comes from tonal contrast (`Canvas Mist` behind `Pure Surface` panels) and `1px solid #eef0f4` hairlines rather than drop shadows.

### Shadow Vocabulary
- **Hover Lift** (`box-shadow: 0 4px 12px rgba(15, 23, 42, 0.06)`): Applied subtly on interactive clickable KPI cards on hover alongside a `-1px` translate.
- **Overlay Elevation** (`box-shadow: 0 8px 24px rgba(15, 23, 42, 0.09)`): Applied to floating overlays such as the Login card, Popovers, Dropdowns, and Modals.

### Named Rules
**The Flat-By-Default Rule.** Static panels, detail cards, and nested sub-sections never carry drop shadows or hard-offset shadows (`8px 8px 4px` is explicitly prohibited). Elevation appears only for floating overlays or transient hover feedback.

## Shapes

- **Panels & Containers:** Gently rounded corners (`10px` radius) with `1px solid #eef0f4` hairlines and `overflow: hidden` so internal `#fafbfc` header/footer bands sit flush against the outer border.
- **Inner Panes & Editors:** Slightly tighter corners (`8px` radius) with `1px solid #e2e8f0` borders (Monaco YAML/JSON panes, Diff editors, Login locale switcher).
- **Controls & Interactive Rows:** Crisp `6px` radius for buttons, inputs, sidebar menu items, and icon buttons.
- **Status Badges & Counters:** Full pill silhouette (`999px` radius) with a `6px` leading status dot; technical metadata chips use a softer rectangular `5px` radius to visually separate metadata from live status.

## Components

### Buttons
- **Shape:** Gently rounded (`6px` radius).
- **Primary:** `Dubbo Teal` (`--da-primary`) background, high-contrast ink (`--da-primary-contrast`), medium weight (`500`).
- **Secondary / Default:** `Pure Surface` background, `1px solid #e2e8f0` border, `Ink Default` text; shifts to primary border and soft tint on hover.
- **Danger / Destructive:** Used on delete and logout actions (`#dc2626`) with confirmation popconfirms for irreversible rule deletions.
- **Icon Actions:** `28px–32px` square transparent buttons (`.da-icon-btn`, `.back-btn`, `.docs-link-btn`) that reveal `Hover Slate` or `primary-soft` fill on hover and a `2px` primary focus ring on keyboard focus.

### Panels & Key-Value Grids
- **Corner Style:** `10px` radius (`.da-panel`), flat `1px solid #eef0f4` border, zero resting shadow.
- **Header & Footer:** Optional `#fafbfc` top header bar (`.da-panel-header`) and `#fafbfc` bottom action footer (`.da-action-footer`).
- **Key-Value Grid (`.da-kv-grid`):** 2-column responsive grid where each row pairs a fixed `156px` `#fafbfc` key cell with a clean value cell supporting monospace copy actions—used uniformly across Cluster Overview, Application/Instance Details, Traffic Rule Details, and Rollback Confirmations.

### SearchTable & Entity Links
- **Container:** Unified `.da-panel` housing a `#fafbfc` responsive Flex filter bar (`allow-clear` inputs, right-aligned primary actions, Popover-based column visibility selector) above a crisp white Ant Design table with `#fafbfc` headers and simple empty states.
- **Entity Links (`.da-entity-link`):** Primary-colored medium-weight monospace text without decorative icons; reveals a `primary-soft` pill highlight and offset underline on hover.

### Chips & Status Badges
- **Metadata Chips (`.da-meta-tag`):** `Hover Slate` fill (`#f1f5f9`), `1px solid #e2e8f0` border, `Ink Secondary` text, `5px` radius—used for clusters, scopes, versions, and labels.
- **Rule Summary Chips (`.da-rule-chip`):** Soft `10%` primary tint fill with `28%` primary border and monospace primary ink—used for traffic match conditions.
- **Status Badges (`.da-status-badge`):** Full pill (`999px`) with a `6px` leading status dot and soft semantic tint (`is-active`, `is-inactive`, `is-warning`, `is-danger`).

### Navigation & Tabbed Detail Shell
- **Sidebar:** `240px` white rail with right hairline, branded top logo bar adapting ink contrast to `--da-primary`, 100% locally bundled `@ant-design/icons-vue` Outlined icons (`NavIcon`, with `CodeSandboxOutlined` for Applications, `CloudServerOutlined` for Instances, and `ApiOutlined` for Services), and bottom account preferences popover (language pills, theme color picker, documentation link, logout).
- **Tab Detail Header:** White `10px` bordered card featuring an interactive `32×32` back button, a tinted kind badge (`.da-tab-slot-kind`), monospace entity title with one-click copy, optional lifecycle badge, and flush bottom tabs.

### Rule Workbench & Version Diff Viewer
- **Editor Pane (`.da-editor-pane`):** `8px` bordered frame topped with a `#fafbfc` header showing language badge (`YAML` / `JSON`), latest recorded version pill, copy button, and Version History trigger.
- **Version History Drawer & Diff Modal:** Timeline-styled history cards inside a right drawer highlighting the latest recorded version in soft green; Diff modal provides segmented pill controls for Compare Target (`Diff current` / `Diff previous`), Format (`YAML` / `JSON`), and Layout (`Split` / `Inline`).

## Do's and Don'ts

### Do:
- **Do** use CSS tokens from `ui-vue3/src/styles/tokens.less` (`--da-primary`, `--da-bg-subtle`, `--da-border-subtle`, `--da-text-secondary`) for all new and updated views.
- **Do** wrap list, detail, topology, editor, and observability surfaces in `.da-panel` with `#fafbfc` headers/footers and `1px` hairlines.
- **Do** render operational identifiers, IPs, ports, rule names, and versions in `.da-mono` and numeric metrics/timestamps in `.da-tabular`.
- **Do** provide both English (`en.ts`) and Simplified Chinese (`zh.ts`) i18n keys for every user-facing label, tooltip, and empty state.
- **Do** keep transitions at `150ms` and honor `prefers-reduced-motion`.

### Don't:
- **Don't** use hard-offset or heavy block shadows (`._detail` `8px 8px 4px`) or nest dashed cards inside cards.
- **Don't** hardcode `#0a90d5`, `#fafafa`, or Element Plus variables (`--el-*`) anywhere in Vue components.
- **Don't** place paperclip icons (`attach-file-rounded`) or bold `<b>` wrappers on table navigation links.
- **Don't** apply full-saturation `:color="PRIMARY_COLOR"` tags to clusters, labels, or non-interactive metadata lists.
- **Don't** use floating corner buttons that overlap table pagination or sticky action footers.
