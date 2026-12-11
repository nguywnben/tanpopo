# 08 — Normative Specification: Operational Resilience, Chaos Studio, Immutable Config Revisions, GitOps/IaC, Verified DR & Multi-Instance Fleet (`DOM-24` .. `DOM-26`, `FEAT-139` .. `FEAT-153`)

- **Document ID:** `TEEP-04-DOC-08`
- **Mission:** `TEEP-04` — Comprehensive Specification Engineering
- **Governed Scope (`SCEN-E`, `15` Features):** `DOM-24` (`FEAT-139..142`), `DOM-25` (`FEAT-143..148`), `DOM-26` (`FEAT-149..153`)
- **Architecture Gate Authorization:** **`APPROVED BY FOUNDER & COORDINATOR` (`DEC-100`, `2026-12-01`)** *(All `15` `ADR-CAND-*` records ratified: `PROPOSED` → `ACCEPTED_AT_TEEP_03_GATE`)*
- **Active Gate Boundary:** **`TEEP-04 — SPECIFICATION REVIEW GATE` APPROVED (DEC-102)** *(Zero `TP-IMP-*` units created; `TEEP-05` wave decomposition, production feature code, and `GATE-REL-07` release publication remain **`BLOCKED`**; all `20` `FND-*`, historical `DEF-*`, `PG-001..014`, `RR-001..029`, and `COND-PO-01..05` remain **`OPEN / UNVERIFIED_IN_PRODUCTION`** per `SPEC-RECON-04`).*
- **Normative Anchors:** [`01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md`](./01-INTAKE-GATE-CLOSURE-AND-SPECIFICATION-RECONCILIATIONS.md) (`SPEC-RECON-01..05`) · [`06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md`](./06-SPEC-DOM-16-TO-20-OPERATIONS-EXTENSIONS-MARKETPLACE-NOTIFICATIONS-AND-DX.md) · [`07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md`](./07-SPEC-DOM-21-TO-23-ASYNC-MEDIA-CONTEXT-RAG-PRIVACY-AND-SOVEREIGNTY.md) · [`12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md`](./12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md) · [`ADR-CAND-16`](../03-architecture/12-ADR-REGISTER/ADR-CAND-16-PG-BACKUP-RESTORE-AND-GOFIPS140-PROFILE.md) · [`ADR-CAND-21`](../03-architecture/12-ADR-REGISTER/ADR-CAND-21-IMMUTABLE-CONFIG-REVISIONS-AND-SAFE-ROLLBACK.md) · [`ADR-CAND-26B`](../03-architecture/12-ADR-REGISTER/ADR-CAND-26B-FLEET-SPOKE-ENROLLMENT-AND-SIGNED-COURIERS.md) · [`ADR-CAND-27`](../03-architecture/12-ADR-REGISTER/ADR-CAND-27-OUT-OF-BAND-ERASURE-TOMBSTONE-WITNESS-JOURNAL.md) · [`CONSTRAINTS.md`](../../../CONSTRAINTS.md)

---

## 1. Canonical Dual-Engine Relational DDL (`Group G8` Config, Resilience, DR & Fleet — `SPEC-RECON-01..05`)

Every table below uses the exact canonical physical table names from `SPEC-RECON-05` (`0` synonym or unlisted extra tables) and adheres strictly to `SPEC-RECON-01` (`SQLite STRICT` types `TEXT`, `INTEGER`, `BLOB` only, mapped `1:1` to `PostgreSQL 16` `SCHEMA tanpopo` under `5`-role `FORCE ROW LEVEL SECURITY` + `BEFORE UPDATE / BEFORE DELETE` immutability triggers):

