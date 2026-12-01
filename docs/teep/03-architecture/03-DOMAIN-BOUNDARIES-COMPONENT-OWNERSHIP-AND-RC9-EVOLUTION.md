# 03 — Domain Boundaries, Monotonic Package DAG & RC9 Evolution Map

- **Document ID:** `TEEP-03-DOC-03`
- **Mission:** `TEEP-03` — System Architecture, Technical Evaluation & ADRs
- **Machine-Readable Companion:** [`data/component-evolution-map.json`](./data/component-evolution-map.json), [`data/component-evolution-map.csv`](./data/component-evolution-map.csv)
- **Standing Constraint:** Preserves the strict monotonic `9`-tier (`Tier 0..8` + `Tier -1` test-only) Go package DAG enforced by `CONSTRAINTS.md` and `scripts/ci/check.go --dag` (`0` cyclic or upward imports).

---

## 1. Enforced Monotonic Go Architecture DAG (`Tier 0..8` · `CONSTRAINTS.md`)

Every existing and proposed `SCEN-E` Go package maps cleanly into the non-cyclic `9`-tier dependency hierarchy (`Tier 8 -> ... -> Tier 0`, with `internal/testkit` isolated at `Tier -1` test-only):

```mermaid
flowchart TD
    T8["Tier 8: Binary Entrypoint<br/>cmd/tanpopo (serve, wiring, --admin-listen)"]
    T7["Tier 7: Operator & Developer CLI<br/>internal/cli/{admin,bundle,ops,plugin,remote,sanitize,support}"]
    T6["Tier 6: Edge & Cluster Adapters<br/>internal/{ingress/*, admin/http, webui, ops/*, cluster/valkey}"]
    T5["Tier 5: Core Business Domains<br/>internal/{iam, extension, provider, policy, ratelimit, routing, finops, telemetry, webhook,<br/>+ guardrail, prompt, eval, conversation, notification}"]
    T4["Tier 4: Lock-Free Config Snapshot<br/>internal/config/snapshot (Incremental Epoch Delta Hydration)"]
    T3["Tier 3: Security & Cryptographic Kernel<br/>internal/security/{vault, kms, broker, egress, audit, foureyes, killswitch, oauth, trust, canary, tombstone}"]
    T2["Tier 2: Dual Storage Drivers<br/>internal/storage/{sqlite, postgres, migrate, staging, worm}"]
    T1["Tier 1: Dialect-Neutral Storage & Lease Ports<br/>internal/storage/port"]
    T0["Tier 0: Zero-Dependency Primitives<br/>internal/pkg/{idgen, i18n, jcs, fixedpoint}"]

    T8 --> T7 & T6 & T5 & T4 & T3 & T2 & T1 & T0
    T7 --> T6 & T5 & T4 & T3 & T2 & T1 & T0
    T6 --> T5 & T4 & T3 & T2 & T1 & T0
    T5 --> T4 & T3 & T2 & T1 & T0
    T4 --> T3 & T2 & T1 & T0
    T3 --> T2 & T1 & T0
    T2 --> T1 & T0
    T1 --> T0
```

> [!IMPORTANT]
> **Critical DAG Inversion Guard (`Tier 5` vs `Tier 6` `internal/cluster`):** Because `internal/cluster/valkey` resides at **Tier 6 (`edge`)**, Tier 4/5 packages (`snapshot`, `ratelimit`, `finops/ledger`, `iam/auth`, `routing/breaker`) **never import `internal/cluster`**. Instead, Tier 1/4/5 define pure Go port interfaces (`BudgetLeaseBackend`, `SessionStore`, `BreakerSyncPort`, `ChangePubSub`) and `cmd/tanpopo` (`Tier 8`) injects the `internal/cluster/valkey` adapters at startup (falling back cleanly to in-process/SQLite adapters in `Mode A`).

---

## 2. Ownership of All `26` Functional Domains (`DOM-01` .. `DOM-26`) & `6` Placement Tiers

Every domain row below matches `02b-scope-lock/data/authoritative-product-scope.json` `1:1` across all `153` features:

