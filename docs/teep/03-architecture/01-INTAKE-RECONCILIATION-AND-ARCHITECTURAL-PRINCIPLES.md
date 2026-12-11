# 01 — `TEEP-03` Intake Reconciliation, Epistemic Separation & Architectural Principles

- **Document ID:** `TEEP-03-DOC-01`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Branch:** `planning/teep-03-architecture` *(based directly on accepted `TEEP-02C` head `d29ddd4da579e5a43b91ead012811b692eff60c7`)*
- **Governance Status:** **`ARCHITECTURE EVALUATION & PROPOSED DESIGN ONLY`** (`0` edits to historical `TEEP-01`/`02A`/`02B`/`02C` files; `0` production code/DDL/contract edits; `GATE-REL-07` remains **`BLOCKED`**).

---

## 1. Authoritative Git Baseline & Scope Preservation Verification

Every upstream baseline ref specified by the Founder directive was cryptographically verified prior to creating `planning/teep-03-architecture`:

| Baseline Artifact | Git Ref / Branch | Verified Commit SHA (`40`-char) | Authoritative Role in `TEEP-03` |
|---|---|---|---|
| **Frozen Implementation Baseline** | `main` & `develop` | `ac9ae87a68f095203de82968ac5d08729e33a531` | Unsigned RC9 — `BASELINE_STABLE` (**not** release-certified; `QA-005` incomplete; `100%` byte-identical to `HEAD` outside `docs/teep/*` (scoped `DEC-101` security-maintenance delta excepted — see [`execution-baseline.md`](../../governance/execution-baseline.md))). |
| **Accepted Intelligence Baseline** | `planning/teep-01-intelligence` | `a9f8467ddfd10f2a7962aae8f213e7f3277f2bdd` | Primary market, competitor (`58` platforms), protocol, persona, innovation (`INN-01..12`), and QA-debt evidence base. |
| **Proposed Feature Catalog Baseline** | `planning/teep-02a-feature-catalog` | `164a2f751266257c1da7f2379dc90063fd1df2f2` | Candidate capability taxonomy, `ARCH-001..018` enablers, `NFR-001..018`, and `FND-001..020` foundational backlog. |
| **Founder Product Scope Lock** | `TEEP-02B` (`planning/teep-02b-02c-product-requirements`) | `1e64d87cc555c72ecf7d21412cadab9e07d78c3f` | Locks **`SCEN-E`** (`153/153` `v1.0.0` features across `26` domains, `0` deferrals), `13` approved strategic product decisions, and `REC-02B-01..06`. |
| **Accepted Remediated Business Analysis** | `TEEP-02C` (`planning/teep-02b-02c-product-requirements`) | `d29ddd4da579e5a43b91ead012811b692eff60c7` | Locks `419` `BR`s, `60` `BRULE`s, `24` `BWF`s, `36` `UJ`s, `22` `LC`s, `480` `AC`s (`245 POS / 235 NEG`), and `13` deferred technical decision IDs (`14` ADR workstreams). |
| **Historical QA Handoff Evidence** | `qa/qa-005-final-rc9` | `5ee28dc0cfd95aa990c3fbe878beadffed3b9b6f` | Historical Round 6 RC9 QA evidence (`DEF-001..086`, `PG-001..014`, `RR-001..029`, `ARCH-OBS-01`) — read-only historical reference. |
| **Historical Owner Signing Evidence** | `signing/rc7-owner-manifest` | `7503607c2188e7a314d355864e813960244f6c15` | Historical RC7 owner-signed `release-signatures.json` evidencing `RR-001` `.tpkg` digest mismatch — read-only historical reference. |

---

## 2. Intake Reconciliation of Multi-Label `BR-*` Classification Counts

> [!IMPORTANT]
> Per Section 2 of the Founder directive, this intake note reconciles the conversational summary discrepancy from the `TEEP-02C` remediation report **without modifying any historical `TEEP-02C` file**.

### 2.1 Verified Authoritative Counts in Committed `TEEP-02C` (`d29ddd4d`)

Programmatic verification across [`../02-product/02c-business-analysis/22-REMEDIATION-AND-REQUIREMENT-CLASSIFICATION-LEDGER.md`](../02-product/02c-business-analysis/22-REMEDIATION-AND-REQUIREMENT-CLASSIFICATION-LEDGER.md) (§2), [`../02-product/02c-business-analysis/data/business-requirements.json`](../02-product/02c-business-analysis/data/business-requirements.json), and [`../02-product/02c-business-analysis/data/requirements-traceability-matrix.json`](../02-product/02c-business-analysis/data/requirements-traceability-matrix.json) confirms **zero internal drift** inside the committed repository (`419` `BR-*` records; `790` total multi-label assignments across `21` label combinations; `159` single-label `BR`s and `260` multi-label `BR`s):

