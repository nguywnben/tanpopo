# 02 — Personas, System Actors & RACI Responsibility Matrix

- **Document ID:** `TEEP-02C-DOC-02`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Machine-Readable Companions:** [`data/actors-and-responsibilities.json`](./data/actors-and-responsibilities.json), [`data/actors-and-responsibilities.csv`](./data/actors-and-responsibilities.csv)
- **Purpose:** Defines all `10` human target personas (`PER-01`..`PER-10`) and `16` RBAC, workload, automation, extension, external, and fleet actors (`ACT-01`..`ACT-16`), mapping their responsibilities, delegation ceilings, and surface boundaries across `SCEN-E`.

---

## 1. Ten Target Human Personas (`PER-01` .. `PER-10`)

| Persona ID | Persona Name | Typical RBAC Role(s) | Primary Deployment Tier | Core Goals & Pain Points Solved by Tanpopo `v1.0.0` |
|---|---|---|---|---|
| **`PER-01`** | **Individual Self-Hosted Developer & Hobbyist** | `OPERATOR`, `ORG_OWNER`, `DEVELOPER` (auto-bound on `/setup`) | `Mode A` (`CGO_ENABLED=0` single binary + SQLite) | Reach first governed LLM/MCP call in `< 90s` (`[HYPOTHESIS]`), connect commercial keys or local `Ollama`/`vLLM` via templates, cap personal monthly spend, and connect `Claude Code`/`Cursor` without Docker/ClickHouse/IdP bloat. |
| **`PER-02`** | **Startup / Product Engineering Team Lead** | `ORG_OWNER`, `TEAM_ADMIN`, `DEVELOPER` | `Mode A` or `Mode B` (`PostgreSQL`) | Share provider accounts safely across engineers, set simple routing presets + project budgets, version prompts, run deterministic regression cassettes in CI, and route alerts to Telegram/Slack/Email. |
| **`PER-03`** | **Enterprise Platform & AI Infrastructure Architect** | `OPERATOR`, `ORG_OWNER` | `Mode C` (`PG16` + `Valkey`), Sovereign Cells, Fleet | Govern multi-subsidiary `OrgUnits`, hybrid on-prem GPU (`vLLM`/`llm-d`) to cloud bursting, What-If simulations, 8-layer Blast-Radius previews, secret-free GitOps/Terraform, and `SOLUTION_PACK`s. |
| **`PER-04`** | **Enterprise Application & Agent Developer** | `DEVELOPER` | Data Plane SDKs, `MCP`, `A2A`, Studio Playground | Drop-in native `OpenAI`/`Anthropic`/`Gemini` SDKs (`Batch`, `Files`, `Realtime`, `Image`/`Video`/`TTS`/`Transcription`/`OCR`), progressive `MCP` tools, official `A2A` agents, and metadata traces without silent capability downgrades. |
| **`PER-05`** | **Security Engineer & CISO** | `SECURITY_REVIEWER`, `OPERATOR` | Security, Guardrails, Vault KMS & Incident Response | Enforce mandatory pre-egress confidentiality/PII/secret guardrails, review `Delta-P` extension permissions & Four-Eyes mutations, rotate external KMS `KEK`s safely, triage `TANPOPO-SA-*` advisories, and trigger `< 5s` (`[HYPOTHESIS]`) containment. |
| **`PER-06`** | **Enterprise IAM & Governance Administrator** | `ORG_OWNER`, `TEAM_ADMIN` | Workforce `OIDC`/`SAML`/`SCIM`, `WIF` & `ABAC` | Automate workforce `SCIM 2.0` provisioning/offboarding, onboard secretless `Kubernetes`/`SPIFFE`/CI workloads via `WIF`, delegate scoped `OrgUnit` RBAC, and enforce monotonic `ABAC` policy ceilings. |
| **`PER-07`** | **FinOps Controller & Finance Analyst** | `FINOPS_VIEWER`, `ORG_OWNER` | Budgets, Attribution, `FOCUS 1.1` & Reconciliation | Enforce pre-request hard budget caps, separate `ACTUAL` vs `ESTIMATED` vs `PROJECTED` vs `UNRECONCILED` spend, manage negotiated enterprise rate overrides, export signed `FOCUS 1.1` chargeback, and reconcile cloud vendor bills. |
| **`PER-08`** | **Site Reliability Engineer & Fleet Operator** | `OPERATOR` | Cluster Ops, DR Backups, Chaos Studio & Fleet | Execute deployment preflight, rolling zero-drop drains, scheduled verified backups & isolated restore drills, hermetic Chaos Studio drills, and pull/courier Multi-Instance Fleet promotions without exposing spoke Vault secrets. |
| **`PER-09`** | **Community / Partner Extension & Pack Publisher** | `DEVELOPER` (External / Internal Author) | `Go` / `Rust` / `TypeScript` SDKs & Marketplace | Author, fuzz-test, profile, UI-preview, sign, and publish `.tpkg` extensions (`12` backend/declarative categories + host-rendered Astryx `ui_contributions` capability surface per `REC-02B-04`) and `SOLUTION_PACK`s without Core binary releases. |
| **`PER-10`** | **Compliance, Privacy & Legal Auditor** | `SECURITY_REVIEWER`, `FINOPS_VIEWER` | Audit Chains, `GDPR` Erasure & `WORM` Legal Hold | Verify gapless `RFC 8785 JCS` audit chains, audit `GDPR Art. 17` `[REGULATORY_ASSUMPTION]` `HMAC` salt-shredding, govern scoped dual-custody `WORM` legal holds (`Art. 17(3)(e)` `[REGULATORY_ASSUMPTION]`), and export tamper-evident `EU AI Act` / `ISO 42001` / `SOC 2` / `HIPAA` `[REGULATORY_ASSUMPTION]` evidence bundles (`without claiming third-party certification per BRULE-035`). |