| Domain ID & Authoritative Name (`02B`) | Feature Range (`Count`) | Owning Target Subsystem(s) | Primary Placement Tier (`REC-02B-04`) |
|---|---|---|---|
| **`DOM-01` Universal AI Gateway** | `FEAT-001..008` (`8`) | `internal/ingress/http`, `internal/ingress/native`, `internal/ingress/sse` | `CORE_DATA_PLANE` |
| **`DOM-02` Provider Management** | `FEAT-009..016` (`8`) | `internal/provider/catalog`, `internal/security/broker`, `extensions/official/*` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` + `OFFICIAL_BUNDLED_EXTENSION` |
| **`DOM-03` Model Intelligence** | `FEAT-017..023` (`7`) | `internal/provider/catalog`, `internal/finops/pricing`, `internal/ops/replay` | `CORE_CONTROL_PLANE` + `OFFICIAL_BUNDLED_EXTENSION` (`CATALOG_FEED #9`) |
| **`DOM-04` Routing and Orchestration** | `FEAT-024..031` (`8`) | `internal/routing/{resolver,failover}`, `internal/policy/engine` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`ROUTING_STRATEGY #3`) |
| **`DOM-05` Reliability Engineering** | `FEAT-032..036` (`5`) | `internal/routing/{breaker,failover}`, `internal/ratelimit`, `cmd/tanpopo` (`drain`) | `CORE_DATA_PLANE` |
| **`DOM-06` AI FinOps** | `FEAT-037..043` (`7`) | `internal/pkg/fixedpoint`, `internal/finops/{pricing,ledger,rollup}` | `CORE_DATA_PLANE` + `CORE_CONTROL_PLANE` |
| **`DOM-07` Caching and Performance** | `FEAT-044..046` (`3`) | `internal/ingress/cache`, `internal/routing/resolver` (`SipHash`) | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`CACHE_STRATEGY #5`) |
| **`DOM-08` Observability** | `FEAT-047..053` (`7`) | `internal/telemetry/{otel,privacy,ttl}`, `internal/admin/http` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`TELEMETRY_EXPORTER #7`) |
| **`DOM-09` AI Security and Guardrails** | `FEAT-054..059` (`6`) | `internal/guardrail`, `internal/security/{vault,kms,killswitch}` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`GUARDRAIL_PROCESSOR #4`) |
| **`DOM-10` Identity and Access Management** | `FEAT-060..067` (`8`) | `internal/iam/{auth,oidc,saml,scim,wif,rbac,vkey}`, `internal/policy/engine` | `CORE_CONTROL_PLANE` + `HYBRID` (`AUTH_PROVIDER #2`) |
| **`DOM-11` Governance and Compliance** | `FEAT-068..074` (`7`) | `internal/security/{audit,foureyes,tombstone}`, `internal/ops/compliance` | `CORE_CONTROL_PLANE` |
| **`DOM-12` MCP Infrastructure** | `FEAT-075..082` (`8`) | `internal/ingress/mcp/{hub,approval,search,connector}` | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`TOOL_CONNECTOR #10`) |
| **`DOM-13` Agent and A2A Infrastructure** | `FEAT-083..087` (`5`) | `internal/ingress/a2a` (`LF A2A v1.0.0`) | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`AGENT_MIDDLEWARE #11`) |
| **`DOM-14` Prompt Management** | `FEAT-088..090` (`3`) | `internal/prompt` | `CORE_CONTROL_PLANE` + `HYBRID` (`CONTEXT_TRANSFORMER #6`) |
| **`DOM-15` AI Evaluation** | `FEAT-091..094` (`4`) | `internal/eval` | `CORE_CONTROL_PLANE` |
| **`DOM-16` Infrastructure Operations** | `FEAT-095..099` (`5`) | `internal/ops/{backup,doctor,migrate,upgrade}`, `internal/cluster/valkey` | `CORE_CONTROL_PLANE` |
| **`DOM-17` Extension Platform and SDK** | `FEAT-100..104` (`5`) | `internal/extension/{port,declarative,wasm,sidecar,tpkg,ui}`, `sdk/{go,rust,ts}` | `CORE_DATA_PLANE` + `EXTERNAL_TOOLING_AND_INTEGRATION` |
| **`DOM-18` Marketplace and Community Ecosystem** | `FEAT-105..111` (`7`) | `internal/extension/{installer,builtin,lockfile,registry,tpkg}`, `internal/cli/bundle` | `CORE_CONTROL_PLANE` + `MARKETPLACE_OR_PRIVATE_EXTENSION` |
| **`DOM-19` Notifications and Integrations** | `FEAT-112..118` (`7`) | `internal/notification`, `internal/webhook`, `internal/cli/*` (`FEAT-118`) | `HYBRID_CORE_CONTRACT_PLUS_EXTENSION` (`NOTIFICATION_SINK #8`) |
| **`DOM-20` Product and Developer Experience** | `FEAT-119..124` (`6`) | `web/console`, `internal/webui`, `internal/cli/*`, `internal/ops/doctor` | `CORE_CONTROL_PLANE` |
| **`DOM-21` Async, Batch, Realtime & Multimodal Media Workloads** | `FEAT-125..129` (`5`) | `internal/ingress/{batch,files,realtime,media,blob}`, `internal/storage/staging` | `CORE_DATA_PLANE` |
| **`DOM-22` Context, Memory, RAG & Vector Governance** | `FEAT-130..133` (`4`) | `internal/conversation`, `internal/ingress/http` | `CORE_DATA_PLANE` + `HYBRID` (`CONTEXT_TRANSFORMER #6`) |
| **`DOM-23` Privacy Engineering, Data Sovereignty & Cryptographic Custody** | `FEAT-134..138` (`5`) | `internal/security/{vault,tombstone}`, `internal/storage/worm`, `internal/guardrail`, `internal/ops/cell` | `CORE_DATA_PLANE` + `CORE_CONTROL_PLANE` |
| **`DOM-24` Resilience, Chaos Engineering & Pre-Flight Policy Simulation** | `FEAT-139..142` (`4`) | `internal/ops/{replay,topology,chaos,compliance}` | `CORE_CONTROL_PLANE` |
| **`DOM-25` GitOps, Terraform/IaC & Portable Declarative Solution Packs** | `FEAT-143..148` (`6`) | `internal/ops/{revision,gitops}`, `tools/{terraform-provider-tanpopo,tanpopo-operator}` | `CORE_CONTROL_PLANE` + `OFFICIAL_BUNDLED_EXTENSION` (`SOLUTION_PACK #12`) + `EXTERNAL` |
| **`DOM-26` Multi-Instance Fleet & Release Lifecycle Management** | `FEAT-149..153` (`5`) | `internal/ops/{update,fleet}` | `CORE_CONTROL_PLANE` |