```sql
-- 1. Secret-free content-addressed canonical RFC 8785 JCS blob store (ADR-CAND-21)
CREATE TABLE config_jcs_blobs (
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    payload_jcs_sha256                   TEXT NOT NULL CHECK (typeof(payload_jcs_sha256) = 'text' AND length(payload_jcs_sha256) = 64),
    schema_version                       INTEGER NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    entity_kind                          TEXT NOT NULL CHECK (length(entity_kind) <= 32),
    payload_jcs_json                     TEXT NOT NULL CHECK (json_valid(payload_jcs_json)),
    byte_length                          INTEGER NOT NULL CHECK (byte_length >= 1 AND byte_length <= 4194304),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, payload_jcs_sha256),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- 2. Append-only per-entity revision lineage (LC-20, rev_* resource prefix)
CREATE TABLE config_entity_revisions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT CHECK (project_id IS NULL OR (length(project_id) <= 40)),
    entity_kind                          TEXT NOT NULL CHECK (entity_kind IN ('ORG_SETTINGS', 'EXTENSION_POLICY', 'PROVIDER_CONNECTION', 'LOGICAL_MODEL', 'MODEL_DEPLOYMENT', 'ROUTE', 'ABAC_POLICY', 'BUDGET_SPEC', 'RATE_BULKHEAD', 'GUARDRAIL_PIPELINE', 'MCP_SERVER', 'A2A_AGENT', 'PROMPT_TEMPLATE', 'PROMPT_ALIAS', 'NOTIFICATION_RULE', 'RETENTION_POLICY', 'REGIONAL_CELL_BINDING')),
    entity_id                            TEXT NOT NULL CHECK (length(entity_id) <= 64),
    rev_seq                              INTEGER NOT NULL CHECK (rev_seq >= 1),
    prev_rev_seq                         INTEGER,
    origin_surface                       TEXT NOT NULL CHECK (origin_surface IN ('CONSOLE', 'ADMIN_API', 'REMOTE_CLI', 'GITOPS_APPLY', 'FLEET_PROMOTE', 'SYSTEM_MIGRATION')),
    operation_kind                       TEXT NOT NULL CHECK (operation_kind IN ('CREATE', 'UPDATE', 'STATE_TRANSITION', 'ROLLBACK_FORWARD', 'RETIRE', 'DELETE_TOMBSTONE')),
    rollback_from_rev_seq                INTEGER,
    restored_target_rev_seq              INTEGER,
    rebind_warnings_jcs                  TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(rebind_warnings_jcs)),
    payload_jcs_sha256                   TEXT NOT NULL CHECK (typeof(payload_jcs_sha256) = 'text' AND length(payload_jcs_sha256) = 64),
    semantic_diff_jcs                    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(semantic_diff_jcs)),
    author_principal_id                  TEXT NOT NULL CHECK (length(author_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    change_request_id                    TEXT CHECK (change_request_id IS NULL OR (length(change_request_id) <= 40)),
    config_epoch                         INTEGER NOT NULL CHECK (config_epoch >= 1),
    etag                                 TEXT NOT NULL CHECK (length(etag) <= 128),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, entity_kind, entity_id, rev_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, payload_jcs_sha256) REFERENCES config_jcs_blobs(org_id, payload_jcs_sha256) ON DELETE RESTRICT,
    CHECK (prev_rev_seq IS NULL OR prev_rev_seq = rev_seq - 1)
) STRICT;

-- 3. Multi-entity workspace checkpoint manifests (GitOps apply, .tpsol Solution Pack, .tppromote)
CREATE TABLE config_workspace_revisions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL DEFAULT '' CHECK (length(project_id) <= 40),
    workspace_seq                        INTEGER NOT NULL CHECK (workspace_seq >= 1),
    label                                TEXT NOT NULL CHECK (length(label) <= 128),
    origin_surface                       TEXT NOT NULL CHECK (length(origin_surface) <= 24),
    lockfile_sha256                      TEXT CHECK (lockfile_sha256 IS NULL OR (typeof(lockfile_sha256) = 'text' AND length(lockfile_sha256) = 64)),
    items_jcs_json                       TEXT NOT NULL CHECK (json_valid(items_jcs_json)),
    manifest_merkle_root                 TEXT NOT NULL CHECK (typeof(manifest_merkle_root) = 'text' AND length(manifest_merkle_root) = 64),
    what_if_receipt_jcs                  TEXT CHECK (what_if_receipt_jcs IS NULL OR json_valid(what_if_receipt_jcs)),
    author_principal_id                  TEXT NOT NULL CHECK (length(author_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, project_id, workspace_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- 4. Portable signed SOLUTION_PACK (.tpsol) installation tracking (FEAT-147, sol_*)
CREATE TABLE solution_pack_deployments (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    project_id                           TEXT NOT NULL CHECK (length(project_id) <= 40),
    pack_id                              TEXT NOT NULL CHECK (length(pack_id) <= 128),
    pack_version                         TEXT NOT NULL CHECK (length(pack_version) <= 48),
    pack_tree_sha256                     TEXT NOT NULL CHECK (typeof(pack_tree_sha256) = 'text' AND length(pack_tree_sha256) = 64),
    bound_variables_jcs                  TEXT NOT NULL CHECK (json_valid(bound_variables_jcs)),
    base_workspace_rev_id                TEXT NOT NULL CHECK (length(base_workspace_rev_id) <= 40),
    state                                TEXT NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'UPGRADE_PLANNED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV', 'REMOVED')),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, project_id, id),
    UNIQUE (org_id, project_id, pack_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

-- 5. Verified Backup, PITR & Isolated Restore-Drill Receipts (FEAT-096, ADR-CAND-16, ADR-CAND-27)
CREATE TABLE backup_verification_runs (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    storage_engine                       TEXT NOT NULL CHECK (storage_engine IN ('sqlite', 'postgres')),
    run_kind                             TEXT NOT NULL CHECK (run_kind IN ('BACKUP_CREATE', 'ENVELOPE_VERIFY', 'ISOLATED_RESTORE_DRILL')),
    backup_uri                           TEXT NOT NULL,
    manifest_sha256                      TEXT NOT NULL CHECK (typeof(manifest_sha256) = 'text' AND length(manifest_sha256) = 64),
    referenced_kek_ids_jcs               TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(referenced_kek_ids_jcs)),
    witness_seq_watermark                INTEGER NOT NULL CHECK (witness_seq_watermark >= 0),
    witness_anchor_mode                  TEXT NOT NULL CHECK (witness_anchor_mode IN ('DUAL_DOMAIN_WORM_AND_ANCHOR', 'MODE_A_LOCAL_NON_BYZANTINE_WITNESS')),
    achieved_rpo_ms                      INTEGER CHECK (achieved_rpo_ms IS NULL OR (achieved_rpo_ms >= 0)),
    achieved_rto_ms                      INTEGER CHECK (achieved_rto_ms IS NULL OR (achieved_rto_ms >= 0)),
    verdict                              TEXT NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    diagnostic_codes_jcs                 TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(diagnostic_codes_jcs)),
    signed_receipt_jcs_json              TEXT NOT NULL CHECK (json_valid(signed_receipt_jcs_json)),
    completed_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (id)
) STRICT;

-- 6. Hermetic Chaos Studio Drill Receipts & Forensic Incident Dossiers (FEAT-141, FEAT-142)
CREATE TABLE chaos_drill_receipts (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    suite_name                           TEXT NOT NULL CHECK (length(suite_name) <= 64),
    isolated_drill_scope                 TEXT NOT NULL CHECK ((length(isolated_drill_scope) <= 128) AND (isolated_drill_scope GLOB '__tanpopo_drill_*')),
    external_egress_bytes                INTEGER NOT NULL DEFAULT 0 CHECK (external_egress_bytes = 0),
    verdict                              TEXT NOT NULL CHECK (verdict IN ('PASSED', 'FAILED')),
    signed_receipt_jcs_json              TEXT NOT NULL CHECK (json_valid(signed_receipt_jcs_json)),
    ed25519_sig_b64                      TEXT NOT NULL,
    executed_by_principal_id             TEXT NOT NULL CHECK (length(executed_by_principal_id) <= 40),
    completed_at_ms                      INTEGER NOT NULL,
    PRIMARY KEY (id),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

CREATE TABLE incident_dossiers (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    subject_entity_kind                  TEXT NOT NULL CHECK (length(subject_entity_kind) <= 32),
    subject_entity_id                    TEXT NOT NULL CHECK (length(subject_entity_id) <= 64),
    state                                TEXT NOT NULL CHECK (state IN ('DETECTED', 'CONTAINED', 'REMEDIATING', 'RECOVERY_VERIFIED', 'DOSSIER_SEALED')),
    coverage_status                      TEXT NOT NULL CHECK (coverage_status IN ('COMPLETE_ONLINE', 'PARTIAL_COLD_BOUNDARY')),
    earliest_online_partition_ms         INTEGER NOT NULL,
    matched_invocation_count             INTEGER NOT NULL DEFAULT 0 CHECK (matched_invocation_count >= 0),
    dossier_jcs_json                     TEXT NOT NULL CHECK (json_valid(dossier_jcs_json)),
    ed25519_sig_b64                      TEXT NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

-- 7. Security Advisories (TANPOPO-SA-*) & Multi-Instance Fleet Tables (FEAT-150..153, ADR-CAND-26B)
CREATE TABLE security_advisories (
    advisory_id                          TEXT NOT NULL CHECK (length(advisory_id) <= 48),
    severity                             TEXT NOT NULL CHECK (severity IN ('LOW', 'MEDIUM', 'VULNERABILITY_HIGH', 'CRITICAL_MALICIOUS')),
    affected_component_kind              TEXT NOT NULL CHECK (affected_component_kind IN ('CORE_BINARY', 'EXTENSION_TPKG', 'MODEL_PACK')),
    package_id                           TEXT NOT NULL CHECK (length(package_id) <= 128),
    affected_range_or_sha256             TEXT NOT NULL,
    fixed_version                        TEXT CHECK (fixed_version IS NULL OR (length(fixed_version) <= 48)),
    osv_payload_jcs_json                 TEXT NOT NULL CHECK (json_valid(osv_payload_jcs_json)),
    feed_expires_at_ms                   INTEGER NOT NULL,
    ingested_at_ms                       INTEGER NOT NULL,
    PRIMARY KEY (advisory_id)
) STRICT;

CREATE TABLE fleet_spokes (
    spoke_id                             TEXT NOT NULL CHECK (length(spoke_id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    display_name                         TEXT NOT NULL CHECK (length(display_name) <= 128),
    environment_stage                    TEXT NOT NULL CHECK (environment_stage IN ('DEV', 'STAGING', 'PROD', 'AIRGAP')),
    connectivity_mode                    TEXT NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    spoke_ed25519_pub_b64                TEXT NOT NULL CHECK (length(spoke_ed25519_pub_b64) <= 128),
    expected_manifest_sha256             TEXT CHECK (expected_manifest_sha256 IS NULL OR (typeof(expected_manifest_sha256) = 'text' AND length(expected_manifest_sha256) = 64)),
    reported_manifest_sha256             TEXT CHECK (reported_manifest_sha256 IS NULL OR (typeof(reported_manifest_sha256) = 'text' AND length(reported_manifest_sha256) = 64)),
    last_heartbeat_at_ms                 INTEGER,
    heartbeat_sla_ms                     INTEGER NOT NULL DEFAULT 300000 CHECK (heartbeat_sla_ms >= 10000),
    issued_promote_seq                   INTEGER NOT NULL DEFAULT 0 CHECK (issued_promote_seq >= 0),
    acked_promote_seq                    INTEGER NOT NULL DEFAULT 0 CHECK (acked_promote_seq >= 0),
    issued_revoke_seq                    INTEGER NOT NULL DEFAULT 0 CHECK (issued_revoke_seq >= 0),
    acked_revoke_seq                     INTEGER NOT NULL DEFAULT 0 CHECK (acked_revoke_seq >= 0),
    state                                TEXT NOT NULL CHECK (state IN ('ENROLLED_HEALTHY', 'DRIFT_DETECTED', 'DELAYED_HEARTBEAT', 'OFFLINE_AIRGAPPED', 'DIRECTIVE_PENDING_ACK', 'DIRECTIVE_ACKED', 'IDENTITY_REVOKED')),
    created_at_ms                        INTEGER NOT NULL,
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, spoke_id),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (typeof(spoke_ed25519_pub_b64) = 'text' AND length(spoke_ed25519_pub_b64) = 44 AND substr(spoke_ed25519_pub_b64, 44, 1) = '=' AND substr(spoke_ed25519_pub_b64, 43, 1) IN ('A', 'E', 'I', 'M', 'Q', 'U', 'Y', 'c', 'g', 'k', 'o', 's', 'w', '0', '4', '8') AND trim(substr(spoke_ed25519_pub_b64, 1, 42), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

CREATE TABLE fleet_spoke_binding (
    fleet_id                             TEXT NOT NULL CHECK (length(fleet_id) <= 40),
    spoke_id                             TEXT NOT NULL CHECK (length(spoke_id) <= 40),
    connectivity_mode                    TEXT NOT NULL CHECK (connectivity_mode IN ('CONNECTED_PULL', 'OFFLINE_COURIER')),
    hub_base_url                         TEXT,
    hub_trust_roots_jcs_json             TEXT NOT NULL CHECK (json_valid(hub_trust_roots_jcs_json)),
    spoke_identity_secret_id             TEXT NOT NULL CHECK (length(spoke_identity_secret_id) <= 40),
    local_constitution_jcs_json          TEXT NOT NULL CHECK (json_valid(local_constitution_jcs_json)),
    last_promote_seq                     INTEGER NOT NULL DEFAULT 0 CHECK (last_promote_seq >= 0),
    last_revoke_seq                      INTEGER NOT NULL DEFAULT 0 CHECK (last_revoke_seq >= 0),
    last_inventory_seq                   INTEGER NOT NULL DEFAULT 0 CHECK (last_inventory_seq >= 0),
    enrollment_state                     TEXT NOT NULL CHECK (enrollment_state IN ('ACTIVE', 'IDENTITY_REVOKED')),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (fleet_id)
) STRICT;

CREATE TABLE fleet_promotions (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    target_spoke_id                      TEXT NOT NULL CHECK (length(target_spoke_id) <= 40),
    source_stage                         TEXT NOT NULL CHECK (source_stage IN ('DEV', 'STAGING', 'PROD_CANARY')),
    target_stage                         TEXT NOT NULL CHECK (target_stage IN ('STAGING', 'PROD_CANARY', 'PROD', 'AIRGAP')),
    monotonic_seq                        INTEGER NOT NULL CHECK (monotonic_seq >= 1),
    workspace_manifest_sha256            TEXT NOT NULL CHECK (typeof(workspace_manifest_sha256) = 'text' AND length(workspace_manifest_sha256) = 64),
    slot_remappings_jcs                  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(slot_remappings_jcs)),
    proposer_principal_id                TEXT NOT NULL CHECK (length(proposer_principal_id) <= 40),
    approver_principal_id                TEXT CHECK (approver_principal_id IS NULL OR (length(approver_principal_id) <= 40)),
    envelope_jcs_json                    TEXT NOT NULL CHECK (json_valid(envelope_jcs_json)),
    ed25519_sig_b64                      TEXT NOT NULL,
    state                                TEXT NOT NULL CHECK (state IN ('PLANNED_DIFFED', 'SIMULATED_WHAT_IF', 'APPROVAL_PENDING', 'APPLIED_COMMITTED', 'SUPERSEDED', 'ROLLED_BACK_FORWARD_REV')),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE,
    CHECK (approver_principal_id IS NULL OR approver_principal_id <> proposer_principal_id),
    CHECK (typeof(ed25519_sig_b64) = 'text' AND length(ed25519_sig_b64) = 88 AND substr(ed25519_sig_b64, 87, 2) = '==' AND substr(ed25519_sig_b64, 86, 1) IN ('A', 'Q', 'g', 'w') AND trim(substr(ed25519_sig_b64, 1, 85), 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/') = '')
) STRICT;

CREATE TABLE fleet_directives (
    id                                   TEXT NOT NULL CHECK (length(id) <= 40),
    org_id                               TEXT NOT NULL CHECK (length(org_id) <= 40),
    target_spoke_id                      TEXT NOT NULL CHECK (length(target_spoke_id) <= 40),
    monotonic_seq                        INTEGER NOT NULL CHECK (monotonic_seq >= 1),
    directive_kind                       TEXT NOT NULL CHECK (directive_kind IN ('QUARANTINE_EXTENSION', 'BLOCK_PROVIDER_HOST', 'APPLY_FORBID_POLICY', 'IMPORT_ADVISORY_SA', 'LIFT_DIRECTIVE', 'REVOKE_SPOKE_ENROLLMENT')),
    payload_jcs_json                     TEXT NOT NULL CHECK (json_valid(payload_jcs_json)),
    cosignatures_jcs_json                TEXT NOT NULL CHECK (json_valid(cosignatures_jcs_json)),
    expires_at_ms                        INTEGER NOT NULL,
    created_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, target_spoke_id, monotonic_seq),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

CREATE TABLE fleet_directive_watermarks (
    fleet_id                             TEXT NOT NULL CHECK (length(fleet_id) <= 40),
    spoke_id                             TEXT NOT NULL CHECK (length(spoke_id) <= 40),
    stream_kind                          TEXT NOT NULL CHECK (stream_kind IN ('PROMOTE', 'REVOKE', 'INVENTORY')),
    last_applied_hub_epoch               INTEGER NOT NULL DEFAULT 0 CHECK (last_applied_hub_epoch >= 0),
    last_applied_seq                     INTEGER NOT NULL DEFAULT 0 CHECK (last_applied_seq >= 0),
    last_envelope_sha256                 TEXT NOT NULL CHECK (typeof(last_envelope_sha256) = 'text' AND length(last_envelope_sha256) = 64),
    updated_at_ms                        INTEGER NOT NULL,
    PRIMARY KEY (fleet_id, spoke_id, stream_kind)
) STRICT;
```

