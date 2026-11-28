# 01 — Product Requirements Overview (`Tanpopo — The Open AI Infrastructure Platform`)

- **Document ID:** `TEEP-02C-DOC-01`
- **Product:** **Tanpopo** (*The Open AI Infrastructure Platform*, intended parent brand **Uchuusen**; corporate formation, commercial offerings, and repo ownership migration remain separate out-of-scope workstreams)
- **Locked Release Scope:** **`SCEN-E — Complete Enterprise Flagship`** (`153 / 153` features across `26` domains in **Tanpopo `v1.0.0`**, `100% Apache-2.0` self-hosted under `DEC-CAND-01 = OPTION A`)

---

## 1. Executive Summary of the `TEEP-02C` Business Requirements Baseline

`TEEP-02C` transforms the Founder-locked `SCEN-E` scope ([`../02b-scope-lock/02-AUTHORITATIVE-PRODUCT-SCOPE.md`](../02b-scope-lock/02-AUTHORITATIVE-PRODUCT-SCOPE.md)) and all Coordinator `G1`..`G6` review refinements into **`419` atomic Business Requirements (`BR-*`)**, **`60` enforceable Business Rules (`BRULE-*`)**, **`24` End-to-End Business Workflows (`BWF-*`)**, **`36` Persona User Journeys (`UJ-*`)**, **`22` Resource State Machines (`LC-*`)**, and **`480` Positive & Negative Acceptance Criteria (`AC-*`)**.

| Review Group | Domains | Locked `v1.0.0` Features | Decomposed `BR-*`s | Testable `AC-*`s | Core Product Outcome |
|---|---|---:|---:|---:|---|
| **`G1`** | `DOM-01`, `DOM-02`, `DOM-03`, `DOM-21` | **`28 / 28`** | `62` | `95` | Universal Gateway, Providers, Model Intelligence & Multimodal Media ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/01-G1-GATEWAY-PROVIDERS-MODELS-AND-MEDIA.md)) |
| **`G2`** | `DOM-04`, `DOM-05`, `DOM-06`, `DOM-07` | **`23 / 23`** | `66` | `74` | Routing, Reliability Engineering, AI FinOps & Performance Caching ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/02-G2-ROUTING-RELIABILITY-FINOPS-AND-CACHING.md)) |
| **`G3`** | `DOM-08`, `DOM-09`, `DOM-10`, `DOM-11`, `DOM-23` | **`33 / 33`** | `99` | `101` | Observability, AI Security, Identity, Sovereign Privacy & Compliance ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/03-G3-OBSERVABILITY-SECURITY-IAM-PRIVACY-AND-COMPLIANCE.md)) |
| **`G4`** | `DOM-12`, `DOM-13`, `DOM-14`, `DOM-15`, `DOM-22` | **`24 / 24`** | `57` | `72` | Agentic Infrastructure (MCP & A2A), Prompt Management, Evaluation & Context Governance ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/04-G4-MCP-A2A-PROMPTS-EVALUATION-AND-CONTEXT.md)) |
| **`G5`** | `DOM-17`, `DOM-18`, `DOM-19`, `DOM-20` | **`25 / 25`** | `76` | `76` | Extension Platform, Curated Marketplace, Notifications & Developer Experience ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/05-G5-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md)) |
| **`G6`** | `DOM-16`, `DOM-24`, `DOM-25`, `DOM-26` | **`20 / 20`** | `59` | `62` | Infrastructure Operations, Pre-Flight Resilience, Declarative GitOps & Multi-Instance Fleet ([Volume](./04-FUNCTIONAL-BUSINESS-REQUIREMENTS/06-G6-OPERATIONS-RESILIENCE-GITOPS-AND-FLEET.md)) |
| **TOTAL** | **`26` Domains** | **`153 / 153`** | **`419`** | **`480`** | **Complete `SCEN-E` `v1.0.0` Business Requirements Package** |

---

## 2. Preserved `TEEP-02A` Scenario Comparison, `REC-02B-01..06` Reconciliations & `REJ-001..006` Non-Goals