---

## 3. Complete RC9 Component Evolution Matrix (`KEEP / REFACTOR / REPLACE / ADD`)

Every existing RC9 module (`ac9ae87a`) was audited line-by-line against `SCEN-E` (`153` features) and `FND-001..020`:

### 3.1 Existing RC9 Modules (`KEEP` / `REFACTOR` / `REPLACE`)

| RC9 Path | Tier | Action | Preserved Strengths (`KEEP`) | Required Evolution (`REFACTOR` / `REPLACE`) & Remediated Debt |
|---|---|---|---|---|
| `cmd/tanpopo` | `T8` | **`REFACTOR`** | Single `CGO_ENABLED=0` binary; `--role=all\|data-plane\|control-plane`. | Wire all `9` unwired subsystems (`FND-004`); parse `<id>=<key>` in `TANPOPO_MASTER_KEY_PREVIOUS` (`FND-001`); retain `STOPPED_TOMBSTONED` in `cluster_nodes` (`FND-014`); deduplicate `recordExtensionWebhookOutbox` (`FND-009`); add `--admin-listen` (`DEC-CAND-14=A`, `FND-019`). |
| `internal/pkg/{idgen,i18n}` | `T0` | **`KEEP`** *(extend)* | Crockford Base32 `UUIDv7` IDs; embedded `15`-locale CLI/Admin strings. | Add prefixes (`bat_`, `fil_`, `prm_`, `evl_`, `rev_`, `hld_`, `spk_`, `psu_`) + `internal/pkg/fixedpoint` (`Uint128Pico` `ADR-CAND-08`) + `internal/pkg/jcs`. |
| `internal/storage/port` | `T1` | **`REFACTOR`** | Dialect-neutral `Store`/`Tx`/`Rebind`/`FlexBool`. | Split `DataPlaneStore`/`TenantAdminStore`/`SystemOpsStore` (`ADR-CAND-12`); add `StagingStore` (`ADR-CAND-25`), `WORMArchivePort` (`ADR-CAND-24`), and `TombstoneWitnessPort` + `WitnessTipAnchorPort` (`ADR-CAND-27`). |
| `internal/storage/{sqlite,postgres,migrate}` | `T2` | **`REFACTOR`** | `CheckNonPrivilegedRole` (`NOBYPASSRLS`); advisory-locked migrations; SQLite WAL. | Split SQLite `STRICT` reader pool from single writer + `5-10ms` micro-batcher (`ARCH-005`); provision `SCHEMA tanpopo` + `REVOKE TEMP/CREATE` + `0`-member `tanpopo_definer` (`search_path = pg_catalog, pg_temp`) + `3` `NOBYPASSRLS NOINHERIT` pools & `20` PG indexes (`ADR-CAND-12`); wire `PartitionManager` seals (`ARCH-010`). |
| `internal/security/broker` | `T3` | **`REFACTOR`** | Host-only secret custody; `DEC-004` cookie ban; SSE error scrubbing. | Replace per-call `DisableKeepAlives: true` (`blind_broker.go:876`) with `(org, conn, policy_digest, epoch)`-keyed pooled keep-alive/HTTP2 transports (`ARCH-004`); wire outbound `WIF`, `mTLS`, `AWS_SIGV4` (`FND-013`), and `RFC 8693` OBO (`FEAT-079`). |
| `internal/security/egress` | `T3` | **`KEEP` + `EXTEND`** | DNS-rebinding-safe `SSRFGuardDialer` + `169.254.0.0/16` IMDS fence. | Add structured socket-rejection metrics & audit events (`FND-016` / `RR-022`, `ARCH-009`). |
| `internal/security/vault` & `vault/kms` | `T3` | **`REFACTOR`** | `AES-256-GCM` 3-tier envelope hierarchy (`KEK -> Org DEK -> Project DEK`). | Wire `vault/kms` (`AWS`, `GCP`, `Vault Transit` + `PKCS#11`/`Azure`); add `vault_kek_registry` + `tanpopo_count_kek_dependents` + cluster `KEY_RETIRE` scrub (`FND-001`); adopt `NewGCMWithRandomNonce` (`ADR-CAND-16`); add `crypto/hpke` capsules (`FEAT-134`) & per-`(org,proj,subj)` `psu_*` salts (`FEAT-135`). |
| `internal/security/{audit,foureyes,killswitch}` | `T3` | **`REFACTOR`** | `RFC 8785 JCS` hash chains; Four-Eyes proposer!=approver; 4-tier kill-switch. | Add `audit_chain_heads` + `audit_partition_seals` (`O(1)` tip lookup, `FND-002`, `ARCH-010`); collapse global quarantine into 1 atomic TX + immediate Valkey broadcast (`FND-008`, `NFR-003`). |
| `internal/config/snapshot` | `T4` | **`REFACTOR`** | Lock-free `atomic.Pointer[ConfigSnapshot]` Data-Plane reads (`ADR-0006`). | Replace `2 + 7 * N_orgs` full reload (`manager.go:857`) with incremental `config_changelog` delta hydration (`ARCH-006`, `2.46 ms` measured at `10,000` orgs vs `1,003.28 ms` at `1,000` orgs / `~10.03 s` `[HYPOTHESIS]` extrapolation in `SPIKE-T03-02`); load `request_timeout_ms` (`FND-004`); support signed regional-cell snapshots (`FEAT-138`). |
| `internal/iam/*` | `T5` | **`REFACTOR`** | Argon2id, `__Host-` CSRF, `SM-05` dual-valid `vk_tp_*` rotation. | Decouple `SYSTEM` operators (`org_id IS NULL` + mandatory MFA, targeting `FND-007`); add `principal_login_directory` (`3,346x` login speedup); cluster-persistent sessions + TOTP/WebAuthn MFA (`FEAT-060`); wire `OIDC` + add `SAML 2.0` (`FEAT-061`), `SCIM 2.0` (`FEAT-062`), `/v1/sts/token` `WIF` (`FEAT-064`), `sak_tp_*`/`pat_tp_*` `TokenVerifier` (`FND-012`), and Enterprise/OrgUnit RBAC (`FEAT-066`). |
| `internal/extension/*` | `T5` | **`REFACTOR`** | Tier-1 declarative engine, Tier-2 `wazero` (`16 MiB`), `lockfile`, OCI pull. | Unify dual packers onto Canonical `JCS` File-Tree Merkle `.tpkg` signing (`ADR-CAND-04`, `FND-003`); add `13`-symbol `AllowedWASISymbolsV1_1` stub + ABI `v1.1` + legacy `ABI v1.0` `MediaUsage` bridge (`ADR-CAND-11`); add OS-isolated Tier-3 sidecar supervisor (`FEAT-101`); persist `staged_by_principal_id` (`FND-002`); add dual-engine `.tpbundle` (`FEAT-111`). |
| `internal/provider/catalog` | `T5` | **`REFACTOR`** | 4-entity (`Adapter -> Connection -> LogicalModel -> Deployment`) model. | Add full `LogicalModel` retire/delete (`PG-004`), 4-layer Model Intelligence Pack precedence & `>25%` price-swing quarantine (`FEAT-018, 020`), BlindBroker discovery (`FEAT-019`), Migration Advisor (`INN-02`), PTU modeling (`FEAT-016`), and non-API-key auth modes (`FND-013`). |
| `internal/policy/engine` | `T5` | **`REFACTOR`** | Monotonic ceiling merge. | Add compiled zero-alloc typed ABAC & routing predicate AST (`ADR-CAND-09`, `80 ns/op` in `SPIKE-T03-05`), commercial license/ZDR/BAA gates (`FEAT-069, 073`), and live `GuardrailHooks` wiring (`FND-004`). |
| `internal/routing/*` & `ratelimit` | `T5` | **`REFACTOR`** | 6-step `Resolver`, `SM-04` `CircuitBreaker`, pre-first-token `failover`. | Add `SipHash` prefix/KV affinity (`FEAT-025`), TTFT/TPOT scoring (`FEAT-026`), canary/shadow splits (`FEAT-027`), `ROUTING_STRATEGY` hook (`FEAT-028`), cluster breakers (`FEAT-032`), wired timeouts (`FEAT-033`), priority bulkheads (`FEAT-034`), and dual-hold hedging (`FEAT-035`). |
| `internal/finops/pricing` | `T5` | **`REPLACE` *(scale)*** | Zero-float discipline (`ADR-0005`). | **Replace** `int64` `nano_usd_per_token` truncation with `Uint128Pico` (`10^-12 USD`) + `SubPicoAccumulator` + rational pre-hold `CeilMicros` + tiered multimodal rate cards (`ADR-CAND-08`). |
| `internal/finops/{ledger,rollup}` | `T5` | **`REFACTOR`** | Two-phase `Reserve`/`Settle`, `OrphanReaper`. | Add Epoch-Fenced Budget Leases + `EXPIRED_UNCERTAIN_QUARANTINED` recovery + `NegativeCarryover` + regional envelopes (`ADR-CAND-22`), `BATCH_ESCROW`/`SESSION_ESCROW`, `BRULE-018` incurred-usage settlement, `billing_period_ref_ms` (`FND-005`), carry-propagating `rollup.Aggregator` (`ARCH-003`), signed period seals (`FEAT-042`), invoice variance (`FEAT-043`), and `FOCUS 1.1` (`FEAT-041`). |
| `internal/telemetry/*` & `webhook` | `T5` | **`REFACTOR`** | `privacy.Redactor`, OTel waterfall, HMAC SSRF-safe webhooks. | Wire `ttl.Cleaner` (`FND-004`); replace uncalled symmetric debug stub with `crypto/hpke` Flight Recorder (`FEAT-134`); add faceted trace search & live tail (`FEAT-048, 053`); deduplicate outbox & restore `ORG_OWNER` RBAC (`FND-009`). |
| `internal/ingress/{http,native,mcp,cache,idempotency}` | `T6` | **`REFACTOR`** | `/v1/chat/completions`, `sse.Pump`, `blob.Store`, `SM-06` MCP pins. | Add `/v1/messages`, `/v1beta/models/*`, opt-in stateful `/v1/responses` & `/v1/conversations` (`DEC-CAND-06=A`), fix `/native/*` bugs (`FND-013`), wire Valkey cache/idempotency + `CACHE_STRATEGY` (`FEAT-044..046`), pool `2025-*` MCP sessions + add `2026-07-28` stateless HTTP + `Shadow Twin` + progressive search + OBO (`FEAT-075..082`). |
| `internal/ingress/a2a` | `T6` | **`REPLACE` *(wire)*** | `SM-09` sub-budget holds & hop-depth `<= 5` core logic. | **Replace** pre-standard `/a2a/tasks` & `/.well-known/agent.json` wire surface + `1s` SQL poll loop with official **Linux Foundation `A2A v1.0.0`** + event-driven streaming + reversible RC9 migration (`ADR-CAND-26A`). |
| `internal/ops/gitops` | `T6` | **`REPLACE`** | Basic YAML validation skeleton. | **Replace** file-copy stub (`tanpopo.yaml -> tanpopo.applied.yaml`) with database-reconciling `tanpopo config export\|diff\|plan\|apply` + `SOLUTION_PACK` applier (`FEAT-144, 147`). |
| `internal/admin/http`, `web/console`, `internal/cli/*` | `T6/T7` | **`REFACTOR`** | CSRF/ETag guards, transitional Astryx `<=250KB` gzip SPA, 15-locale Cobra CLI. | Introduce 5-layer First-Party `Tanpopo Design System` (`TDS` `src/ui/*` isolating Astryx in `adapters/astryx/` for `Wave W5B` Google Stitch native swap, `ADR-CAND-15`), fix `4` `404` OpenAPI ops (`FND-006`), close `PG-001..014` (`FND-017`), drop unused `@fontsource/figtree` (`FND-019`), add `tanpopo.ui.v1` renderer, and full dual-DB/Remote CLI parity (`BRULE-049`). |

