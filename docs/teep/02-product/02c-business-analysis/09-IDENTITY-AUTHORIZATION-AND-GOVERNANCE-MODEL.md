# 09 — Enterprise Identity, Authorization, Delegation & Governance Model

- **Document ID:** `TEEP-02C-DOC-09`
- **Mission:** `TEEP-02C` — Comprehensive Business Analysis
- **Governed Features:** `FEAT-058`..`FEAT-068`, `FEAT-070`, `FEAT-074`, `FEAT-078`, `FEAT-079`, `FEAT-098`, `FEAT-108`, `FEAT-121`, `FEAT-151`..`FEAT-153`
- **Approved Strategic Decisions Embedded:** `DEC-CAND-01 = OPTION A` (`100% Apache-2.0` Enterprise IAM/SSO/SCIM/ABAC), `DEC-CAND-14 = OPTION A` (Optional `--admin-listen`), `DEC-CAND-19 = OPTION A` (Zero Hub possession of spoke root secrets)
- **Deferred `TEEP-03` Technical Decisions:** `DEC-CAND-09` (Policy expression engine), `DEC-CAND-12` (`ARCH-OBS-01` PostgreSQL `FORCE RLS` & instance-operator schema), `DEC-CAND-15` (Astryx Neutral Console permission/denial UX architecture), `DEC-CAND-24` (Scoped `WORM` Legal-Hold dual-custody token), `DEC-CAND-26` (`ADR-CAND-26B` Fleet spoke/courier enrollment & watermark specification)

---

## 1. Progressive Organizational Hierarchy (`BRULE-029`, `BRULE-034`)

Tanpopo's tenancy model scales from a solo developer's laptop (`Mode A`) to a global holding company (`Mode C` + Sovereign Cells) without imposing organizational ceremony on small users:

```mermaid
flowchart TD
    INST["Instance Boundary (OPERATOR — Infrastructure, KEK Lifecycle, Global Quarantine)"]
    ENT["Optional Enterprise Umbrella (Cross-Subsidiary Policy Ceilings & Consolidated FinOps)"]
    ORG["Organization Tenant Boundary (ORG_OWNER — PostgreSQL FORCE RLS Isolation Root)"]
    OU["Optional Nested OrgUnits / Divisions (0..N Levels — TEAM_ADMIN Delegation)"]
    PRJ["Project Boundary (TEAM_ADMIN / DEVELOPER — Connections, Routes, Prompts, Files, VKeys)"]
    ENV["Environment Slice (dev / staging / prod — Alias, Budget & Guardrail Scoping)"]
    CALL["Data-Plane Caller Credential (Virtual Key vk_tp_* or Short-Lived WIF STS Token)"]

    INST --> ENT
    INST --> ORG
    ENT --> ORG
    ORG --> OU
    ORG --> PRJ
    OU --> PRJ
    PRJ --> ENV
    ENV --> CALL
```

1. **Zero-Ceremony Solo & Small-Team Mode (`PER-01`, `PER-02`, `BRULE-034`):** Fresh `/setup` creates one default `Organization`, one default `Project`, and standard `dev`/`prod` environments automatically. `Enterprise` umbrellas, nested `OrgUnits`, `SAML`/`SCIM` connectors, and `Four-Eyes` approval queues remain hidden/optional until explicitly enabled.
2. **Enterprise Multi-Level Hierarchy (`FEAT-066`):** Regulated enterprises may group multiple tenant `Organizations` under an `Enterprise` umbrella and nest `OrgUnits` (business units, departments, cost centers) above `Projects` with inherited policy ceilings and roll-up budgets.
3. **Hard Tenant Isolation Root:** The `Organization` (`org_id`) remains the non-bypassable database tenant boundary (`FORCE ROW LEVEL SECURITY` in PostgreSQL). Even `INSTANCE OPERATOR` actions (`ACT-01`) operate on infrastructure metadata, health, KEK envelopes, and global containment without reading tenant prompts, secrets, or unmasked business payloads (`DEC-CAND-12` schema mechanics evaluated in `TEEP-03`).

---

## 2. Authentication Planes & Credential Lifecycles (`LC-04`)