---

## 2. Historical `What-If` Replay, `8`-Layer Blast-Radius DAG, Chaos Studio & Forensic Dossiers (`DOM-24`, `FEAT-139..142`)

### 2.1 Side-Effect-Free Historical `What-If` Simulator (`FEAT-139`, `INN-01`, `BRULE-052`)

1. **Single-Kernel Evaluation (`POST /admin/v1/simulations/what-if`, `AC-139-01`):**
   - Streams historical `request_traces_meta` + `usage_settlements` rows over `[from_ms, to_ms]` (`7d..30d`, `0` prompt bytes required per `BRULE-025`) through an in-memory candidate `ConfigSnapshot` invoking the **exact Data-Plane `Resolver.Resolve` and `Uint128Pico` `pricing.Calculate` functions** (`targeting >= 50,000 traces/s [HYPOTHESIS]`; `0` DB mutations, `0` external network calls).
   - Enforces caller `FORCE RLS` + `(org_id, org_unit_id, project_id)` RBAC ceilings (`returning 403 on unauthorized sibling project filters and scanning 0 foreign rows`, `AC-139-03`), bounded by `max_scan_rows = 500,000` and `max_wall_ms = 10,000` (`stamping coverage_status = "TRUNCATED_SAMPLE"` when capped).
2. **Epistemic Separation in `SimulationImpactReport` (`BRULE-052`, `AC-139-02`):**
   - **`deterministic_outcomes`:** Exact counts of newly blocked residency/ABAC/capability calls, primary-to-fallback shifts, and exact historical token repricing under candidate `RateCard`s.
   - **`payload_dependent_uncertainties`:** Explicitly flags rules whose true impact depends on unseen payload text (`regex/neural content guardrails`, `semantic cache similarity`, `model-swap output verbosity`) as `NON_SIMULATABLE_PAYLOAD_DEPENDENT` with `[p10_pico_str, p90_pico_str]` `PROJECTED` intervals and a 1-click `Start Shadow Canary` (`FEAT-092`) action.