---

## 2. Sixteen System, RBAC, Workload & External Actors (`ACT-01` .. `ACT-16`)

| Actor ID | Actor Classification | Actor Name | Trust & Security Boundary |
|---|---|---|---|
| **`ACT-01`** | RBAC Principal | `OPERATOR` (Instance Administrator) | Trusted for infrastructure/cluster/KEK/global-quarantine ops; fenced from raw tenant secrets and un-audited cross-org data reads (`DEC-CAND-12`). |
| **`ACT-02`** | RBAC Principal | `ORG_OWNER` (Organization Owner) | Tenant root administrator within `org_id` PostgreSQL `FORCE RLS` boundary; subject to `INSTANCE` floors and Four-Eyes where enabled. |
| **`ACT-03`** | RBAC Principal | `TEAM_ADMIN` (OrgUnit / Project Admin) | Delegated scope admin strictly bounded by monotonic parent `Org`/`OrgUnit` `ABAC` and budget ceilings (`BRULE-029`). |
| **`ACT-04`** | RBAC Principal | `SECURITY_REVIEWER` | Read-all security/audit reviewer + independent second approver (`proposer != approver`) for Four-Eyes & `SM-06` `HITL` (`BRULE-031`). |
| **`ACT-05`** | RBAC Principal | `FINOPS_VIEWER` | Strictly read-only financial/budget/chargeback observer (`0` secret, route, or key mutation privileges). |
| **`ACT-06`** | RBAC Principal | `DEVELOPER` | Project-scoped builder consuming Playground, prompts, evals, traces, and policy-permitted Virtual Keys. |
| **`ACT-07`** | Data-Plane Caller | Authenticated Workload Caller | Presents `vk_tp_*` or short-lived `WIF` STS token; subject to `CheckServingReady()`, plane grants, guardrails, rate bulkheads, and budget holds. |
| **`ACT-08`** | Control-Plane Automation | Scoped Admin / GitOps / CI Client | Presents scoped `sak_tp_*`, `pat_tp_*`, or CI `OIDC` token; subject to RBAC, CIDR fence, and `If-Match` optimistic concurrency. |
| **`ACT-09`** | External Upstream | Model / Multimodal Provider Endpoint | Reached exclusively via `SSRFGuardDialer` + `BlindHostCredentialBroker` after pre-egress confidentiality/DLP gates complete (`0` outbound bytes on violation per `BRULE-026`). |
| **`ACT-10`** | External Trust Anchor | Enterprise IdP & External KMS / HSM | Authenticates `OIDC`/`SAML`/`SCIM`/`WIF` identities and executes root `KEK` wrap/unwrap/destruction outside Gateway disk. |
| **`ACT-11`** | External Downstream | MCP Tool Server | Treated as untrusted for schema stability (`BRULE-038` drift detection) and tool output content (`FEAT-057` indirect-injection scan). |
| **`ACT-12`** | External Peer | Official `A2A` Agent Endpoint | Governed by signed Agent Card verification, hop/deadline/tree-budget propagation, and SSRF-guarded push webhooks (`BRULE-040`). |
| **`ACT-13`** | Sandboxed Guest | `.tpkg` Extension Module (`T1`/`T2`/`T3`) | Zero ambient authority (`0` raw secrets, `0` unguarded sockets, `0` SQL access, `0` Admin-origin JS execution per `BRULE-044`, `045`). |
| **`ACT-14`** | Supply-Chain Source | Marketplace, Git, OCI & `.tpbundle` Source | Verified against Ed25519/Sigstore trust roots, `org_extension_policies`, and `@sha256` `tanpopo.lock` pins (`0` server-side compilation per `BRULE-046`). |
| **`ACT-15`** | Async Sink | Notification, Telemetry & `WORM` Sink | Receives secret-scrubbed async outbox/exporter payloads via `SSRFGuardDialer` (`ARCH-016`); never blocks Data-Plane hot path. |
| **`ACT-16`** | Fleet Node | Fleet Hub & Managed Spoke Instance | Communicates via signed drift heartbeats, `.tppromote` couriers, and replay-protected directives without Hub access to spoke Vault secrets (`BRULE-057`). |

