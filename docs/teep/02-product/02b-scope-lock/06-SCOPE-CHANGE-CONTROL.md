# 06 — Authoritative Scope Change Control Protocol

- **Document ID:** `TEEP-02B-DOC-06`
- **Governed Baseline:** `SCEN-E` (`153 / 153` features `FEAT-001`..`FEAT-153` + `13` Approved Strategic Decisions)

---

## 1. Non-Dilution & Non-Inflation Mandate

1. **Prohibition on Silent Deferral or Scope Reduction:** No business analyst, architect, coding agent, or QA reviewer may silently defer an approved `FEAT-001`..`FEAT-153` capability to `v1.1+`, mark a multi-modality or multi-surface feature 'done' after implementing only one modality/surface, or weaken security/financial/accessibility invariants to accelerate delivery.
2. **Prohibition on Silent Scope Inflation:** Coordinator review requirements (`G1`..`G6`) are elaborated within the existing `153` feature IDs (`FEAT-001`..`FEAT-153`). Agents must not silently invent `FEAT-154+` or smuggle unapproved standalone products into `v1.0.0`.

---

## 2. Classification of Refinements vs Material Scope Changes

| Change Type | Definition | Required Governance Action |
|---|---|---|
| **Type 1 — Business Analysis Elaboration (Permitted in `TEEP-02C`)** | Specifying sub-capabilities, edge-case rules, failure/recovery flows, RBAC matrices, state transitions, and positive/negative acceptance criteria within an approved `FEAT-001`..`153` boundary (including all Coordinator `G1`..`G6` review refinements). | Document with full `CAP -> FEAT -> BR -> BRULE -> UJ -> AC` traceability in `TEEP-02C`. |
| **Type 2 — Candidate Technical Substitution (Permitted in `TEEP-03`)** | Replacing a candidate internal mechanism (`ARCH-001`..`018` or `candidate_placement_subject_to_teep_03`) with a benchmark-proven equivalent or superior technical design that preserves 100% of locked user/admin/security/financial outcomes. | Record formal ADR + empirical spike evidence in `TEEP-03` for Founder/Coordinator review. |
| **Type 3 — Material Scope Change (`REQUIRES EXPLICIT FOUNDER DECISION`)** | Adding a standalone `FEAT-154+` capability, deferring any `FEAT-001`..`153` item past `v1.0.0`, altering any of the `13` approved `DEC-CAND-*` rulings, relaxing any of the `8` Product Boundaries, or waiving an `FND-*` / `COND-PO-*` assurance gate. | Register a formal **Scope Change Request Candidate (`SCR-CAND-xx`)** with evidence, affected `FEAT-*` IDs, consequences, and options; **halt unilateral change and await explicit written Founder ruling**. |

---

## 3. Protocol When Technical Conflict or Infeasibility Is Discovered (`COND-PO-05`)

If business analysis (`TEEP-02C`), architecture prototyping (`TEEP-03`), or implementation (`TEEP-04+`) uncovers a genuine regulatory, protocol, or physical conflict between two approved requirements:
1. **Document Evidence Transparently:** Record exact protocol/source citations, affected `FEAT-*` / `BR-*` / `BRULE-*` IDs, operational or security consequences, and `>= 2` concrete resolution options.
2. **Continue All Non-Blocked Work:** Complete every unaffected domain and requirement without delay.
3. **Never Reinterpret Founder Approvals Silently:** Escalate the documented conflict at the phase review gate for explicit Founder arbitration.