### 2.2 `8`-Layer Topology & Blast-Radius Cut-Set Engine (`FEAT-140`, `INN-03`, `BRULE-051`)

1. **Directed `8`-Layer Projection (`GET /admin/v1/topology/graph` & `POST /admin/v1/topology/blast-radius`, `AC-140-01, 03`):**
   - Traverses `Layer 1: Extension (.tpkg)` → `Layer 2: Provider Adapter` → `Layer 3: Vault Secret / DEK` → `Layer 4: Connection / MCP Server` → `Layer 5: Model Deployment / Tool Pin` → `Layer 6: Route Policy` → `Layer 7: ABAC Policy / Virtual Key / WIF` → `Layer 8: Active Streams & 24h Traffic Volume` using indexed foreign-key/binding lookups (`O(k_affected)`, zero `O(N_orgs)` sequential scans `FND-002`, strictly isolated per `org_id` `BRULE-030`).
   - Classifies every downstream route using the full `Resolver` Steps `1..5` eligibility check (`not naive target count!`): if disabling `dep_primary` (`EU`, `json_schema`) leaves only `dep_backup` (`US` or lacking `json_schema`), the route is classified **`CRITICAL_SPOF_OUTAGE`** (`AC-140-01`), offering a 1-click `Drain Gracefully First` workflow and a `WCAG 2.2 AA` keyboard-navigable tree/table equivalent (`BRULE-050`).
