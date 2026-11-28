# 16 — Cross-Domain Dependencies, Precedence Rules & Conflict Resolution

- **Document ID:** `TEEP-02C-DOC-16`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Machine-Readable Companion:** [`data/cross-feature-dependencies.json`](./data/cross-feature-dependencies.json), [`data/cross-feature-dependencies.csv`](./data/cross-feature-dependencies.csv)

---

## 1. Six-Wave Acyclic Domain Dependency Architecture (`SCEN-E` `v1.0.0`)

```mermaid
flowchart LR
    M1["M1: Foundation, Vault/RLS, Core Ingress, Two-Phase FinOps & Day-0 UX"]
    M2["M2: Multimodal/Batch/Files, 4-Layer Model Intel, Affinity Routing & Exact Cache"]
    M3["M3: Enterprise IAM/SCIM/ABAC/WIF, Pre-Egress Guardrails, FOCUS 1.1 & GDPR Erasure"]
    M4["M4: Dual-Stack MCP (Drift/Shadow/HITL/OBO), Official A2A & Causal Lineage"]
    M5["M5: 12-Category SDKs, Declarative Astryx UI, Marketplace, Notifications, What-If, Rollback & GitOps"]
    M6["M6: Realtime Broker+BiDi Proxy, Media/OCR, Prompts/Evals+CI Red-Team, RAG, WORM Legal-Hold, Cells & Fleet"]

    M1 --> M2
    M1 --> M3
    M2 --> M4
    M3 --> M4
    M3 --> M5
    M4 --> M6
    M5 --> M6
```

- **Zero Circular Domain Dependencies:** Lower layers (`DOM-09`/`10` Security & Vault/IAM, `DOM-06` FinOps Hold Kernel, `DOM-16` Storage/Snapshot) never depend on upper agentic (`DOM-12`/`13`), evaluation (`DOM-15`), marketplace (`DOM-18`), or fleet (`DOM-26`) layers.

---

## 2. Explicit Resolution of Ten Cross-Domain Business Rule Tensions

Where legitimate enterprise requirements pull in opposite directions, `TEEP-02C` locks deterministic precedence rules so downstream architects (`TEEP-03`) and implementers (`TEEP-04+`) never guess:

| # | Cross-Domain Tension | Competing Features | Authoritative Precedence & Resolution Rule |
|---:|---|---|---|
| **1** | **`GDPR` Right-to-Erasure & Tenant Offboarding vs Scoped `WORM` Legal Hold** | `FEAT-135`, `FEAT-074`, `FEAT-066` vs `FEAT-137`, `FEAT-051`, `FEAT-070` | **`BRULE-033` (`[REGULATORY_ASSUMPTION]`, `DEC-CAND-24`):** Dual-custody `WORM` Legal Holds (`LC-12`) are **explicitly scoped across `5` dimensions** (`matter_id`/citation, custodians/subjects, projects/OrgUnits, record classes, `[from, to]`/review window). They preserve **only** covered records/shared key dependencies (`409` naming exact `matter_id`s), **never** impose blanket tenant-wide erasure blockage on unrelated subjects/projects, and remain `100%` orthogonal to independent `SUSPEND` (`FEAT-066`) and emergency containment (`BRULE-028`). |
| **2** | **Direct-Provider Realtime Latency vs Enforcement Capability & Session Escrow** | `FEAT-127` (`DIRECT_EPHEMERAL_BROKER`) vs `FEAT-037`, `054`, `136` | **`DEC-CAND-07=B`, `BRULE-008` & `DEC-CAND-23`:** Both modes ship in `v1.0.0`, governed by **capability-based admission**. Because handshake token expiry (`CONNECT_TOKEN_ISSUED`) never terminates an established session and provider ephemeral-token locks vary by vendor, `DIRECT_EPHEMERAL_BROKER` fails closed (`422`/`403`) whenever policy requires inline DLP/tokenization, VPC media pinning, immutable model/instructions/tools, hard session duration cutoff, mid-session severing, or synchronous metering unsupported by that provider's direct token (`routing through GOVERNED_BIDI_PROXY instead`). |
| **3** | **Pre-Mutation Blast-Radius Safety vs Sub-5s Emergency Containment** | `FEAT-140`, `139` vs `FEAT-058`, `062` | **`BRULE-051`:** Routine config edits/retirements run inline Blast-Radius SPOF previews and optional What-If replay; emergency kill-switches, `SCIM` offboarding revocations, and malicious-extension quarantines bypass preview calculation completely and commit atomically + broadcast immediately (`targeting FND-008`). |
| **4** | **1-Click Configuration Rollback & DR Restore vs Revoked Credentials, Shredded Secrets & Erasures** | `FEAT-143`, `144`, `096` vs `FEAT-059`, `067`, `074`, `135`, `037` | **`BRULE-053` & `BRULE-055`:** Config rollback (`new forward revision`), backup restore (`FEAT-096`), and local break-glass CLI **unconditionally** enforce credential revocations (`LC-04`), shredded secret tombstones (`REQUIRES_REBIND`), erased subject/tenant tombstones (`LC-10`, `0` break-glass resurrection ever permitted), and append-only settled financial ledgers (`LC-05`). |
| **5** | **Speculative/Streaming Optimization vs Zero-Outbound-Byte Pre-Egress Confidentiality & Full Settlement** | `FEAT-035`, `054`, `056`, `126`..`129`, `133` vs `FEAT-037`, `136` | **`BRULE-015`, `BRULE-018` & `BRULE-026`:** `0` prohibited payload bytes may cross any unauthorized trust boundary (`upload-then-delete on /v1/files prohibited`; in-boundary scrubbing precedes external guardrail SaaS, semantic cache, MCP, A2A, and RAG vector queries; streaming/binary modalities unable to guarantee required inspection fail closed `422`/`403`). Post-dispatch failures, loser hedge legs, and non-cancellable continuations **settle all incurred usage** (`never releasing escrow solely due to failure`). |
| **6** | **Cross-Plane Causal Cost Visibility & Gateway Receipts vs Vendor Invoice Reconciliation** | `FEAT-087`, `041`, `042` vs `FEAT-043` | **`BRULE-017` & `BRULE-020`:** Every LLM, metered MCP tool, and A2A hop records `Direct Execution Spend` separately from rolled-up `Causal Tree Spend` (`0` double counting); `FEAT-042` seals **usage-derived gateway-settled** periods (`PERIOD_SEALED_GATEWAY_METERED`) strictly distinct from `FEAT-043` **invoice-reconciled vendor cost** (`INVOICE_RECONCILED` / `INVOICE_VARIANCE_FLAGGED`). |
| **7** | **Rich Extension Console Customization vs Admin Origin Security & Accessibility** | `FEAT-104`, `105` vs `FEAT-060`, `121`, `122` | **`DEC-CAND-17=A` & `BRULE-045`:** `100%` host-rendered Astryx Neutral declarative UI descriptors (`0` third-party JS, `0` custom iframes in `v1.0.0`), inheriting Light/Dark, `WCAG 2.2 AA`, `X-CSRF-Token`, and `15`-locale formatting automatically. |
| **8** | **Direct Git Extension Convenience vs Production Node Supply-Chain Safety** | `FEAT-110` vs `FEAT-058`, `108` | **`DEC-CAND-18=A` & `BRULE-046`:** Direct Git sources require immutable commit-SHA or verified signed-tag pins and accept only pre-built verifiable `.tpkg` / sandboxed guest artifacts (`DEC-CAND-11`) or declarative packs (`0` server-side compilers or build scripts). |
| **9** | **Central Multi-Instance Fleet Control vs Spoke Vault Secret Blast-Radius** | `FEAT-151`..`153` vs `FEAT-059`, `111` | **`DEC-CAND-19=A`, `ADR-CAND-26B` & `BRULE-057`:** Spokes pull/import Ed25519-signed promotions (`.tppromote`) and replay-protected directives and report signed drift/ack receipts; the Fleet Hub never holds spoke admin root credentials or spoke Vault `KEK`s/`DEK`s. |
| **10** | **Proactive Security Advisory Awareness vs Zero-Egress Air-Gap Guarantee** | `FEAT-149`, `150` vs `NFR-012` | **`DEC-CAND-20=A` & `BRULE-056`:** Update Center and `TANPOPO-SA-*` feeds are **offline-by-default** (`0` packets on boot), with explicit zero-telemetry onboarding opt-in for connected users and signed file import for air-gapped enclaves (`0` unattended binary swaps/restarts). |

---

## 3. Confirmation of Zero Unresolved Material Scope Conflicts

- **Audit Result:** Across all `153` approved features (`FEAT-001`..`FEAT-153`), `13` approved strategic decisions, and `G1`..`G6` + Remediation review refinements, **zero material product-scope infeasibilities or contradictions** require altering Founder-approved `SCEN-E` scope. All `13` deferred architectural decisions (`DEC-CAND-04, 08, 09, 11, 12, 15, 16, 21, 22` + `DEC-CAND-23..26`, with `DEC-CAND-26` decomposed into `ADR-CAND-26A` and `ADR-CAND-26B`) are pure technical design selections cleanly scoped for **`TEEP-03`**.