| Class Code | Authoritative Committed Count (`DOC-22` & JSON/CSV) | Share of `419` `BR`s | Earlier Conversational Summary Text (Superseded) | Exact Root Cause of Conversational Text Delta |
|---|---:|---:|---:|---|
| **`FOUNDER_APPROVED_PRODUCT_OUTCOME`** | **`419`** | `100.00%` | `419` | Exact match (`0` delta). Every `BR-*` delivers a locked `SCEN-E` user, admin, developer, or governance outcome. |
| **`PRESERVED_COMPATIBILITY_SECURITY_INVARIANT`** | **`158`** | `37.71%` | `165` | `-7`: Seven `BR-*` records rewritten during the `195`-item `CORR-02C-07` mechanism-decoupling pass moved from RC9-bound implementation phrasing to target-agnostic wording before `d29ddd4d` was regenerated. |
| **`CANDIDATE_TECHNICAL_MECHANISM`** | **`86`** | `20.53%` | `83` | `+3`: Final `CORR-02C-07` pass added `[DESIGN_PROPOSAL]` / `ARCH-*` markers to three additional `BR-*` specifications (`0` symmetric difference with `"[DESIGN_PROPOSAL]" in spec or "ARCH-" in spec`). |
| **`DEFERRED_ARCHITECTURE_EVALUATION_ITEM`** | **`74`** | `17.66%` | `59` | `+15`: Conversational summary cited an earlier regex matching only explicit `DEC-CAND-*` tokens (`59`), whereas the committed classifier (`0` symmetric difference = `74`) matched `DEC-CAND-(deferred) \| ADR-CAND-26[AB] \| TEEP-03`, capturing `+1` `ADR-CAND-26A/26B` tag and `+14` inline `deferred to / finalized in / unified in TEEP-03` clauses (`BR-023-01, 041-03, 050-01, 070-01, 088-02, 093-01, 095-02, 101-01, 106-01, 130-02, 134-01, 146-01, 149-01, 150-01`). |
| **`PERFORMANCE_HYPOTHESIS`** | **`38`** | `9.07%` | `38` | Exact match (`0` delta). Every numerical latency, throughput, scale, availability, RPO/RTO, or `< 90s` onboarding target remains a `[HYPOTHESIS]` until proven on documented hardware (`COND-PO-01`). |
| **`REGULATORY_ASSUMPTION`** | **`3.58%` (`15`)** | `3.58%` | `22` | `-7`: Earlier chat note counted `22` `BR-*`s mentioning statutory rules/`BRULE-033`/`035`, whereas the committed JSON/MD ledger strictly tags the `15` `BR-*`s carrying an explicit `[REGULATORY_ASSUMPTION]` qualifier. |

---

## 3. Audit of Residual Normative Wording vs Candidate Technical Identifiers

A full programmatic scan of all `419` `BR-*` records against frozen RC9 Go (`cmd/`, `internal/`), SQL (`db/`), Protobuf (`proto/`), and OpenAPI (`openapi/`) identified **`36` `BR-*` items** that carry `FOUNDER_APPROVED_PRODUCT_OUTCOME` without `CANDIDATE_TECHNICAL_MECHANISM` or `DEFERRED_ARCHITECTURE_EVALUATION_ITEM`, yet mention net-new URI paths, snake_case DTO/column identifiers, token prefixes, courier file extensions, or CLI subcommands alongside `MUST`/`SHALL` verbs:

1. **Net-New Candidate Endpoint Paths (`5` `BR`s):** `BR-048-03` (`/admin/v1/traces/export`), `BR-063-03` (`GET /admin/v1/policies`, `DELETE /admin/v1/policies/{policyId}`), `BR-077-01` (`GET /admin/v1/mcp/servers/{id}/tools`), `BR-087-03` (`POST /admin/v1/agents/trees/{rootId}:abort`), and `BR-135-02` (`DELETE /admin/v1/privacy/subjects/{id}`).
2. **Net-New Candidate DTO / Schema Identifiers (`19` `BR`s):** `extension_sources` (`BR-015-02`), `tokens_per_sec` / `tpot_ms` (`BR-026-01`), `max_inflight_input_bytes` (`BR-034-01`), `billing_timezone` (`BR-039-01`), `billing_period_ref_ms` (`BR-039-02, 042-03`), `cost_center` / `direct_leaf_spend` / `causal_tree_rollup_spend` (`BR-041-01`), `avoided_cost_micros` / `avoided_latency_ms` (`BR-044-03`), `causal_root_id` (`BR-047-01, 087-01`), `degraded_local_node_only` (`BR-053-02`), `rule_id` / `matched_category` / `remediation_hint` (`BR-055-03`), `baa_covered` / `upstream_zdr_verified` / `restricted_jurisdictions` (`BR-056-02`), `allow_vendor_hosted_mcp_domains` (`BR-057-02`), `require_local_mfa` / `requires_password_rotation` (`BR-060-02`), `allowed_a2a_callback_domains` (`BR-086-02`), `max_tree_budget_micros` / `max_tree_tool_calls` / `max_tree_wall_ms` (`BR-087-02/03`), `max_shadow_budget_micros` (`BR-092-01`), `min_dataplane_nodes` / `valkey_status` (`BR-095-01/03`), `abi_version` / `min_gateway_version` (`BR-102-03`), `occurrence_count` (`BR-112-03`), `context_overflow_policy` (`BR-131-02`), `subject_link_key` (`BR-135-02`), and `max_advisory_staleness_days` (`BR-150-03`).
3. **Net-New Token Prefixes, File Extensions & CLI Verbs (`12` `BR`s):** `scim_tp_*` (`BR-062-03`), `psu_*` (`BR-052-03, 070-03, 117-03, 134-03, 135-02`), `.tppromote` (`BR-138-03`) & `.tprevoke` (`BR-153-03`, governed by `ADR-CAND-26B`), plus CLI verbs `tanpopo catalog import-pack`, `finops verify-invoice`, `eval run`, `org trust-policy`, `agent-config doctor`, `pack upgrade|remove`, and `config plan --what-if`.

### Binding Architectural Interpretation Rule (`TEEP-03`)
Consistent with [`../02-product/02c-business-analysis/22-REMEDIATION-AND-REQUIREMENT-CLASSIFICATION-LEDGER.md`](../02-product/02c-business-analysis/22-REMEDIATION-AND-REQUIREMENT-CLASSIFICATION-LEDGER.md) (`CORR-02C-07`), **`FOUNDER_APPROVED_PRODUCT_OUTCOME` locks the observable functional, security, privacy, financial, and UX behavior — never incidental candidate URI spellings, SQL column names, or `*micros` suffix spellings where `ADR-CAND-08` introduces `Int128Pico` fixed-point precision** — while `100%` of existing shipped RC9 contracts (`PRESERVED_COMPATIBILITY_SECURITY_INVARIANT`) remain protected by backward-compatible additive evolution or explicit Founder-approved cutovers (`DEC-CAND-05=A` / `ADR-CAND-26A`).

---

## 4. Three Source-vs-Documentation Baseline Drifts Surfaced During `TEEP-03` Intake

Forensic cross-verification between frozen RC9 source (`ac9ae87a`) and `AGENTS.md` / `TEEP-02` prose surfaced three concrete baseline discrepancies that `TEEP-03` records transparently (and escalates in [`17-OPEN-CONFLICTS-AND-FOUNDER-DECISION-AGENDA.md`](./17-OPEN-CONFLICTS-AND-FOUNDER-DECISION-AGENDA.md) rather than silently editing historical files):

1. **`CONF-T03-01` — `15`-Locale Identifier List Drift (`pt, ru, th` in Shipped Code & CI vs `pt-BR, nl, pl` in Two Prose Lists):**
   - *Source-Verified Reality (`[SOURCE_VERIFIED]`):* `web/console/src/i18n/locales.ts:1-17`, `internal/pkg/i18n/locales/*.json`, `docs/guides/*`, `scripts/ci/check.go:1457-1460`, and `BR-122-03` bundle and CI-enforce **`zh-Hans, zh-Hant, de, en, es, fr, id, it, ja, ko, pt, ru, th, tr, vi`** (`Portuguese`, `Russian`, `Thai`).
   - *Prose Drift:* `TEEP-02C-DOC-07:17` and `NFR-014` (`02a/data/architectural-enablers-and-nfrs.csv:33`) listed `pt-BR, nl, pl` (`Brazilian Portuguese`, `Dutch`, `Polish`).
   - *`TEEP-03` Architecture Resolution:* Preserve the **shipped, CI-enforced `15`-locale set (`pt, ru, th`)** across all `TEEP-03` contracts (accepting `pt-BR` browser `Accept-Language` tags via automatic `pt-BR -> pt` BCP-47 base-tag negotiation) and flag confirmation on the Founder Decision Agenda.