2. **Non-Blocking Emergency Containment Law (`BRULE-051`, `AC-140-02`):**
   - Emergency kill-switches (`FEAT-058`), credential revocations, SCIM deactivations, and malicious extension quarantines (`FEAT-109, 150, 153`) **NEVER** call or wait on `blast-radius` traversal — committing in `1` atomic SQL TX + immediate Valkey broadcast (`< 5.0 s p99 [HYPOTHESIS]`).

### 2.3 Hermetic Loopback Chaos Studio (`FEAT-141`, `INN-05`) & Forensic Incident Dossiers (`FEAT-142`, `LC-22`)

1. **Hermetic Loopback Chaos Studio (`POST /admin/v1/ops/chaos-drills/runs`, `tanpopo chaos run`, `BRULE-059`, `AC-141-01..03`):**
   - Restricted to `OPERATOR` (`403` for `ORG_OWNER`, `AC-141-02`), capped at `< 5%` CPU bulkhead `[HYPOTHESIS]`, and confined strictly to ephemeral `__tanpopo_drill_<uuid>` scopes + in-process `127.0.0.1` `fakellm`/`fakemcp` fault injectors (`429` storm, `503` brownout, `FMEA-01` mid-SSE drop, Valkey latency, `17 MiB` Wasm OOM trap, MCP schema rug-pull, concurrent lease race).
   - **Hard Router Guard:** Any drill config referencing a non-loopback host (`e.g., https://api.openai.com`) or a real customer `org_id` fails pre-flight with **`HTTP 422 non_hermetic_chaos_target_forbidden`** (`0` external packets, `USD 0` customer ledger impact). Upon completion (or crash-recovery sweep), purges `__tanpopo_drill_*` fixtures and emits an `Ed25519`-signed `ChaosDrillReceipt` (`EU DORA` `[REGULATORY_ASSUMPTION]`, verifiable offline via `tanpopo chaos verify-receipt`, `AC-141-01, 03`).
2. **Automated Forensic Incident Dossiers (`POST /admin/v1/security/forensics/dossiers`, `AC-142-01..03`):**
   - Partition-pruned composite indexes (`idx_traces_org_ext_ts`, `idx_traces_org_vkey_ts`, `idx_audit_org_target_ts` — eliminating `FND-002` Loop `#18` sequential JSON scans) compile `Ed25519`-signed `dossier.jcs.json` reports asynchronously (`0` containment delay), recording pseudonymous `psu_*` exposure counts, `AuditPartitionSeal` continuity, `LC-22` lifecycle transitions (`DETECTED -> CONTAINED -> REMEDIATING -> RECOVERY_VERIFIED -> DOSSIER_SEALED`), and stamping **`coverage_status = "PARTIAL_COLD_BOUNDARY"`** + `earliest_online_partition_ms` whenever `from_ms` predates online trace retention (`AC-142-02`, `BRULE-035`).

---

## 3. Secret-Free `JCS` Revisions, GitOps, Terraform, K8s Operator, `.tpsol` Packs & Verified DR (`DOM-25`, `FEAT-143..148`)

### 3.1 Content-Addressed Revisions & `7`-Gate Forward Rollback (`FEAT-143`, `ADR-CAND-21`, `BRULE-053, 054`)