---

## 3. RACI Responsibility Matrix Across Review Groups `G1` .. `G6`

*(Legend: **R** = Responsible, **A** = Accountable, **C** = Consulted, **I** = Informed)*

| Capability Area | `ACT-01` `OPERATOR` | `ACT-02` `ORG_OWNER` | `ACT-03` `TEAM_ADMIN` | `ACT-04` `SEC_REV` | `ACT-05` `FINOPS` | `ACT-06` `DEV` |
|---|---|---|---|---|---|---|
| **G1: Provider Connections, Model Catalog & Multimodal Routes** | I | **A** | **R** | C | C (Rates) | C / Consume |
| **G2: Routing Policies, Bulkheads, Budgets & `FOCUS 1.1` FinOps** | C (Cluster) | **A** | **R** (Project) | I | **R** (Audit/Recon) | I |
| **G3: Guardrails, `SSO`/`SCIM`/`WIF`, Four-Eyes, KMS & `WORM` Holds** | **R** (KMS/Sys) | **A** (Tenant) | C | **R/A** (2nd Approver) | I | I |
| **G4: `MCP` Grants/Drift/HITL, `A2A` Registry, Prompts, Evals & RAG** | I | **A** | **R** | **R** (`HITL`/Drift) | C (Eval Caps) | **R** (Prompts/Evals) |
| **G5: Extension Trust Policy, Staging, Declarative UI & Notifications** | **A** (Global) | **A/R** (Org Trust) | C | **C/A** (`Delta-P`) | I | Consume |
| **G6: Backups, Chaos, What-If, Rollback, GitOps, Advisories & Fleet** | **A/R** (Infra/Fleet) | **A/R** (Org Config) | **R** (Project GitOps) | C (Advisories) | C (What-If Cost) | I |

---

## 4. Ordinary Surface Parity vs Internal / Break-Glass Separation (`BRULE-049`)

- **100% Multi-Surface Parity for Ordinary Lifecycle Operations:** Every routine lifecycle action (`Create`, `Inspect`, `Probe`, `Update`, `Deprecate`, `Drain`, `Disable`, `Retire`, `Delete`, `Simulate`, `Diff`, `Rollback`, `Export`) is available across **Astryx Web Console**, **OpenAPI 3.1 Admin API**, **Remote CLI (`tanpopo admin ...`)**, and **Declarative GitOps / Terraform** (`FND-006`, `FND-012`, `PG-004`, `FEAT-120`, `FEAT-123`).
- **Explicit Local Break-Glass / Internal Operations (Intentionally Excluded From Browser/Remote Mutation):**
  1. Offline local emergency owner credential/MFA recovery (`tanpopo admin reset-local-owner` requiring local host shell + DB/Vault access, recorded in `SYSTEM` `audit_events` — **never** capable of resurrecting erased tenants, erased subjects, or destroyed cryptographic keys per `BRULE-033`, `BRULE-055`).
  2. Initial bootstrap Master `KEK` ceremony / HSM unseal initialization before Control-Plane listeners start.
  3. Offline forensic verification of detached backup archives, `WORM` bundles, and recipient-private-key capsule decryption (`tanpopo debug decrypt-capsule` under `DEC-CAND-13=A`, running strictly on the key owner's offline workstation).