2. **`CONF-T03-02` — Transitional Offline Font Asset vs Deferred Final `TDS` Font Selection (`Google Sans` OFL `.woff2` vs `local-figtree-fonts.css` / `@fontsource-variable/inter`):**
   - *Source-Verified Reality (`[SOURCE_VERIFIED]`):* `web/console/vite.config.ts:13`, `vitest.config.ts:12`, and `src/styles/tokens.css:8` alias `@astryxdesign/theme-neutral/fonts.css` to **`assets/fonts/local-google-sans-fonts.css`** (`5` self-hosted `GoogleSans-*.woff2` subsets covering Latin, Cyrillic, Thai, and Vietnamese), while `web/console/package.json:29` carries unused `@fontsource/figtree: 5.3.0` (rather than `@fontsource-variable/inter` cited in `FND-019`, and `AGENTS.md` cites `local-figtree-fonts.css`).
   - *`TEEP-03` Architecture Resolution (`ADR-CAND-15`):* **Defer final `Tanpopo Design System` (`TDS`) font family selection** to the Founder's **Google Stitch** visual exploration (`Wave W5B`); keep the existing offline `Google Sans` `.woff2` bundle solely as a `0`-CDN transitional baseline during `Waves W0..W5`, drop unused `@fontsource/figtree` from `package.json`, and execute controlled `AGENTS.md` governance amendments once `TEEP-04`/`TEEP-05` work is authorized.
3. **`CONF-T03-03` — Existing IEEE-754 `double` Audio Fields in `proto/tanpopo/extension/v1/runtime.proto:197-204`:**
   - *Source-Verified Reality (`[SOURCE_VERIFIED]`):* `MediaUsage` in `runtime.proto:197-204` declares `double audio_input_seconds = 3; double audio_output_seconds = 4;`, conflicting with `ADR-0005` / `DEC-CAND-08` zero-float monetary accounting.
   - *`TEEP-03` Architecture Resolution (`ADR-CAND-08`, `ADR-CAND-11`):* Deprecate fields `3` and `4` (`rejecting non-zero floats on abi_version >= "1.1"`, while deterministically converting legacy `abi_version == "1.0"` finite `0..86400s` floats once at the Host ABI boundary into `uint64` `HalfEven` milliseconds so `0` floats enter FinOps) and append integer/string tags `7..12` in additive `runtime.proto` `v1.1`.

---

## 5. Twelve Binding Architectural Principles for Tanpopo `v1.0.0` (`SCEN-E`)