### 3.2 Net-New Subsystems & External Modules (`ADD`)

| New Subsystem Path | DAG Tier | Mapped Features & ADRs | Responsibility Summary |
|---|---|---|---|
| `internal/pkg/{fixedpoint,jcs}` | `Tier 0` | `ADR-CAND-04, 08` | Zero-dependency `Uint128Pico` / `Int128Pico` / `SubPicoAccumulator` arithmetic and shared `RFC 8785 JCS` canonicalizer. |
| `internal/security/tombstone` & `internal/storage/{staging,worm}` | `Tier 2/3` | `ADR-CAND-24, 25, 27` | Hardened Tombstone Witness + `WitnessTipAnchorPort`, chunked `AES-256-GCM` in-boundary `StagingStore`, and `5D` scoped `WORM` legal-hold adapter. |
| `internal/guardrail` | `Tier 5` | `FEAT-054..057, 136`, `BRULE-026, 027` | UTF-8 rune-safe streaming holdback, PII/secret/`GlassWorm` scanner, indirect injection shield, and ephemeral reversible PII tokenizer. |
| `internal/prompt`, `internal/eval`, `internal/conversation` | `Tier 5` | `FEAT-088..094, 130..133` | Immutable encrypted prompt registry/preambles, cassette/shadow/online/red-team evaluators, encrypted opt-in threads, and caller-ACL RAG connectors. |
| `internal/notification` | `Tier 5` | `FEAT-112..117`, `ARCH-016` | Deduplicated, quiet-hour-aware In-App Center, SMTP, Telegram, ChatOps (`HITL` callbacks), and SIEM dispatcher. |
| `internal/ingress/{batch,files,realtime,media}` | `Tier 6` | `FEAT-125..129`, `ADR-CAND-23, 25` | Staged `/v1/files`, `BATCH_ESCROW` `/v1/batches`, capability-gated `/v1/realtime` broker + BiDi proxy, and `/v1/{images,audio,videos,ocr}`. |
| `internal/ops/{revision,replay,topology,chaos,compliance,update,fleet}` | `Tier 6` | `FEAT-072, 138..153`, `ADR-CAND-21, 26B` | Immutable config revisions/rollback, `What-If` simulator, `8`-layer Blast-Radius graph, Hermetic Chaos Studio, compliance/forensic bundles, offline-default Update/Advisory center, Sovereign Cell sync, and Pull/Courier Fleet Hub/Spoke engine. |
| `sdk/{go,rust,ts}`, `tools/terraform-provider-tanpopo`, `tools/tanpopo-operator` | `External Modules` | `FEAT-102, 145, 146`, `ADR-CAND-11` | Isolated module roots outside `cmd/`/`internal/` so root `go.mod` preserves zero K8s/Terraform dependency bloat (`CONSTRAINTS.md`). |
