# 07 — User Journeys, Multi-Surface Parity & Astryx Neutral UX Requirements (`UJ-01` .. `UJ-36`)

- **Document ID:** `TEEP-02C-DOC-07`
- **Machine-Readable Companions:** [`data/workflows-and-user-journeys.json`](./data/workflows-and-user-journeys.json), [`data/workflows-and-user-journeys.csv`](./data/workflows-and-user-journeys.csv)

---

## 1. Established Astryx Neutral, Accessibility & 15-Locale Interaction Contract (`BRULE-045`, `049`, `050`)

- **Design System & Theme:** Official `@astryxdesign/core` + `@astryxdesign/theme-neutral` (`Neutral` Light & Dark modes synchronized across pre-login `/setup`/`/login`, post-login Console workspaces, and `100%` host-rendered Declarative Extension UIs under `DEC-CAND-17=A`).
- **Prohibited UI Anti-Patterns:**
  1. **No horizontal browser-style top navigation bar** — primary workspace navigation uses the collapsible vertical sidebar rail + `Cmd/Ctrl+K` `CommandPalette`.
  2. **No orange active sidebar indicator** — selected rail and tab states use restrained Astryx Neutral surface/text contrast tokens.
  3. **No dotted badges or decorative dotted frames** — `Badge` (`CountPill`) renders numeric counts only; `StatusPill` uses compact unframed semantic typography without dots or colored pills; notification indicators remain neutral except semantic `CRITICAL`/`ERROR` banners.
  4. **No arbitrary third-party JS or custom `<iframe>` escape hatches** on the Admin origin (`DEC-CAND-17=A`), no nested cards, no retired beige/ochre hexes, and no generic AI-generated dashboard clutter.
- **Accessibility & Viewport Guarantees:** `WCAG 2.2 AA` (`0` critical/serious `axe-core` violations), full keyboard + screen-reader navigation, single `<h1>` per route, `tabular-nums` monospace for IDs/hashes/durations/monetary amounts, and `0` horizontal page overflow at `320`, `375`, `768`, `1024`, `1440`, and `1920` px (`0` `overflow-x: hidden/clip` hacks on `html`/`body`).
- **15-Language Offline Localization:** English (`en`) canonical default, automatic browser/OS detection across all `15` supported locales (`en`, `vi`, `ja`, `ko`, `zh-Hans`, `zh-Hant`, `de`, `fr`, `es`, `pt-BR`, `it`, `nl`, `pl`, `tr`, `id`), persistent manual override in TopBar/user preferences, and `100%` localized enums, diagnostic guidance, notifications, and regional date/number formatting (targeting `PG-003` remediation).
- **Surface Parity vs Break-Glass Boundary (`BRULE-049`):** Ordinary lifecycle workflows (`Create`, `Read`, `Probe`, `Update`, `Deprecate`, `Drain`, `Disable`, `Retire`, `Delete`, `Diff`, `Rollback`) achieve full parity across **Web Console**, **Admin API**, **Remote CLI**, and **GitOps/Terraform**, whereas local break-glass recovery (`reset-local-owner`, HSM bootstrap unseal, offline recipient-private-key decryption under `DEC-CAND-13=A`) is explicitly local-CLI-only by security design and can **never** resurrect erased tenants, erased subjects, or destroyed keys (`BRULE-033`, `BRULE-055`).

---

## 2. Complete User Journey Catalog (`UJ-01` .. `UJ-36`)