1. **Trusted Micro-Kernel Host, Unprivileged Open Ecosystem (`BRULE-012`, `044`):** Security, secret custody, `SSRFGuard`, monotonic policy narrowing, `FORCE RLS`, audit hash-chains, and financial accounting execute exclusively inside the `CGO_ENABLED=0` Go host kernel; official `@tanpopo/*` and third-party `.tpkg` extensions share identical sandbox contracts with zero backdoors.
2. **Zero-Float Exact Monetary Conservation (`ADR-0005`, `ADR-CAND-08`, `ADR-CAND-22`, `BRULE-017..020`):** All rate cards, reservations, escrows, settlements, rollups, and `FOCUS 1.1` exports operate on deterministic `128`-bit integer `pico-USD` (`10^-12 USD`), accounting for all incurred upstream work, never releasing reservations/escrows solely due to failure, and never reclaiming uncheckpointed crash exposure without deterministic non-execution proof.
3. **Zero Prohibited Bytes Across Trust Boundaries (`BRULE-026`, `027`, `ADR-CAND-25`):** Mandatory confidentiality, secret, PII, MIME, and residency checks complete inside Tanpopo's authorized trust boundary *before* `1` byte reaches any external provider, batch/file sink, guardrail SaaS, vector DB, MCP server, or A2A peer (`upload-then-delete` is forbidden; uninspectable streams fail closed).
4. **Defense-in-Depth Tenant Isolation Without `O(N_orgs)` Loops (`ADR-CAND-12`, `BRULE-030`, `032`):** PostgreSQL runtime pools are split into `3` least-privilege `NOBYPASSRLS NOINHERIT` roles (`dp_app`, `cp_tenant_app`, `cp_ops_app`) inside dedicated `SCHEMA tanpopo` (`REVOKE TEMP/CREATE`), paired with a `0`-member `NOLOGIN BYPASSRLS` `tanpopo_definer` role (`SET search_path = pg_catalog, pg_temp`) owning `8` audited `SECURITY DEFINER` locators/counters so `10,000`-org clusters scale in `O(1)` / `O(k_changed)` with zero GUC-spoof escalation.
5. **Progressive Zero-Daemon Simplicity to Regulated Sovereign Scale (`ADR-0001`, `BRULE-034`, `058`):** `Mode A` (`tanpopo serve` + SQLite WAL) requires zero external daemons (`REJ-003, 004`) and `< 90s` `[HYPOTHESIS]` guided onboarding, scaling cleanly to `Mode C` K8s HA (`PG16 + Valkey`), Sovereign Regional Cells (`FEAT-138`), Air-Gapped enclaves (`NFR-012`), and Pull/Courier Multi-Instance Fleets (`ADR-CAND-26B`).
6. **Monotonic Hierarchical Narrowing & Static Inspectability (`ADR-CAND-09`, `BRULE-013`, `029`):** Across `Enterprise -> Org -> OrgUnit -> Project -> Env -> Credential`, explicit `FORBID` always overrides `PERMIT`, child scopes can never widen ancestor ceilings, and policy ASTs remain Turing-incomplete and statically inspectable for `What-If` (`INN-01`) and `Blast-Radius` (`INN-03`).
7. **Capability-Honest Protocol Fidelity (`BRULE-001`, `008`, `ADR-CAND-23`, `26A`):** Never silently strip unsupported parameters or promise inline guardrails/cancellation on direct-provider connections that cannot enforce them; cut over cleanly to official LF `A2A v1.0.0` and dual-stack MCP (`2025-*` + `2026-07-28`).
8. **Metadata-Only Observability Default & Recipient-Key Debug Privacy (`DEC-CAND-13=A`, `BRULE-025`):** Zero prompt/completion persistence by default; opt-in failure capsules seal immediately in RAM via stdlib `RFC 9180` `crypto/hpke` to offline triage public keys.
9. **Scoped Preservation, Orthogonal Containment & Anti-Rollback Non-Resurrection (`ADR-CAND-21, 24, 27`, `BRULE-033, 053, 055`):** `5D` scoped `WORM` legal holds preserve only covered custodian/project/time records without blocking unrelated erasures or `SUSPEND`/kill-switches, and an out-of-band Tombstone Witness Journal + independent `WitnessTipAnchor` block rollback, stale-prefix, PITR-restore, or break-glass resurrection (`with explicit Mode A/D physical bounds disclosed per BRULE-035`).
10. **First-Party Tanpopo Design System (`TDS`), Transitional Adapter Isolation & Offline Accessibility (`ADR-CAND-15`, `DEC-CAND-17=A`, `BRULE-045, 050`):** `100%` host-rendered UI built on a 5-layer Tanpopo-owned semantic UI contract (`isolating Astryx as a transitional W0..W5 adapter prior to Wave W5B Google Stitch-informed native TDS cutover; visual identity & final font deferred`), preserving `0` 3P JS, `0` iframes, `0` horizontal overflow (`320–1920 px`), Light/Dark parity, `WCAG 2.2 AA`, `15` offline locales, and `<= 250 KB` gzip initial JS.
11. **Four-Surface Operational Parity With Explicit Break-Glass Boundaries (`BRULE-049`, `054`):** Ordinary lifecycle workflows maintain `1:1` parity across Console, Admin API, Remote CLI, and secret-free GitOps/IaC, separated cleanly from local operator break-glass recovery.
12. **Strict Epistemic Honesty, Phase Discipline & Stop-and-CR Accountability (`BRULE-035, 060`, `COND-PO-01..05`):** Every unverified target remains `[HYPOTHESIS]`/`[UNVERIFIED]`, statutory mapping `[REGULATORY_ASSUMPTION]`, and ADR `PROPOSED`; `TEEP-04` governs detailed specification engineering while `TEEP-05` governs `TP-IMP-*` unit planning; any disproof halts for a formal Change Request (`COND-PO-05`), and `GATE-REL-07` remains human-gated.