1. **Secret-Free `JCS` Lineage (`AC-143-01`):** Every Control-Plane mutation strips credentials into `SecretSlotRef` (`{"slot_id":"sec_...","logical_slot_name":"..."}`; raw secret literals fail closed `HTTP 422 config_raw_secret_prohibited`), deduplicates canonical `RFC 8785` JSON into `config_jcs_blobs`, and appends `rev_seq = prev + 1` (`rev_*`) in `config_entity_revisions` (`ETag: "rev:<kind>:<id>:<rev_seq>:<sha256_16>"`).
2. **Forward-Only `If-Match` Rollback & `7` Non-Resurrection Gates (`POST /admin/v1/revisions/{kind}/{id}:rollback`, `AC-143-01..03`):**
   - Stale `If-Match` returns `HTTP 409` (`optimistic_lock_conflict`) with a 3-way semantic AST diff (`AC-143-03`). Valid rollback commits **`rev_seq = current + 1` (`operation_kind = 'ROLLBACK_FORWARD'`)** after passing all `7` gates (`ADR-CAND-21 §4.4`):
     1. `TombstoneWitnessPort` / `organizations` check (`410 tombstone_non_resurrection_enforced` if org/project/subject erased);
     2. Terminal `REVOKED` credentials (`vk_tp_*`, `pat_tp_*`, `sak_tp_*`, `scim_tp_*`) **never** un-revoked (`AC-143-02`);
     3. Shredded/missing `secret_credentials` slots commit target in `DEGRADED` with `rebind_warnings = [{"slot_id":"...","status":"REQUIRES_REBIND"}]` (`never restoring ciphertext`);
     4. Current parent `ABAC` ceiling check (`422 rollback_violates_parent_policy_ceiling`, `BRULE-029`);
     5. Active `5D` `legal_hold_matters` retention floor preserved (`BRULE-033`);
     6. Four-Eyes approval required if diff contains `POLICY_WIDENED_HIGH_RISK` (`BRULE-031`);
     7. Zero mutation of `usage_settlements`, settled `budget_ledgers`, or `audit_events`.

### 3.2 GitOps, Terraform Provider, K8s Operator, `.tpsol` Packs & CI PR Gate (`FEAT-144..148`)

*(Complete CLI flag grammar, HCL schemas, and CRD OpenAPI specs are normatively detailed in [`12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md`](./12-CLI-GITOPS-TERRAFORM-K8S-OPERATOR-AND-COURIER-SPECIFICATION.md) §§6–9.)*

1. **Database-Reconciling GitOps (`FEAT-144`, `AC-144-01..03`):** `tanpopo config export | diff | plan | apply` reconciles `12` resource kinds in topological order transactionally into SQLite & PG16 `FORCE RLS`, producing `0` writes and `0` `config_epoch` bumps on idempotent re-apply (`AC-144-01`), rejecting inline plaintext secrets locally before network I/O (`AC-144-03`), reporting 3-way out-of-band Console drift on `managed_by: gitops` entities (`exit code 22 [ExitContract]` on `diff --exit-code`, `AC-144-02`), and deleting omitted entities **only** when `--prune` is passed.
2. **OpenTofu / Terraform Provider (`FEAT-145`, `AC-145-01..03`):** `terraform-provider-tanpopo` (`Apache-2.0`, `CGO_ENABLED=0`) implements full CRUD + `If-Match` + `ImportState` across all `9+` core resources with `0` plaintext secrets in `terraform.tfstate` (`vault://` slots + ephemeral write-only attributes), `tanpopo config export --format hcl --include-imports`, and signed offline `filesystem_mirror` bundles (`AC-145-02`).
3. **Optional Kubernetes Operator (`FEAT-146`, `AC-146-01..03`):** `tanpopo-operator` reconciles `apiVersion: gateway.tanpopo.io/v1alpha1` CRDs (`TanpopoGateway`, `TanpopoConnection`, `TanpopoRoute`, `TanpopoPolicy`, `TanpopoBudget`, `TanpopoMCPServer`, `TanpopoA2AAgent`, `TanpopoPromptAlias`, `TanpopoWorkloadBinding`), enforcing strict Namespace-to-Project fencing (`Ready=False, Reason=NamespaceScopeDenied` on cross-project refs or parent `forbid` relaxation, `AC-146-02`) and admission-time inline secret rejection (`AC-146-03`) while keeping Core `Mode A/B` `100%` K8s-free (`REJ-003`).
4. **Portable Signed `SOLUTION_PACK`s (`.tpsol`, `FEAT-147`, `INN-04`, `AC-147-01..03`):** Pure-declarative `.tpsol` / Category `#12` archives signed under `ADR-CAND-04` containing `variables.schema.json`, `@sha256`-pinned `tanpopo.lock` dependencies, and parameterized secret-free templates (`hard-rejecting any .sh/.js/.py hook, unpinned range, or inline secret`, `AC-147-03`). Applied atomically via host-rendered `TDS` Blueprint Wizard or `tanpopo pack plan|apply|upgrade|remove`, with 3-way drift-aware `pack upgrade` preserving local operator overrides (`AC-147-02`).
5. **CI/CD Pull-Request Governance Gate (`FEAT-148`, `AC-148-01..03`) & Verified DR Coupling (`ADR-CAND-16, 27`):**
   - `tanpopo config plan --what-if 30d --fail-on-spof --fail-on-newly-blocked-pct <p> --max-monthly-delta-micros <n>` authenticates via short-lived OIDC `CI_PLANNER` tokens (`hard-denied HTTP 403 on mutating apply or secret endpoints`, `AC-148-03`), posts redacted PR Markdown + SARIF with `PROJECTED` uncertainty bounds (`AC-148-01`), and supports `100%` offline `tanpopo config validate --offline` (`AC-148-02`).
   - All workspace checkpoints (`config_workspace_revisions`) integrate seamlessly with `backup_verification_runs` (`ADR-CAND-16`) and `ADR-CAND-27` `WitnessTipAnchor` + `TombstoneWitness` pre-`/readyz` replay (`guaranteeing 0 resurrection across both config rollbacks and PITR database restores`).

---

## 4. Zero-Telemetry Updates, `TANPOPO-SA-*` Advisories & Multi-Instance Fleet (`DOM-26`, `FEAT-149..153`)

### 4.1 Offline-by-Default Update Center & Signed `TANPOPO-SA-*` Advisories (`FEAT-149, 150`, `DEC-CAND-20=A`, `BRULE-056`)