| Identity Class | Supported Mechanisms (`v1.0.0` `Apache-2.0`) | Scope & Binding | Revocation & Expiry Contract (`BRULE-028`) |
|---|---|---|---|
| **Human Workforce Console & CLI** | Local password + `WebAuthn`/Passkey/`TOTP` MFA (`FEAT-060`), Multi-Org `OIDC` (`PKCE`), `SAML 2.0` (`FEAT-061`). | Persistent revocable server-backed session (`HttpOnly`, `SameSite`, `X-CSRF-Token`) surviving restarts (`FEAT-060`). | Explicit session revoke, password/MFA reset, or `SCIM active=false` (`FEAT-062`) terminates active sessions across all cluster nodes in `p99 < 5.0 s` (`[HYPOTHESIS]`, `NFR-003`). |
| **Workforce Provisioning** | `SCIM 2.0` Users & Groups (`FEAT-062`) + IdP Group-to-Role claim mapping (`FEAT-061`). | Maps IdP groups deterministically onto `(Scope, Role)` bindings; initial UI role pickers never preselect `DEVELOPER` (`PG-001`). | `SCIM` group removal immediately drops derived bindings; `SCIM` user deactivation cascades across sessions, PATs, personal OAuth grants, and user-owned `vk_tp_*` keys (`100%` independent of Legal Holds). |
| **Headless Admin Automation** | Personal Access Tokens (`pat_tp_*`) & Non-Human Service Account Keys (`sak_tp_*`) (`FEAT-065`, `FND-012`). | Scoped to explicit `(Org/OrgUnit/Project, Role subset, CIDR allowlist, mandatory max TTL)`. | Verified by wired `TokenVerifier` on `/admin/v1/*`; single-click/API emergency revoke severing in-flight CLI/Terraform/GitOps mutations. |
| **Data-Plane Virtual Keys** | `vk_tp_<env>_<32_base62>` (`FEAT-067`). | Explicitly requires plane selection (`PROVIDER`, `MCP`, `A2A` — never preselecting `PROVIDER` per `PG-012`), allowed models/tools, rate/budget caps, and optional expiry. | Dual-key rotation grace window (`active_key_hash` + `previous_key_hash`); expired keys immediately project `EXPIRED` (`targeting PG-002`); Playground keys auto-revoke on `End session` (`targeting PG-006`). |
| **Secretless Workload Identity (`WIF`)** | Kubernetes ServiceAccount JWTs, `SPIFFE`/`SPIRE` X.509/JWT-SVIDs, AWS/GCP/Azure/GitHub/GitLab `OIDC` exchanged at `POST /v1/sts/token` (`FEAT-064`). | Cryptographic issuer/subject/audience/claim policy mapped to short-lived (`<= 15m` `[DESIGN_PROPOSAL]`) least-privilege data-plane or CI eval tokens (`0` static secrets stored in pods/repos). | Stale-while-revalidate JWKS/bundle cache survives transient IdP outages (`NFR-005`); trust-policy disable or subject blocklist revokes renewal and severs active streams. |

---

## 3. Canonical RBAC Roles & Monotonic ABAC Policy Precedence (`BRULE-029`)

### 3.1 Six Canonical RBAC Roles & Responsibility Matrix

| Role (`CR-04`) | Scope Eligibility | Permitted Capabilities | Explicit Prohibitions |
|---|---|---|---|
| **`OPERATOR`** | `INSTANCE` | Cluster/node/listener ops, KEK lifecycle (`FEAT-059`), backup/restore drills, global extension quarantine, `SYSTEM` audit chain verification, Fleet Hub operations. | Cannot read raw tenant Vault secrets, decrypt recipient-public-key capsules (`DEC-CAND-13=A`), resurrect erased tenants/subjects (`BRULE-055`), or bypass tenant `FORCE RLS` (`FND-001`, `DEC-CAND-12`). |
| **`ORG_OWNER`** | `ORGANIZATION` | Org settings, `OrgUnits`, `OIDC`/`SAML`/`SCIM`, org extension trust policy (`FEAT-108`), budgets, provider connections, routes, webhooks/notifications (`FND-009`), subject erasure initiation. | Cannot widen `INSTANCE` security floors, unquarantine an `INSTANCE`-quarantined malicious package, or self-approve own Four-Eyes requests. |
| **`TEAM_ADMIN`** | `ORG_UNIT`, `PROJECT` | Delegated member management (`PG-011` scope-safe), project connections, routes, prompts, eval suites, MCP grants, and Virtual Keys within parent ceilings. | Cannot weaken parent `Org`/`OrgUnit` residency, guardrail, model-license, or budget ceilings (`BRULE-029`). |
| **`SECURITY_REVIEWER`** | `INSTANCE`, `ORGANIZATION`, `ORG_UNIT` | Read security incidents, guardrail policies, `SYSTEM`/`ORG` audit logs (`PG-010`), extension nutrition labels; approve/reject Four-Eyes & `SM-06` HITL requests; trigger containment. | Cannot issue Data-Plane inference Virtual Keys or export plaintext Vault credentials. |
| **`FINOPS_VIEWER`** | `ORGANIZATION`, `ORG_UNIT`, `PROJECT` | Inspect budgets, burn-rate forecasts, rate-card provenance, `FOCUS 1.1` exports, signed settlement receipts, and cloud invoice variance reports. | Zero write/mutation access to routes, keys, secrets, prompts, or security policies. |
| **`DEVELOPER`** | `PROJECT` | Use Studio Playground, manage project prompts/evals, inspect metadata-only project traces, and issue/rotate own scoped development Virtual Keys (when permitted by project policy). | Cannot modify org/project guardrail floors, residency locks, extension trust policies, or hard budgets. |

