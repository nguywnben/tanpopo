# 11 — API, Host ABI, CLI, Astryx Neutral Console, Localization & Accessibility Contracts

- **Document ID:** `TEEP-03-DOC-11`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture` *(based on accepted `TEEP-02C` head `d29ddd4da579e5a43b91ead012811b692eff60c7`)*
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** *(All target `ADR-CAND-*` records have status **`PROPOSED`**; `QA-005` remains incomplete; `FND-*`, `DEF-*`, `PG-*`, and `RR-*` remain open; `GATE-REL-07` remains **`BLOCKED`**).*
- **Governed Domains & Features (`SCEN-E`):** `DOM-16` (`FEAT-098, 099`), `DOM-17` (`FEAT-104`), `DOM-20` (`FEAT-119..124`), plus cross-plane OpenAPI 3.1, `runtime.proto` `v1.1`, and CLI contracts across all `26` domains
- **Cross-References:** [`00-ARCHITECTURE-INDEX.md`](./00-ARCHITECTURE-INDEX.md) · [`01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md`](./01-INTAKE-RECONCILIATION-AND-ARCHITECTURAL-PRINCIPLES.md) · [`02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md`](./02-SYSTEM-CONTEXT-PLANES-AND-DEPLOYMENT-TOPOLOGIES.md) · [`07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md`](./07-GATEWAY-PROTOCOLS-REALTIME-MEDIA-AND-ROUTING-ARCHITECTURE.md) · [`08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md`](./08-AGENTIC-INFRASTRUCTURE-MCP-A2A-PROMPTS-EVALS-AND-RAG.md) · [`09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md`](./09-EXTENSION-HOST-POLYGLOT-SDK-DECLARATIVE-UI-AND-MARKETPLACE.md) · [`10-OBSERVABILITY-RESILIENCE-GITOPS-BACKUP-AND-FLEET-ARCHITECTURE.md`](./10-OBSERVABILITY-RESILIENCE-GITOPS-BACKUP-AND-FLEET-ARCHITECTURE.md) · [`12-ADR-REGISTER/00-ADR-INDEX.md`](./12-ADR-REGISTER/00-ADR-INDEX.md) (`ADR-CAND-08`, `ADR-CAND-11`, `ADR-CAND-15`, `ADR-CAND-26A` — **`PROPOSED`**) · [`13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md`](./13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md) · [`17-OPEN-CONFLICTS-AND-FOUNDER-DECISION-AGENDA.md`](./17-OPEN-CONFLICTS-AND-FOUNDER-DECISION-AGENDA.md)

---

## 1. OpenAPI 3.1, `--admin-listen` Isolation & Additive `runtime.proto` `v1.1` Contracts

### 1.1 Candidate OpenAPI 3.1 Deltas & Bidirectional Router Parity Gate (`targeting FND-006, PG-004`, `NFR-016`)

In frozen RC9 (`ac9ae87a` `[SOURCE_VERIFIED]`), `openapi/admin-v1.yaml` declares `112` operations while `internal/admin/http/server.go:477-611` registers `108` (`leaving 4 routes returning HTTP 404` because `openapi_contract_test.go:258` asserted `srv.Routes() ⊆ spec.Paths` in one direction only). Target `v1.0.0` enforces **bidirectional set equality (`spec.Operations == router.RegisteredOperations`)** in Stage 0 CI across both `openapi/admin-v1.yaml` and `openapi/dataplane-v1.yaml`:

| Contract Group | Candidate OpenAPI 3.1 Endpoints & Wire Semantics (`[DESIGN_PROPOSAL]`) | Security, Concurrency & Targeted Debt |
|---|---|---|
| **1. Remediating All `4` RC9 `404` Admin Routes (`FND-006`)** | • `GET /admin/v1/openapi.json` (serves embedded canonical `admin-v1` JSON)<br/>• `POST /admin/v1/diagnostics/smoke-test` (hermetic loopback/connection smoke check `FEAT-099`)<br/>• `POST /admin/v1/diagnostics/support-bundle` (redacted `JCS`-signed diagnostic zip `FEAT-099`)<br/>• `PUT /admin/v1/settings/retention` (`If-Match` retention TTL config driving `ttl.Cleaner` `FEAT-051`) | Session / `pat_tp_*` / `sak_tp_*` RBAC + `X-CSRF-Token` on cookie mutations; targets `FND-006`. |
| **2. Ordinary Resource Lifecycle Parity (`FEAT-120`, `PG-004`, `BRULE-049`)** | Uniform `GET /{col}/{id}`, `PATCH /{col}/{id}`, `POST /{col}/{id}:{deprecate\|drain\|disable\|retire}`, and `DELETE /{col}/{id}` across **Connections (`LC-01`)**, **Models & Deployments (`LC-02`)**, **Routes (`LC-03`)**, **Budgets (`DELETE /budgets/{id}`)**, **Policies (`GET/DELETE /policies/{id}`)**, **MCP Servers (`LC-14`)**, **A2A Agents (`LC-15`)**, **Environments**, and **OrgUnits**. | Mutating calls require `If-Match` (`412 Precondition Failed` on stale `ETag`); `DELETE` returns `409 resource_in_use` with `BlastRadiusSummary` when active consumers exist. |
| **3. Enterprise IAM, Privacy, Legal Hold, Extension UI & Fleet (`Plane 4`)** | `/scim/v2/{Users,Groups,ServiceProviderConfig}` (`scim_tp_*` bearer), `/admin/v1/auth/{oidc,saml,webauthn}/*`, `/admin/v1/privacy/subjects/{id}` (`DELETE`), `/admin/v1/legal-holds/*` (`5D` dual-custody `LC-12`), `GET /admin/v1/extensions/{id}/ui-data/{sourceId}` & `POST /admin/v1/extensions/{id}/ui-actions/{actionId}`, `/admin/v1/revisions/*` (`diff`, `rollback`), `/admin/v1/what-if:simulate`, `/admin/v1/topology/blast-radius`, `/admin/v1/chaos/drills`, `/admin/v1/fleet/{spokes,promotions,directives}`, `/admin/v1/advisories`. | Non-disclosing `404`/`403` cross-tenant barrier (`BRULE-030`); high-risk actions require Four-Eyes `X-Tanpopo-Approval-Id` (`BRULE-031`). |
| **4. Expanded Data-Plane & Agentic Mesh (`Planes 1..3`)** | `/v1/responses/*`, `/v1/conversations/*`, `/v1/messages/*`, `/v1beta/models/*`, `/v1/{files,batches,realtime,images/*,videos/*,audio/*,ocr,fim/completions,moderations,sts/token}`, method/query-preserving `/native/{dialect}/*`, dual-stack `/mcp`, and LF `A2A v1.0.0` (`/.well-known/agent-card.json`, `/message:send`, `/message:stream`, `/tasks/*`, plus `/a2a/{projectSlug}/{agentSlug}/*` & `/{tenant}/*` — `0` `/a2a/tasks` debt). | Plane-scoped `vk_tp_*` (`PROVIDER` vs `MCP` vs `A2A` `PG-012`), `Idempotency-Key` digest guard (`BRULE-011`), `Trailer: X-Tanpopo-Usage-Accuracy`. |

### 1.2 Dedicated `--admin-listen` Physical Listener Isolation (`DEC-CAND-14=A`, `FEAT-098`, `targeting FND-019`)

- When `--admin-listen <addr>` (`TANPOPO_ADMIN_LISTEN_ADDR`) is unset (`Mode A` default), a single `http.Server` mux serves Planes 1..4 on `--listen`.
- When `--admin-listen` is configured, `cmd/tanpopo/serve.go` instantiates two physically separate `http.Server` instances with independent TLS certificate / client-CA `mTLS` profiles:
  1. **Data-Plane Router (`--listen`):** Registers Planes 1..3 only; requests to `/admin/*`, `/scim/*`, `/setup`, or `/login` hit the default `404` handler (`0` header/status leak that an Admin Plane exists).
  2. **Control-Plane Router (`--admin-listen`):** Serves `/admin/v1/*`, `/scim/v2/*`, and the embedded Astryx Neutral SPA; drains *after* `--listen` finishes in-flight Data-Plane streams during `SIGTERM`, and is verified `1:1` by `tanpopo doctor` (`resolving internal/cli/support/doctor.go:154` ghost check `[SOURCE_VERIFIED]`).

### 1.3 Additive `runtime.proto` `v1.1` Host-Extension ABI Evolution (`ADR-CAND-08`, `ADR-CAND-11` `PROPOSED`, `CONF-T03-03`)

1. **Zero-Float `MediaUsage` Remediation (`CONF-T03-03`):**
   - `proto/tanpopo/extension/v1/runtime.proto:200-201` (`[SOURCE_VERIFIED]`) currently defines `double audio_input_seconds = 3` and `double audio_output_seconds = 4`.
   - `runtime.proto` `v1.1` marks fields `3` and `4` `[deprecated = true]` (the Host ABI boundary rejects non-zero IEEE-754 float values from `abi_version >= "1.1"` manifests with `ABI_FLOAT_PROHIBITED`) and appends standardized tags `7..12`: `uint64 audio_input_millis = 7; uint64 audio_output_millis = 8; uint64 video_duration_millis = 9; uint64 tts_utf8_chars = 10; uint64 search_grounding_queries = 11; string raw_cost_override_pico_str = 12;` (for verified upstream surcharge pass-through gated by `±25%` anomaly checks).
2. **Additive Category RPCs:** Appends `DiscoverModels` (`FEAT-019`), `EvaluateAuth` (`#2`), `ScoreCandidates` (`#3`), `EvaluateStreamWindow` (`#4`), `LookupSemanticCache` / `StoreSemanticCache` (`#5`), `TransformContext` (`#6`), `ExportTelemetryBatch` (`#7`), `FormatNotification` (`#8`), `ParseCatalogFeed` (`#9`), `InvokeToolConnector` (`#10`), and `EvaluateAgentMiddleware` (`#11`) without renumbering any `v1.0` RPC or message field.

---

## 2. CLI Architecture, `TokenVerifier` Wiring & Break-Glass Boundaries (`FEAT-123`, `BRULE-049`)

### 2.1 Fixing Remote `401` (`FND-012`), `tanpopo login` & Dual-Engine Local Parity

1. **Wiring `ServerConfig.TokenVerifier` (`targeting FND-012 / DEF-004`):**
   - `cmd/tanpopo/serve.go:1008` wires `iam.NewTokenVerifier` validating hashed `pat_tp_*` (Personal Access Tokens) and `sak_tp_*` (Service Account Keys) with `O(1)` blind-index lookup (`ADR-CAND-12` `PROPOSED`), enabling all `11` existing `internal/cli/remote` commands plus full ordinary lifecycle CRUD, `tanpopo eval run`, `tanpopo config export|diff|plan|apply`, `tanpopo pack plan|apply`, and `tanpopo org trust-policy` across `--output table|json|yaml`.
   - Adds `tanpopo login` (OIDC Device/PKCE flow or interactive `pat_tp_*` prompt) storing credentials in OS keyring or `0600` `$XDG_CONFIG_HOME/tanpopo/credentials.json` (`never CLI argv`), enforcing `HTTPS` for non-loopback hosts, and certifying against a live `tanpopo serve` subprocess (`targeting FND-020`).
2. **Dual-Engine (`SQLite` + `PostgreSQL 16`) Local Ops Parity:**
   - Refactors `internal/cli/ops` (`vault rotate-kek`, `backup create|verify|restore`, `bundle import|export`, `tenant shred`, `admin reset-owner`, `admin verify-state`) onto a unified `storage.OpenAdminMaintenanceStore(ctx, dsnOrPath)` abstraction supporting both SQLite WAL and PostgreSQL 16 (`resolving RC9's 5 SQLite-only CLI commands`).

### 2.2 Explicit Ordinary Lifecycle vs Local Break-Glass Boundary (`BRULE-033, 049, 053, 055`)

| Operation Class | Supported Surfaces | Representative Commands / Workflows | Hard Security & Non-Resurrection Boundaries |
|---|---|---|---|
| **Ordinary Lifecycle & Governance Operations** | **All `4` Surfaces (`1:1` Parity):** Web Console, Admin API, Remote CLI, GitOps/Terraform | Create/inspect/update/deprecate/drain/disable/retire/delete Connections, Models, Routes, VKeys, Budgets, Policies, Prompts, MCP Servers, A2A Agents, Extensions, Notifications, Backups, Fleet Promotions. | Enforces session/`pat_tp_*`/`sak_tp_*` RBAC + monotonic `ABAC`, `If-Match`, Four-Eyes (`BRULE-031`), and `JCS` audit logging. |
| **Local Authenticated Break-Glass Recovery** | **Local Host CLI / Operator Runbook ONLY** (`0` network API exposure) | `tanpopo admin reset-owner` (locked-out solo/IdP outage recovery), `tanpopo vault rotate-kek --offline`, `tanpopo backup verify-offline`, `tanpopo admin verify-state`. | Requires OS-level root/owner access to host DB + KMS/KEK; emits high-severity `SYSTEM` `JCS` audit event. **UNCONDITIONALLY INCAPABLE (`0` flags/code paths) of resurrecting crypto-shredded organizations (`FEAT-074`), `GDPR`-erased subjects (`FEAT-135`), destroyed `DEK`s/secrets, or `REVOKED` credentials (`BRULE-033, 055`).** |

---

## 3. Astryx Neutral Web Console v2, `<= 250 KB` Bundle Budget, `15`-Locale i18n & `WCAG 2.2 AA` (`DEC-CAND-15`, `17=A`, `ADR-CAND-15` `PROPOSED`)

### 3.1 Reconciling `AGENTS.md` Astryx Rules with Operational Token-Bridged Primitives (`targeting FND-019`, `CONF-T03-02`)

```mermaid
flowchart TB
    Root["Root Astryx Theme Provider (neutral, light|dark across /setup, /login & Shell)"]
    Fonts["Self-Hosted Google Sans OFL-1.1 .woff2 (local-google-sans-fonts.css — 0 CDN; remove unused @fontsource/figtree)"]
    Core["Layer A: Official @astryxdesign/core v0.7.16 Primitives (Button, TextInput, Selector, Dialog, Drawer, TabList, Badge=NumericCountsOnly, Banner, MoreMenu, CommandPalette)"]
    Bridge["Layer B: 7 Sanctioned .tp-* Operational Layout Primitives (shell, rail, topbar, responsive-table, metric-strip, topology-canvas, diff-viewer) + PermissionBoundary & StatusPill"]
    Pages["Core Domain Workspaces + Lazy ExtensionDeclarativeRenderer (/ui-data/{sourceId} & /ui-actions/{actionId}; 0 raw div/#hex/px in pages/*)"]

    Root --> Fonts & Core & Bridge
    Core & Bridge --> Pages
```

- **Formal Composition Rule (`ADR-CAND-15` `PROPOSED`):** Feature pages (`web/console/src/pages/*`) and `ExtensionDeclarativeRenderer` (`fetching via GET /admin/v1/extensions/{id}/ui-data/{sourceId} and mutating via POST /admin/v1/extensions/{id}/ui-actions/{actionId}`) compose `100%` from `@astryxdesign/core` components, `<PermissionBoundary>`, typographic `StatusPill`, and the **`7` sanctioned `.tp-*` operational layout primitives (`shell, rail, topbar, responsive-table, metric-strip, topology-canvas, diff-viewer`)** styled exclusively via `tokens.css` variables (`0` warm beige/ochre hexes, `0` horizontal top nav bar, `0` orange active rail stripe, `0` dotted/framed status badges, and `0` `overflow-x: hidden/clip` on `html` or `body` — enforced by `scripts/ci/check.go --ui-layout` and `npx astryx doctor --built dist`).

### 3.2 Initial JS Bundle Budget (`<= 250.00 KB` Gzip Ceiling vs `192.44 KB` RC9 Baseline, `NFR-015`)

Audited RC9 (`ff429fd0` / `ac9ae87a` `[RUNTIME_VERIFIED_SCOPED]`) measures **`192.44 KB` / `250.00 KB` gzip (`76.98%` used; `57.56 KB` headroom)** via `web/console/scripts/check-bundle-size.mjs`. Adding `SCEN-E` screens without regressions uses strict Vite `manualChunks` + lazy locale splitting:

| Chunk Tier | Contents | Loading Trigger | Gzip Budget Allocation (`[DESIGN_PROPOSAL]` / `[HYPOTHESIS]`) |
|---|---|---|---|
| **1. Initial Entry Shell (`Hard Gate <= 250.00 KB`)** | React 19 + `@astryxdesign/core` shell subset + `openapi-fetch` + `ConsoleShell` + URL-synced `ScopeStore` + `<PermissionBoundary>` + `/login` & `/setup` + canonical `en.json` fallback (`decoupling the other 14 locale JSON files ~1.2 MB raw into local async chunks!`). | Synchronous (`dist/index.html` `<script>` tags) | **`~155 – 188 KB` gzip** (`>= 62 KB` safety margin below `250.00 KB` hard CI gate) |
| **2. Offline Per-Locale Catalogs (`14` chunks)** | `zh-Hans`, `zh-Hant`, `de`, `es`, `fr`, `id`, `it`, `ja`, `ko`, `pt`, `ru`, `th`, `tr`, `vi` (`go:embed` local `/assets/locale-*.js`, `0` CDN). | Loaded once before first paint when active locale `!= en` | **`~8 – 14 KB` gzip** per single active locale |
| **3. Core Workspace Route Chunks** | `Overview`, `Providers`, `Models`, `Routes`, `Access`, `FinOps`, `Traces`, `MCP`, `A2A`, `Prompts/Evals`, `Security/LegalHolds`, `Notifications`, `Operations/Fleet`. | `React.lazy()` on route navigation | `~12 – 38 KB` gzip per route |
| **4. Heavy Interactive Studio Chunks** | `ExtensionDeclarativeRenderer`, `TopologyBlastRadiusChunk` (`INN-03`), `WhatIfDiffSimulatorChunk` (`INN-01`), `PlaygroundRealtimeChunk` (`FEAT-124, 127`), `ChaosStudioChunk` (`INN-05`), `MarketplaceCatalogChunk`. | On-demand route/drawer open | `~20 – 45 KB` gzip per studio |

### 3.3 Complete Remediation Architecture for `PG-001 .. PG-014` (`targeting FND-017`)

*(All `14` gaps remain tracked as open QA targets until verified by 3-browser Playwright E2E in `TEEP-04+` per `BRULE-060`):*

| Gap ID | Root Cause in RC9 (`[RUNTIME_VERIFIED_SCOPED]`) | Target Architectural Fix in Console v2 / CLI (`[DESIGN_PROPOSAL]`) |
|---|---|---|
| **`PG-001`** | `AccessPage` Add Member preselects `DEVELOPER`. | Initialize role `MultiSelector` to `[]` (empty) with live effective-permission preview. |
| **`PG-002`** | Expired 15m Playground VKeys show `Active`. | Project `effective_status = expires_at_ms <= now ? 'EXPIRED' : status` in API DTO + wire VKey reaper (`LC-04`). |
| **`PG-003`** | `vi` FinOps/MCP screens leak raw English enums (`PROJECT`, `MONTHLY`). | Route all DTO enum values through typed `tEnum(category, value)` + **TS AST lint gate in `check-i18n.mjs`** failing CI on raw enum JSX interpolation. |
| **`PG-004`** | Missing delete/retire UI & API for Models and MCP Servers. | Add `Deprecate`, `Drain`, `Disable`, `Retire`, and `Delete` (`MoreMenu` + `BlastRadius` modal) backed by §1.1 lifecycle endpoints. |
| **`PG-005`** | `F5` reload resets TopBar Org/Project/Env to default (`RR-012`). | Synchronize `?org=<id>&project=<id>&env=<id>` URL search params + `sessionStorage` fallback, validated against authorized `AdminSessionResponse` scopes. |
| **`PG-006`** | Playground `End session` leaves `pg-...` VKey active on server. | Await `POST /admin/v1/virtual-keys/{id}/revoke` (`plus pagehide keepalive fetch`) before clearing client state (`LC-04`). |
| **`PG-007`** | `OperationsPage` hides Valkey local-fallback & `0`-DP state (`RR-010`). | Render prominent top-of-shell/page `Banner tone="warning\|danger"` whenever `valkey_status != "HEALTHY"`, `active_dp_nodes < min_dataplane_nodes`, or `otlp_dropped_spans > 0`. |
| **`PG-008`** | `TANPOPO_OTLP_ALLOWED_CIDRS` missing from `serve --help`. | Register `--otlp-allowed-cidrs` Cobra flag + `check.go --cli-env-parity` gate verifying `100%` `TANPOPO_*` flag coverage. |
| **`PG-009`** | `TANPOPO_METRICS_SCRAPE_TOKEN` missing from `serve --help` & docs. | Register `--metrics-scrape-token` Cobra flag + operator runbook & `Infrastructure Doctor` check. |
| **`PG-010`** | `SecurityPage` Audit Log hides `SYSTEM` chain partition. | Render `SegmentedControl` (`Organization Chain` vs `Instance SYSTEM Chain`) for principals holding `OPERATOR` / `SECURITY_REVIEWER` permissions. |
| **`PG-011`** | `TEAM_ADMIN` switching to `No project` retains stale project members. | Key query cache by `(activeOrgId, projectId)` (`clearing state synchronously on scope change`) and bind heading to active scope level. |
| **`PG-012`** | Issue VKey modal preselects `PROVIDER` plane. | Default `planes` selection to `[]` with mandatory validation (`>= 1` plane explicitly chosen). |
| **`PG-013`** | Failed Connection Probe (`HTTP 200 {"valid": false}`) shows zero error (`RR-022`). | Render localized Astryx `Banner tone="danger"` displaying sanitized `failure_code`, `Infrastructure Doctor` hint, and `Probe failed` `StatusPill` (`BRULE-004`). |
| **`PG-014`** | `403` on `SecurityPage` still renders `"0"` empty state + ungated CTA. | Wrap every workspace section in **`<PermissionBoundary required={...}>`** that short-circuits unauthorized metric strips, `EmptyState`s, and mutation CTAs cleanly on `403` (`BRULE-030`, `DEF-080`). |

### 3.4 `15`-Locale Offline Localization, `WCAG 2.2 AA` & Progressive UX Disclosure (`BRULE-034, 050`, `NFR-013, 014`)

1. **Authoritative `15`-Locale Bundle (`CONF-T03-01`):**
   - Bundles **`zh-Hans, zh-Hant, de, en, es, fr, id, it, ja, ko, pt, ru, th, tr, vi`** (`100%` offline, `en` canonical source, BCP-47 negotiation mapping `pt-BR -> pt`, `zh-CN -> zh-Hans`, `zh-TW/HK -> zh-Hant`), script-accurate CJK/Thai font stacks in `tokens.css:109-142`, and a TopBar `UTC` <-> Local timezone switch rendering all IDs, hashes, latencies, and `Uint128Pico`/`micro-USD` amounts in `tabular-nums` monospace.
2. **Multi-Browser `WCAG 2.2 AA` & Viewport Contract (`NFR-013`, `COND-PO-04`):**
   - Certifies `0` critical/serious `axe-core` violations across **Chromium, Firefox, and WebKit**, `>= 4.5:1` text contrast in both Light and Dark modes, full keyboard operability (`Cmd/Ctrl+K` `CommandPalette`, roving tabindex, modal focus return, `aria-live="polite"` stream/toast announcements), and **`0` horizontal page scrollbar (`scrollWidth <= clientWidth`) across `320`, `375`, `768`, `1024`, `1440`, and `1920` CSS px**.
3. **Progressive `Solo -> Team -> Regulated Enterprise` Disclosure (`BRULE-034`, `FEAT-119`):**
   - **Solo Self-Hoster (`PER-01`):** Guided 3-step `/setup` (`populated from builtin.Catalog with inline trust-policy opt-in on unsigned builds, targeting FND-010`) reaches live Playground streaming in `< 90s` (`[HYPOTHESIS]`); single-Org/single-Project installs hide OrgSwitcher, OrgUnits, Four-Eyes queues, SAML/SCIM, Legal Holds, and Fleet menus until enabled.
   - **Team (`PER-02`):** Unlocks multi-project/env TopBar switcher, FinOps budgets, Prompt/Eval studio, and GitOps export.
   - **Regulated Enterprise (`PER-03..10`):** Activates hierarchical OrgUnits, OIDC/SAML/SCIM, Four-Eyes queues (`numeric rail Badge`), `5D` `WORM` Legal Holds, Sovereign Regional Cell telemetry, and Multi-Instance Fleet Hub governance.