1. **Zero-Telemetry Update Center (`FEAT-149`, `AC-149-01..03`):**
   - Default `update_check_mode = "OFFLINE"` emits **`0` DNS/HTTPS packets on boot or runtime** (`AC-149-01`). Opting into `SIGNED_STATIC_FEED` performs a pure static `GET` (`0` `X-Instance-Id`, `0` org/usage query params, `AC-149-02`) or accepts offline `release-manifest.jcs.json` uploads (`422 invalid_release_signature` on tamper/expiry, `AC-149-03`), evaluating currency across (1) Core Binary (`stable`/`lts`/`rc`), (2) SQLite/PG16 Schema (`N-1`), (3) Official `.tpkg` Adapters, and (4) Model Intelligence Packs — **never** auto-downloading binaries or restarting processes (`BRULE-056`).
2. **OSV-Compatible `TANPOPO-SA-*` Advisory Matching (`FEAT-150`, `AC-150-01..03`):**
   - Matches Ed25519-signed `security_advisories` against Core SemVer and `tanpopo.lock` `@sha256` digests (`including offline CI gate tanpopo security scan-lockfile exiting code 22 on match`, `AC-150-03`).
   - Auto-quarantine (`single SQL TX + Valkey sever + async FEAT-142 dossier + deduplicated CRITICAL alert`) fires **if and only if** `severity == 'CRITICAL_MALICIOUS' && auto_quarantine_on_critical_malicious == true` (`AC-150-01`); otherwise surfaces 8-layer SPOF preview + 1-click Staged Upgrade / Calm Disable / TTL-bounded `SECURITY_REVIEWER` waiver (`AC-150-02`), and displays `ADVISORY_FEED_STALE` when `now - ingested_at > max_advisory_staleness_days`.

### 4.2 Pull/Courier Multi-Instance Fleet Governance (`FEAT-151..153`, `ADR-CAND-26B`, `BRULE-057, 058`)

1. **Dormant-by-Default Registry & Zero Hub Secret Custody (`FEAT-151`, `AC-151-01..03`):**
   - Single-instance deployments run with `0` active Fleet background loops. Enrolling a spoke (`spk_*`) generates the spoke `Ed25519` private key **exclusively inside the spoke's own Vault** (`fleet_spoke_binding.spoke_identity_secret_id`); the Fleet Hub (`fleet_spokes`) stores **only** `spoke_ed25519_pub_b64`, `.tpinventory` Merkle digests, and sequence watermarks (`0` spoke `KEK`s/`DEK`s, `0` provider keys, `0` spoke admin tokens, `AC-151-03`). Hub downtime causes **`0 ms` impact** on spoke `/v1/*` traffic (`AC-151-01`), missed heartbeats transition immediately to `DELAYED_HEARTBEAT` / `OFFLINE` (`never cached HEALTHY`), and `IDENTITY_REVOKED` spokes fail subsequent heartbeats with `HTTP 401` (`AC-151-02`).
2. **Staged `.tppromote` Pipelines (`FEAT-152`, `AC-152-01..03`):**
   - Packages secret-free `config_workspace_revisions` + `slot_remappings_jcs` + `@sha256` `tanpopo.lock` pins (`fpr_*`), enforcing target Eval receipt (`FEAT-091`), `0`-SPOF (`FEAT-140`), `7d` What-If (`FEAT-139`), `Delta-P` (`FEAT-107`), and Four-Eyes (`proposer != approver`; self-approval returns `403`, tampered bundle returns `422 invalid_promotion_signature`, `AC-152-02`). Spoke apply checks `SpokeConstitution` (`FORBID > PERMIT`) and supports non-resurrecting promotion rollback (`AC-152-03`).
3. **M-of-N `.tprevoke` Emergency Broadcast & Monotonic Watermarks (`FEAT-153`, `AC-153-01..03`):**
   - Emergency directives (`fdr_*`) require **`M-of-N` (`>= 2`) distinct root co-signatures** (`OPERATOR` + `SECURITY_REVIEWER`) and are **strictly restrictive-only** (`any payload containing PERMIT rules, route additions, or secret reads is hard-rejected with 0 config changes + CRITICAL SYSTEM tamper alert`, `AC-153-02`).
   - Spokes verify `monotonic_seq > fleet_directive_watermarks.last_applied_seq` (`rejecting replays 409`), enforce `FLEET_FLOOR` locally (`blocking local single-admin re-enablement with HTTP 409 fleet_floor_enforced until a signed LIFT_DIRECTIVE arrives`, `AC-153-03`), and return signed `.tpinventory` `DIRECTIVE_ACKED` receipts while the Hub UI transparently displays `DIRECTIVE_PENDING_ACK`, `DELAYED_HEARTBEAT`, and `OFFLINE_AIRGAPPED` spokes (`AC-153-01`).

---

## 5. Authoritative Feature, Requirement (`BR-*`), Rule (`BRULE-*`) & Acceptance Criteria (`AC-*`) Conformance Matrix (`DOM-24 .. DOM-26`)