### 3.2 Monotonic Policy Evaluation Order (`BRULE-029`)
Every Control-Plane mutation and Data-Plane admission request evaluates effective authorization as:

$$\text{EffectiveAllow} = \text{RBAC}(\text{Principal}, \text{Scope}, \text{Action}) \land \bigwedge_{s \in \{\text{Instance}, \text{Enterprise}, \text{Org}, \text{OrgUnit}, \text{Project}, \text{Env}, \text{Credential}\}} \big(\text{Permit}_s \land \neg \text{Forbid}_s\big)$$

- **Explicit `FORBID` Always Wins:** If an `Organization` policy forbids non-`EU` residency or unverified extensions, no `OrgUnit`, `Project`, or `ROUTING_STRATEGY` plugin can re-admit them (`FEAT-063`).
- **Safe Policy Reset Lifecycle:** Deleting or resetting a child policy (`Project` or `OrgUnit`) deterministically reverts that scope to its parent's effective ceiling — never to an unrestricted allow-all state.
- **Non-Disclosing Denial Contract (`BRULE-030`):**
  - Cross-tenant API probes receive uniform non-disclosing `404`/`403` envelopes with zero existence, count, or timing side-channel metadata.
  - Intra-tenant Console `403` states display a clean Astryx Neutral permission explanation naming the required role/permission while suppressing zeroed metric strips, misleading empty-state illustrations, and disabled-looking mutation CTAs (targeting `PG-014` remediation).

---

## 4. Independent Four-Eyes Dual-Approval Governance (`FEAT-068`, `BRULE-031`, `LC-11`)

1. **Governed High-Risk Actions (Configurable + Mandatory Floors):**
   - Production Master `KEK` retirement & KMS root migration (`FEAT-059`)
   - Organization cryptographic shredding (`FEAT-074`)
   - `WORM` Legal-Hold creation & dual-custody hold release (`FEAT-137`)
   - Relaxing `org_extension_policies` trust tiers or approving `Delta-P` elevated extension upgrades in production (`FEAT-107`, `FEAT-108`)
   - Enabling Vault-backed interactive payload debug capture sessions (`FEAT-134`, `DEC-CAND-13=A`)
   - Promoting bundles or workspace rollbacks into `prod` environments / Fleet rings when Four-Eyes policy is enabled (`FEAT-143`, `FEAT-152`)
2. **Cryptographic Mutation-Digest Binding & Self-Approval Ban:**
   - Each `ApprovalRequest` (`LC-11`) records `proposer_principal_id`, canonical `RFC 8785 JCS` before/after diff digest (`mutation_sha256`), pre-computed What-If / Blast-Radius summary where applicable, and hard expiration TTL.
   - Any attempt by `proposer_principal_id` (including via a secondary PAT, Service Account, or cross-org binding owned by the same human identity) to approve their own request fails closed (`403 four_eyes_self_approval_forbidden`), verified on both SQLite and PostgreSQL (`QA-005` residual gap tracked in `FND-018`).
   - If the underlying target resource `ETag`/revision changes before approval execution, the request transitions to `EXPIRED_STALE_DIFF` (`409`) rather than overwriting concurrent edits blindly.