- **Historical `TEEP-02A` Scenarios Superseded by `SCEN-E` (`REC-02B-05`):** Earlier `TEEP-02A` scenario matrices (`SCEN-A` Full Ambition = `150 / 153` in `v1.0.0`; `SCEN-B` Enterprise-Complete = `112 / 153`; `SCEN-C` Lean `v1.0.0` = `72 / 153`; `SCEN-D` Core-Minimal / Extension-Heavy = `103 / 153` [`102 Core + 1 Bundled .tpkg` in JSON / `101+2` in `02A` prose]) are preserved as historical baseline evidence in [`../02b-scope-lock/03-SCEN-E-RELEASE-STRATEGY.md`](../02b-scope-lock/03-SCEN-E-RELEASE-STRATEGY.md) and superseded by **`SCEN-E` (`153 / 153` in `v1.0.0`)**.
- **Authoritative `TEEP-02B` Non-Destructive Catalog Reconciliations (`REC-02B-01`..`06`):**
  - `REC-02B-01`: `DEC-CAND-02` impacted-feature array completed to all `153` `FEAT-*` IDs.
  - `REC-02B-02`: `FND-001` (`DEF-072`) table reference corrected to `org_encryption_keys` (`ops_lifecycle.go:196`).
  - `REC-02B-03`: `RR-001` mapped to `FND-003` (`FEAT-103`) and `RR-015` mapped to `FND-017` (`FEAT-096`).
  - `REC-02B-04`: Extension taxonomy unified at **`12` backend/declarative capability categories (`1..12`) + Host-Rendered Declarative UI Contributions (`ui_contributions` under `DEC-CAND-17=A`)** without premature `runtime.proto` enum/ABI lock.
  - `REC-02B-05`: `SCEN-D` `102+1` vs `101+2` (`FEAT-109`) historical discrepancy recorded and superseded by `SCEN-E`.
  - `REC-02B-06`: Bidirectional `FEAT <-> DEC-CAND-*` cross-reference symmetry enforced across `02B` and `02C` (`including DEC-CAND-23..26`).
- **Preserved Non-Goals (`REJ-001`..`006`):** No consumer-subscription/session scraping (`REJ-001` / `DEC-004`), no arbitrary untrusted JS/`<iframe>` plugins on the Admin origin (`REJ-002` / `DEC-CAND-17=A`), no mandatory Kubernetes dependency in `Mode A`/`B` (`REJ-003`), no mandatory external Valkey/ClickHouse/Kafka daemon for Day-0 solo startups (`REJ-004`), no built-in model fine-tuning/RLHF compute cluster (`REJ-005`), and no built-in unencrypted Core vector-database storage engine (`REJ-006`).

---

## 3. Progressive Self-Hosted Simplicity to Global Enterprise Governance

1. **Day-0 Solo & Startup Simplicity (`Mode A`, `PER-01` / `PER-02`):** Single `CGO_ENABLED=0` binary + embedded SQLite + offline-bundled Astryx Neutral Console (`15` locales), guided `/setup` with provider templates and live probes, optional zero-telemetry update/advisory toggle (`DEC-CAND-20=A` offline-by-default), default single Org/Project (`BRULE-034`), and `0` mandatory external daemons (`REJ-004`).
2. **Enterprise Scale, Security & Fleet Governance (`Mode C`, Sovereign Cells `FEAT-138` & Fleet `FEAT-151`..`153`, `PER-03`..`PER-10`):** Multi-level `Enterprise`/`OrgUnit` hierarchy, `OIDC`/`SAML`/`SCIM 2.0`, secretless `WIF`, monotonic `ABAC`, Four-Eyes approvals, 3-tier KMS Vault, mandatory pre-egress confidentiality guardrails (`0` outbound bytes on violation), `FOCUS 1.1` FinOps + separate vendor invoice reconciliation, dual-stack `MCP` + official `A2A`, `12`-category SDKs + `100%` host-rendered Astryx Declarative UI, curated signed Marketplace + Git/OCI/local/`.tpbundle` sources, metadata-only What-If, non-resurrecting rollback, scoped `WORM` legal hold, Sovereign Regional Cells (`FEAT-138`), Forensic Timeline Exporter (`FEAT-142`), and pull/courier Multi-Instance Fleet management (`DEC-CAND-19=A`).