| Journey ID | Group | Primary Persona | Journey Title | Linked `FEAT`s | Linked `BR`s | Verified `AC`s |
|---|---|---|---|---|---:|---:|
| **`UJ-01`** | `G1` | `PER-04` | **Drop-In OpenAI, Anthropic & Gemini Native SDK Migration With Zero Code Rewrite** | `FEAT-001`, `FEAT-002`, `FEAT-003`, `FEAT-004`, `FEAT-005`, `FEAT-006` *(+8)* | `25` | `28` |
| **`UJ-02`** | `G1` | `PER-03` | **Guided Provider Connection Setup via Preset Template & Actionable Probe Remediation** | `FEAT-009`, `FEAT-010`, `FEAT-011`, `FEAT-012`, `FEAT-013`, `FEAT-014` *(+3)* | `15` | `18` |
| **`UJ-03`** | `G1` | `PER-07` | **Inspecting Account-Entitled Models, Setting Sticky Negotiated Enterprise Rates & Auditing Provenance** | `FEAT-012`, `FEAT-017`, `FEAT-018`, `FEAT-019`, `FEAT-020`, `FEAT-021` *(+5)* | `17` | `18` |
| **`UJ-04`** | `G1` | `PER-03` | **Responding to Upstream Model Deprecation Using the Capability-Verified Migration Advisor** | `FEAT-018`, `FEAT-021`, `FEAT-022`, `FEAT-091`, `FEAT-092`, `FEAT-132` | `3` | `4` |
| **`UJ-05`** | `G1` | `PER-04` | **Submitting DLP-Scanned Files & Asynchronous Batch Inference Under BATCH_ESCROW** | `FEAT-006`, `FEAT-037`, `FEAT-125`, `FEAT-126` | `7` | `11` |
| **`UJ-06`** | `G1` | `PER-04` | **Launching Realtime Voice/Audio Sessions Across Constrained Token-Broker vs Governed BiDi Proxy Modes** | `FEAT-127` | `3` | `4` |
| **`UJ-07`** | `G1` | `PER-04` | **Generating & Editing Images, Polling Async Video Jobs, Synthesizing TTS, Transcribing Audio & Extracting OCR** | `FEAT-128`, `FEAT-129` | `6` | `10` |
| **`UJ-08`** | `G2` | `PER-02` | **Configuring Simple Cost/Latency Routing Presets and Graduating to SLO + KV-Cache Affinity Policies** | `FEAT-005`, `FEAT-008`, `FEAT-010`, `FEAT-016`, `FEAT-024`, `FEAT-025` *(+8)* | `23` | `17` |
| **`UJ-09`** | `G2` | `PER-03` | **Running Bounded Canary Splits, Shadow Traffic Envelopes & Opt-In Speculative Hedging Safely** | `FEAT-022`, `FEAT-027`, `FEAT-031`, `FEAT-035`, `FEAT-092` | `9` | `12` |
| **`UJ-10`** | `G2` | `PER-08` | **Containing Noisy-Neighbor Tenant Traffic Spikes & Upstream Brownouts Without Sibling Degradation** | `FEAT-016`, `FEAT-024`, `FEAT-025`, `FEAT-026`, `FEAT-028`, `FEAT-030` *(+8)* | `29` | `27` |
| **`UJ-11`** | `G2` | `PER-07` | **Managing Hierarchical Budgets, Burn-Rate Forecasts, Actual/Estimated/Unreconciled Chargeback & Cloud Bill Variance** | `FEAT-001`, `FEAT-004`, `FEAT-006`, `FEAT-007`, `FEAT-016`, `FEAT-017` *(+30)* | `70` | `63` |
| **`UJ-12`** | `G2` | `PER-03` | **Enabling Tenant-Isolated Exact & Semantic Caching, Monitoring Savings & Executing Instant Invalidation** | `FEAT-003`, `FEAT-044`, `FEAT-045`, `FEAT-046` | `9` | `9` |
| **`UJ-13`** | `G3` | `PER-04` | **Investigating Production Latency & Policy Rejections via Metadata-Only Faceted Traces & Live Tail** | `FEAT-001`, `FEAT-004`, `FEAT-007`, `FEAT-029`, `FEAT-033`, `FEAT-047` *(+9)* | `30` | `29` |
| **`UJ-14`** | `G3` | `PER-05` | **Authoring, Dry-Run Testing & Enforcing Pre-Egress PII/Secret/Injection Guardrails and Incident Reviews** | `FEAT-003`, `FEAT-054`, `FEAT-055`, `FEAT-056`, `FEAT-057`, `FEAT-058` *(+13)* | `36` | `35` |
| **`UJ-15`** | `G3` | `PER-06` | **Federating Workforce SSO (OIDC/SAML), Automating SCIM Offboarding & Delegating Multi-Level OrgUnit RBAC** | `FEAT-053`, `FEAT-060`, `FEAT-061`, `FEAT-062`, `FEAT-065`, `FEAT-066` *(+3)* | `19` | `17` |
| **`UJ-16`** | `G3` | `PER-03` | **Onboarding Secretless Kubernetes/SPIFFE/CI Workloads via WIF & Enforcing Monotonic ABAC Ceilings** | `FEAT-013`, `FEAT-023`, `FEAT-063`, `FEAT-064`, `FEAT-089`, `FEAT-094` *(+4)* | `19` | `19` |
| **`UJ-17`** | `G3` | `PER-05` | **Executing Four-Eyes High-Risk Approvals, Rotating External KMS KEKs & Safely Retiring Old Keys** | `FEAT-015`, `FEAT-058`, `FEAT-059`, `FEAT-065`, `FEAT-068`, `FEAT-070` *(+13)* | `31` | `21` |
| **`UJ-18`** | `G3` | `PER-10` | **Executing GDPR Subject Salt-Shredding, Managing Dual-Custody WORM Legal Holds & Exporting Compliance Evidence** | `FEAT-023`, `FEAT-042`, `FEAT-044`, `FEAT-051`, `FEAT-062`, `FEAT-068` *(+13)* | `35` | `32` |
| **`UJ-19`** | `G3` | `PER-03` | **Operating Sovereign Multi-Region Data-Plane Cells Across a 4-Hour Control-Plane WAN Partition** | `FEAT-009`, `FEAT-024`, `FEAT-030`, `FEAT-032`, `FEAT-034`, `FEAT-069` *(+4)* | `12` | `12` |
| **`UJ-20`** | `G4` | `PER-03` | **Registering MCP Servers, Testing Connections, Configuring Tool Permission Matrices & Progressive Tool Search** | `FEAT-075`, `FEAT-076`, `FEAT-077`, `FEAT-079`, `FEAT-080` | `11` | `12` |
| **`UJ-21`** | `G4` | `PER-05` | **Triaging MCP Tool Schema Rug-Pull Drift via Shadow Twin Canary & Approving Parameter-Bound SM-06 HITL Calls** | `FEAT-057`, `FEAT-076`, `FEAT-078`, `FEAT-081`, `FEAT-091`, `FEAT-112` *(+1)* | `13` | `12` |
| **`UJ-22`** | `G4` | `PER-03` | **Virtualizing Internal OpenAPI/GraphQL Specs & Supervised stdio Containers into Governed MCP Tools** | `FEAT-081`, `FEAT-082` | `5` | `6` |
| **`UJ-23`** | `G4` | `PER-04` | **Orchestrating Official A2A Multi-Agent Tasks, Inspecting Cross-Plane Causal Waterfalls & Aborting Runaway Swarms** | `FEAT-041`, `FEAT-079`, `FEAT-083`, `FEAT-084`, `FEAT-085`, `FEAT-086` *(+1)* | `15` | `16` |
| **`UJ-24`** | `G4` | `PER-02` | **Versioning Encrypted Prompts, Running Cassette/Shadow/CI Red-Team Evaluations & Promoting Aliases** | `FEAT-088`, `FEAT-089`, `FEAT-090`, `FEAT-091`, `FEAT-092`, `FEAT-093` *(+2)* | `16` | `18` |
| **`UJ-25`** | `G4` | `PER-04` | **Enforcing Embedding Space Locks, Safe Context Compaction & Caller-Scoped RAG Provenance Enrichment** | `FEAT-089`, `FEAT-130`, `FEAT-131`, `FEAT-132`, `FEAT-133` | `9` | `13` |
| **`UJ-26`** | `G5` | `PER-09` | **Scaffolding, Fuzz-Testing, UI-Previewing & Publishing a Polyglot .tpkg Extension to the Curated Marketplace** | `FEAT-028`, `FEAT-045`, `FEAT-081`, `FEAT-100`, `FEAT-102`, `FEAT-103` *(+3)* | `12` | `12` |
| **`UJ-27`** | `G5` | `PER-03` | **Discovering Marketplace Extensions, Reviewing Security Nutrition Labels & Installing From Git/OCI/Local/.tpbundle** | `FEAT-009`, `FEAT-010`, `FEAT-015`, `FEAT-018`, `FEAT-028`, `FEAT-045` *(+17)* | `39` | `35` |
| **`UJ-28`** | `G5` | `PER-06` | **Using Host-Rendered Declarative Astryx Extension Pages, Widgets, Reports & Localized Settings Forms** | `FEAT-103`, `FEAT-104`, `FEAT-121`, `FEAT-122` | `8` | `7` |
| **`UJ-29`** | `G5` | `PER-08` | **Configuring In-App, Email, Telegram & Slack/PagerDuty Notification Preferences, Quiet Hours & Digests** | `FEAT-038`, `FEAT-086`, `FEAT-095`, `FEAT-112`, `FEAT-113`, `FEAT-114` *(+5)* | `23` | `18` |
| **`UJ-30`** | `G5` | `PER-01` | **Completing < 90s [HYPOTHESIS] First-Time Self-Hosted Setup, Connecting Coding Agents & Switching 15 Locales** | `FEAT-002`, `FEAT-008`, `FEAT-011`, `FEAT-012`, `FEAT-018`, `FEAT-019` *(+22)* | `49` | `37` |
| **`UJ-31`** | `G5` | `PER-06` | **Managing Full Resource Lifecycles (Deprecate, Drain, Disable, Retire, Delete) Across Console, CLI & API** | `FEAT-014`, `FEAT-015`, `FEAT-021`, `FEAT-038`, `FEAT-056`, `FEAT-063` *(+13)* | `41` | `37` |
| **`UJ-32`** | `G6` | `PER-08` | **Running Upgrade Preflight, Maintenance Drain, Encrypted Backup Verification & Isolated Restore Drills** | `FEAT-036`, `FEAT-049`, `FEAT-051`, `FEAT-059`, `FEAT-070`, `FEAT-074` *(+8)* | `32` | `29` |
| **`UJ-33`** | `G6` | `PER-03` | **Simulating Policy/Model Changes via Metadata-Only What-If & Inspecting 8-Layer Blast-Radius Cut-Sets** | `FEAT-014`, `FEAT-022`, `FEAT-027`, `FEAT-029`, `FEAT-040`, `FEAT-048` *(+7)* | `16` | `13` |
| **`UJ-34`** | `G6` | `PER-08` | **Running Hermetic Loopback Chaos Studio Drills & Exporting Incident Forensic Timelines** | `FEAT-007`, `FEAT-032`, `FEAT-141`, `FEAT-142`, `FEAT-150`, `FEAT-153` | `11` | `9` |
| **`UJ-35`** | `G6` | `PER-03` | **Diffing & Rolling Back Config Revisions Safely, Reconciling GitOps/Terraform & Applying Solution Packs** | `FEAT-014`, `FEAT-020`, `FEAT-021`, `FEAT-023`, `FEAT-034`, `FEAT-065` *(+12)* | `31` | `29` |
| **`UJ-36`** | `G6` | `PER-08` | **Triaging Offline/Opt-In Security Advisories, Promoting dev->staging->prod & Issuing Signed Fleet Directives** | `FEAT-109`, `FEAT-111`, `FEAT-142`, `FEAT-149`, `FEAT-150`, `FEAT-151` *(+2)* | `24` | `21` |