| Feature ID & Domain | Lifecycle | Authoritative `BR-*` IDs | Enforced `BRULE-*` IDs | Verified By `AC-*` IDs (`POS` & `NEG`) |
|---|---|---|---|---|
| **`FEAT-139`** (`DOM-24` — Metadata-Only Historical `What-If` Policy, Routing & Cost Simulator) | `LC-20` | `BR-139-01`, `BR-139-02`, `BR-139-03` | `BRULE-052`, `BRULE-001`, `BRULE-013`, `BRULE-017`, `BRULE-025`, `BRULE-029`, `BRULE-030`, `BRULE-060` | `AC-139-01`, `AC-139-02`, `AC-139-03` |
| **`FEAT-140`** (`DOM-24` — Live `8`-Layer Dependency Topology & SPOF Cut-Set Preview) | `LC-20` | `BR-140-01`, `BR-140-02`, `BR-140-03` | `BRULE-051`, `BRULE-001`, `BRULE-013`, `BRULE-028`, `BRULE-030`, `BRULE-049`, `BRULE-050` | `AC-140-01`, `AC-140-02`, `AC-140-03` |
| **`FEAT-141`** (`DOM-24` — Hermetic Loopback Chaos Studio & Signed `EU DORA` Drill Receipts) | `LC-21` | `BR-141-01`, `BR-141-02`, `BR-141-03` | `BRULE-059`, `BRULE-035`, `BRULE-049`, `BRULE-050`, `BRULE-060` | `AC-141-01`, `AC-141-02`, `AC-141-03` |
| **`FEAT-142`** (`DOM-24` — Automated Partition-Pruned Forensic Incident Dossier Exporter) | `LC-22` | `BR-142-01`, `BR-142-02`, `BR-142-03` | `BRULE-051`, `BRULE-025`, `BRULE-030`, `BRULE-033`, `BRULE-035`, `BRULE-048`, `BRULE-060` | `AC-142-01`, `AC-142-02`, `AC-142-03` |
| **`FEAT-143`** (`DOM-25` — Content-Addressed `JCS` Revisions, AST Diff & `7`-Gate Forward Rollback) | `LC-20` | `BR-143-01`, `BR-143-02`, `BR-143-03` | `BRULE-053`, `BRULE-054`, `BRULE-028`, `BRULE-029`, `BRULE-031`, `BRULE-033`, `BRULE-047`, `BRULE-049`, `BRULE-050`, `BRULE-052` | `AC-143-01`, `AC-143-02`, `AC-143-03` |
| **`FEAT-144`** (`DOM-25` — Database-Reconciling GitOps Engine: `export | diff | plan | apply`) | `LC-20` | `BR-144-01`, `BR-144-02`, `BR-144-03` | `BRULE-054`, `BRULE-053`, `BRULE-029`, `BRULE-031`, `BRULE-046`, `BRULE-049`, `BRULE-060` | `AC-144-01`, `AC-144-02`, `AC-144-03` |
| **`FEAT-145`** (`DOM-25` — Official OpenTofu & Terraform Provider `terraform-provider-tanpopo`) | `LC-20` | `BR-145-01`, `BR-145-02`, `BR-145-03` | `BRULE-054`, `BRULE-053`, `BRULE-029`, `BRULE-031`, `BRULE-049`, `BRULE-060` | `AC-145-01`, `AC-145-02`, `AC-145-03` |
| **`FEAT-146`** (`DOM-25` — Optional Kubernetes Operator & CRDs `tanpopo-operator`) | `LC-20` | `BR-146-01`, `BR-146-02` | `BRULE-054`, `BRULE-029`, `BRULE-030`, `BRULE-049`, `BRULE-060` | `AC-146-01`, `AC-146-02`, `AC-146-03` |
| **`FEAT-147`** (`DOM-25` — Signed Pure-Declarative `SOLUTION_PACK` Blueprints `.tpsol`) | `LC-20` | `BR-147-01`, `BR-147-02`, `BR-147-03` | `BRULE-044`, `BRULE-045`, `BRULE-046`, `BRULE-047`, `BRULE-050`, `BRULE-053`, `BRULE-054` | `AC-147-01`, `AC-147-02`, `AC-147-03` |
| **`FEAT-148`** (`DOM-25` — Secretless OIDC CI/CD Pull-Request Policy & FinOps Impact Gate) | `LC-20` | `BR-148-01`, `BR-148-02` | `BRULE-052`, `BRULE-054`, `BRULE-030`, `BRULE-046`, `BRULE-060` | `AC-148-01`, `AC-148-02`, `AC-148-03` |
| **`FEAT-149`** (`DOM-26` — Offline-by-Default Update Center & 4-Component Upgrade Readiness) | `LC-21` | `BR-149-01`, `BR-149-02`, `BR-149-03` | `BRULE-056`, `BRULE-030`, `BRULE-048`, `BRULE-049`, `BRULE-050`, `BRULE-060` | `AC-149-01`, `AC-149-02`, `AC-149-03` |
| **`FEAT-150`** (`DOM-26` — Signed OSV `TANPOPO-SA-*` Advisory Feed & Lockfile Vulnerability Scan) | `LC-22` | `BR-150-01`, `BR-150-02`, `BR-150-03` | `BRULE-056`, `BRULE-051`, `BRULE-046`, `BRULE-047`, `BRULE-048`, `BRULE-050` | `AC-150-01`, `AC-150-02`, `AC-150-03` |
| **`FEAT-151`** (`DOM-26` — Pull/Courier Fleet Registry, `.tpinventory` & Drift Detection) | `LC-22` | `BR-151-01`, `BR-151-02`, `BR-151-03` | `BRULE-057`, `BRULE-058`, `BRULE-054`, `BRULE-025`, `BRULE-030`, `BRULE-048`, `BRULE-050` | `AC-151-01`, `AC-151-02`, `AC-151-03` |
| **`FEAT-152`** (`DOM-26` — Staged Environment Promotion Pipelines & `.tppromote` Couriers) | `LC-20` | `BR-152-01`, `BR-152-02`, `BR-152-03` | `BRULE-057`, `BRULE-054`, `BRULE-053`, `BRULE-052`, `BRULE-031`, `BRULE-046`, `BRULE-047` | `AC-152-01`, `AC-152-02`, `AC-152-03` |
| **`FEAT-153`** (`DOM-26` — Fleet-Wide M-of-N Emergency `.tprevoke` Broadcast & Watermarks) | `LC-22` | `BR-153-01`, `BR-153-02`, `BR-153-03` | `BRULE-057`, `BRULE-051`, `BRULE-028`, `BRULE-029`, `BRULE-031`, `BRULE-048`, `BRULE-050`, `BRULE-054` | `AC-153-01`, `AC-153-02`, `AC-153-03` |
