# ADR-CAND-21 — Immutable Content-Addressed Configuration Revisions, Semantic AST Diff & Non-Resurrecting Forward Rollback

| Field | Value |
|---|---|
| **ADR ID** | `ADR-CAND-21` |
| **Upstream Decision ID** | `DEC-CAND-21` *(Immutable Configuration Revision History, Semantic Diff & Rollback Storage Schema)* |
| **Status** | **`ACCEPTED_AT_TEEP_03_GATE (DEC-100, 2026-12-01 — Governing TEEP-04 Formal Specifications)`** |
| **Date** | `2026-11-29` |
| **Mission / Branch** | `TEEP-03` (`planning/teep-03-architecture`) |
| **Impacted Features (`SCEN-E`)** | `FEAT-015`, `FEAT-021`, `FEAT-120`, `FEAT-143`, `FEAT-144` *(plus downstream lineage integration with `FEAT-068`, `FEAT-088`, `FEAT-139`, `FEAT-148`, `FEAT-152`)* |
| **Architectural Enablers & Lifecycles** | `ARCH-006`, `ARCH-010`, `ARCH-011`, `ARCH-012` · `LC-01`, `LC-02`, `LC-03`, `LC-04`, `LC-09`, `LC-10`, `LC-11`, `LC-12`, `LC-16`, `LC-20` |
| **Impacted NFRs** | `NFR-009` (`10,000`-org scale), `NFR-012` (Zero-egress air-gap), `NFR-013` / `NFR-014` (`Tanpopo Design System` semantic diff UX & `15`-locale parity), `NFR-016` (Dual-DB parity), `NFR-017` (`CGO_ENABLED=0`), `NFR-018` (`Apache-2.0`) |
| **Addressed Risks & QA Debt** | `FND-002` (`ARCH-OBS-01`), `FND-006` (`PG-004`, `PG-010`), `FND-007` (`DEF-041`), `FND-015` (`DEF-060`), `FND-017` (`PG-004`), `COND-PO-02`, `COND-PO-05` |
| **Preserved Business Rules** | `BRULE-028`, `BRULE-029`, `BRULE-031`, `BRULE-033`, `BRULE-041`, `BRULE-049`, `BRULE-052`, `BRULE-053`, `BRULE-054` |

---

## 1. Context & Problem Statement

### 1.1 Frozen RC9 Baseline (`[SOURCE_VERIFIED]` & `[HISTORICAL_NOT_RETESTED_ON_RC9]`)
In frozen RC9 (`ac9ae87a68f095203de82968ac5d08729e33a531`), configuration persistence and declarative reconciliation exhibit four structural limitations confirmed by direct source inspection (`[SOURCE_VERIFIED]`):
1. **Mutable In-Place Row Overwrites Without Entity History:** Relational configuration tables (`provider_connections`, `logical_models`, `model_deployments`, `routes`, `policies`, `mcp_servers`, `agent_endpoints`) maintain a monotonic `version BIGINT NOT NULL DEFAULT 1` optimistic-concurrency counter (`db/migrations/sqlite/0007_providers_models.sql`, `0010_policies.sql`, `0011_routes.sql`, `0022_a2a_plane.sql`), overwriting previous column values in place on `PUT`/`PATCH` without preserving prior entity revisions.
2. **Flat File-Only GitOps Reconciler:** `internal/ops/gitops/reconciler.go:54-86` (`[SOURCE_VERIFIED]`) validates a single local YAML file (`<= 4 MiB`), enforces `${ENV:NAME}` placeholder syntax on secret-named keys (`reconciler.go:157-165`), verifies `tanpopo.lock` package SHA-256 digests, and atomically replaces `AppliedConfigPath` on local disk. It does not persist multi-node database revisions, workspace checkpoints, or structured dry-run diffs across Console, Admin API, Remote CLI, and GitOps (`BRULE-049`).
3. **Partial Rollback Verification Debt:** Historical QA defect `DEF-060` (`FND-015`, `[HISTORICAL_NOT_RETESTED_ON_RC9]`) left live `v1 -> v2 -> Rollback` routing verification in `PARTIAL` status.
4. **Absence of Non-Resurrection Rollback Guards:** Naive state-restoration rollback (restoring an earlier snapshot or YAML manifest verbatim) creates a severe security and compliance hazard: rolling back to an earlier revision could re-activate a compromised `REVOKED` Virtual Key (`LC-04`), re-bind a destroyed or crypto-shredded Vault secret (`LC-09`), resurrect an erased data subject or crypto-shredded organization (`LC-10`), violate an active scoped Legal Hold (`LC-12`), or widen a parent `ABAC` policy ceiling (`BRULE-029`).

### 1.2 Locked `TEEP-02B` / `TEEP-02C` Invariants & Core Architectural Tension
Under approved `SCEN-E` scope (`FEAT-015, 021, 120, 143, 144`), Tanpopo must provide:
- **Secret-Free Immutable Lineage (`BRULE-054`):** Zero raw secret material, OAuth tokens, webhook HMAC secrets, or Vault `DEK`s may ever appear in configuration revisions, diffs, `tanpopo config export` bundles, Terraform state projections, Solution Packs, or `.tppromote` Fleet couriers.
- **Semantic Field-Level Diff & What-If Coupling (`FEAT-143`, `FEAT-139`, `BRULE-052`):** Operators must inspect typed, localized AST diffs (highlighting monotonic policy narrowing vs widening, route weight shifts, and secret-slot rebind requirements) and optionally trigger metadata-only What-If simulations prior to commit or Four-Eyes approval (`BRULE-031`).
- **Non-Resurrecting Forward Rollback (`BRULE-053`, `BRULE-033`):** Rolling back any single resource or workspace checkpoint must execute as a new `If-Match`-guarded **forward revision** that preserves immutable historical revision chains, never mutates settled financial ledgers (`usage_settlements`) or `RFC 8785 JCS` audit chains, and **unconditionally refuses** to un-revoke `REVOKED` credentials, un-shred destroyed Vault keys (marking missing slots `REQUIRES_REBIND`), or resurrect erased subjects/tenants.

The **core architectural tension** is achieving `O(1)` per-edit write overhead and deduplicated storage across `10,000` organizations (`NFR-009`) on both embedded `SQLite WAL` (`Mode A`) and `PostgreSQL 16 FORCE RLS` (`Mode B/C`) while supporting atomic multi-entity workspace checkpoints (GitOps `apply` / `.tppromote`) and deterministic tombstone-aware rollback validation.

---

## 2. Evaluated Alternatives

| Evaluation Axis | Option 1: Minimal Patch of RC9 File Reconciler + Audit-Log JSON Scraping | Option 2: Full-Workspace Monolithic JSON Snapshot Blobs Per Edit | Option 3: Pure Event-Sourced CQRS Store (No Mutable Relational Projection Tables) | **Option 4 (`PROPOSED`): Per-Entity Content-Addressed `JCS` Revision Log + Workspace Manifest Checkpoints + Forward-Revision Rollback Gate** |
|---|---|---|---|---|
| **Security & Non-Resurrection (`BRULE-053, 054`)** | Weak: ad-hoc reconstruction from audit logs; prone to secret-reference drift and accidental state overwrite. | Moderate: workspace blobs exclude secrets, but whole-workspace restore risks clobbering concurrent credential revocations. | Strong lineage, but event replay complicates `GDPR` erasure (`BRULE-033`) if subject metadata ever entered historical commands. | **Strongest:** Canonical `RFC 8785 JCS` secret-slot-only payloads + mandatory **7-Gate Non-Resurrection Preflight Validator** on every forward rollback. |
| **Performance & `10,000`-Org Scale (`NFR-009`)** | Poor: scanning partitioned `audit_events` to render entity revision history is `O(M_partitions)`. | Poor: editing `1` route in a `500`-route org re-serializes all `500` entities (`O(N_entities)` write amplification per edit). | Moderate write speed, but cold `ConfigSnapshot` projection requires replaying long event streams. | **Optimal:** `O(1)` single-row insert on per-entity edit; `payload_jcs_sha256` content-addressing avoids duplicate blob storage; workspace checkpoints store lightweight `(entity_type, entity_id, revision_id)` pointers. |
| **Dual-DB & `CGO_ENABLED=0` Portability (`NFR-016, 017`)** | Portable on `Mode A` local disk only; breaks multi-pod `Mode C` stateless containers. | Portable SQL `BLOB`/`TEXT`, but bloats SQLite WAL files rapidly. | High dual-DB complexity; breaks existing RC9 `FORCE RLS` query patterns. | **100% Portable:** Identical pure-Go `RFC 8785 JCS` canonicalizer and `SQLite WAL <-> PostgreSQL 16 FORCE RLS` DDL with zero C dependencies. |
| **Migration Impact from RC9** | Minimal DDL change, fails `FEAT-143/144` multi-surface parity (`BRULE-049`). | Additive table, high storage overhead. | Destructive rewrite of `27` SQLite / `7` PG migrations (`violates ARCH-012`). | **Cleanly Additive (`ARCH-012`):** Keeps existing live operational projection tables (`routes`, `policies`, etc.) intact and seeds `rev_seq = 1` baseline revisions during expand migration. |
| **`Apache-2.0` Licensing (`NFR-018`)** | Clean (`Apache-2.0`). | Clean (`Apache-2.0`). | Clean (`Apache-2.0`). | **Clean (`100%` `Apache-2.0` / `MIT` / `BSD` stdlib + internal `jcs` package).** |
| **Operational Complexity (`Mode A` vs `Mode C`/Air-Gap)** | Divergent behavior between local YAML files (`Mode A`) and Admin API (`Mode C`). | Simple queries, expensive compaction. | High operational debugging complexity during incident response. | **Unified:** Identical revision, diff, What-If, and rollback engine across Console, Admin API, Remote CLI, GitOps, and air-gapped `.tppromote` couriers. |
| **Failure & Recovery Modes** | Partial file/DB split-brain if pod crashes mid-apply. | Concurrent edits to distinct routes conflict unnecessarily at workspace blob level. | Projection corruption bugs require full cluster rebuilds. | **Atomic TX:** Live projection update + `config_entity_revisions` append + `config_changelog` delta + `audit_events` commit in one ACID transaction. |

### Rejection Rationale for Non-Selected Options
- **Option 1** fails `Mode C` stateless pod deployments (where local `AppliedConfigPath` files are ephemeral across pods) and provides no indexed per-resource history or semantic diffing.
- **Option 2** introduces false optimistic-concurrency conflicts between two `TEAM_ADMIN` operators editing unrelated routes in the same organization and multiplies database storage by `O(N_entities)` per mutation.
- **Option 3** discards RC9's battle-tested relational schema and `FORCE RLS` policies (`db/migrations/postgres/0001_full_schema_rls_partitions.sql`), introducing high regression risk for zero additional governance benefit.

---

## 3. Empirical Spike & Dated Primary-Source Evidence

1. **`SPIKE-T03-06` — Tombstone Non-Resurrection & Canonical `RFC 8785 JCS` Hashing ([`00-SPIKE-INDEX.md`](../13-TECHNICAL-SPIKE-EVIDENCE/00-SPIKE-INDEX.md)):**
   - Empirically verified in `SPIKE-T03-06` (`backup_restore_tombstone_resurrection_cnt: 0`, **`[SIMULATED_IN_PROCESS_PROTOTYPE]`**) that replaying out-of-band tombstones over rewound state blocks resurrection of destroyed salts/keys, and verified deterministic `RFC 8785 JCS` canonicalization in `SPIKE-T03-03` (**`[RUNTIME_VERIFIED_LINUX_SIMULATED_OS_FIXTURES]`**).
   - Derived the **four mandatory `[DESIGN_PROPOSAL]` Conformance Vectors** (`specified in TEEP-04 and decomposed into TP-IMP-* implementation units in TEEP-05`) governing `SecretSlotRef` stripping (`BRULE-054`) and **Non-Resurrecting Forward Rollback (`BRULE-053`)**:
     1. *Secret-Free Serialization Vector (`[DESIGN_PROPOSAL]`):* Any attempt to serialize raw `sk-*`, `Bearer`, `PEM`, or inline secret literals into a revision payload must fail closed prior to DB write (`0` plaintext secret bytes stored).
     2. *Revoked Virtual Key Vector (`[DESIGN_PROPOSAL]`):* Rolling back a workspace checkpoint to a pre-revocation revision must refuse to restore `REVOKED` key `vk_tp_*` (`preserving REVOKED terminal state per LC-04`).
     3. *Shredded Secret Slot Vector (`[DESIGN_PROPOSAL]`):* Rolling back a `provider_connection` whose referenced `secret_credentials` row (`sec_*`) was rotated/shredded must commit the restored connection in `DEGRADED` (`sub_state = 'REQUIRES_REBIND'`) rather than resurrecting destroyed ciphertext.
     4. *Erased Subject / Shredded Org & Ledger Immutability Vector (`[DESIGN_PROPOSAL]`):* Rollback inside a `CRYPTO_SHREDDED_TOMBSTONED` organization aborts with `HTTP 410 Gone`, mutates `0` rows in `usage_settlements` / `audit_events`, and appends forward `rev_seq = N + 1` (`rollback_from_rev_seq = N`, `restored_target_rev_seq = K`).
2. **Normative Standards Referenced (`Dated Primary Sources`):**
   - **IETF `RFC 8785`** (*JSON Canonicalization Scheme — JCS*, June 2020): Canonical UTF-8 JSON byte representation for `payload_jcs_sha256` and Four-Eyes `mutation_sha256` binding (`BRULE-031`).
   - **IETF `RFC 9110` §13.1.1** (*HTTP Semantics — `If-Match` / `ETag`*, June 2022): Strong entity-tag optimistic concurrency precondition (`ETag: "rev:<entity_type>:<entity_id>:<rev_seq>:<sha256_prefix>"`).

---

## 4. Proposed Architecture Decision & Specification (`[DESIGN_PROPOSAL]`)

We propose **Option 4**: a dual-engine (`SQLite WAL` + `PostgreSQL 16 FORCE RLS`) **Immutable Content-Addressed Entity Revision Log (`config_entity_revisions`) paired with Lightweight Workspace Checkpoint Manifests (`config_workspace_revisions`), a Typed Semantic AST Diff Engine, and a 7-Gate Non-Resurrecting Forward Rollback Transaction**.

### 4.1 Dual-Engine Relational Schema (`SQLite WAL` & `PostgreSQL 16 FORCE RLS`)

```sql
-- 1. Content-addressed canonical JCS blob store (deduplicated per org_id)
CREATE TABLE config_jcs_blobs (
    org_id             VARCHAR(40) NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    payload_jcs_sha256 CHAR(64)    NOT NULL,
    schema_version     SMALLINT    NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    entity_kind        VARCHAR(32) NOT NULL,
    payload_jcs_json   TEXT        NOT NULL, -- Canonical RFC 8785 UTF-8 JSON; ZERO secret values (BRULE-054)
    byte_length        INTEGER     NOT NULL CHECK (byte_length > 0 AND byte_length <= 4194304),
    created_at_ms      BIGINT      NOT NULL,
    PRIMARY KEY (org_id, payload_jcs_sha256)
);

-- 2. Append-only per-entity revision lineage (LC-20)
CREATE TABLE config_entity_revisions (
    id                      VARCHAR(40)  NOT NULL, -- 'crev_<26_base32>'
    org_id                  VARCHAR(40)  NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id              VARCHAR(40),           -- NULL for org-level entities; populated for project-scoped entities
    entity_kind             VARCHAR(32)  NOT NULL
                            CHECK (entity_kind IN (
                                'ORG_SETTINGS', 'EXTENSION_POLICY', 'PROVIDER_CONNECTION',
                                'LOGICAL_MODEL', 'MODEL_DEPLOYMENT', 'ROUTE', 'ABAC_POLICY',
                                'BUDGET_SPEC', 'RATE_BULKHEAD', 'GUARDRAIL_PIPELINE',
                                'MCP_SERVER', 'A2A_AGENT', 'PROMPT_TEMPLATE', 'PROMPT_ALIAS',
                                'NOTIFICATION_RULE', 'RETENTION_POLICY', 'REGIONAL_CELL_BINDING'
                            )),
    entity_id               VARCHAR(64)  NOT NULL,
    rev_seq                 BIGINT       NOT NULL CHECK (rev_seq >= 1),
    prev_rev_seq            BIGINT       CHECK (prev_rev_seq IS NULL OR prev_rev_seq = rev_seq - 1),
    origin_surface          VARCHAR(24)  NOT NULL
                            CHECK (origin_surface IN ('CONSOLE', 'ADMIN_API', 'REMOTE_CLI', 'GITOPS_APPLY', 'FLEET_PROMOTE', 'SYSTEM_MIGRATION')),
    operation_kind          VARCHAR(24)  NOT NULL
                            CHECK (operation_kind IN ('CREATE', 'UPDATE', 'STATE_TRANSITION', 'ROLLBACK_FORWARD', 'RETIRE', 'DELETE_TOMBSTONE')),
    rollback_from_rev_seq   BIGINT,                -- Populated when operation_kind = 'ROLLBACK_FORWARD'
    restored_target_rev_seq BIGINT,                -- Historical rev_seq whose declarative spec was restored
    rebind_warnings_json    TEXT         NOT NULL DEFAULT '[]', -- e.g., [{"slot_id":"sec_...","status":"REQUIRES_REBIND"}]
    payload_jcs_sha256      CHAR(64)     NOT NULL,
    semantic_diff_summary   TEXT         NOT NULL DEFAULT '{}', -- Bounded AST diff digest vs prev_rev_seq
    author_principal_id     VARCHAR(40)  NOT NULL,
    approver_principal_id   VARCHAR(40),           -- Populated when gated by Four-Eyes (LC-11 / BRULE-031)
    change_request_id       VARCHAR(40),
    config_epoch            BIGINT       NOT NULL CHECK (config_epoch >= 1),
    etag                    VARCHAR(128) NOT NULL,
    created_at_ms           BIGINT       NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, entity_kind, entity_id, rev_seq),
    FOREIGN KEY (org_id, payload_jcs_sha256) REFERENCES config_jcs_blobs(org_id, payload_jcs_sha256) ON DELETE RESTRICT
);

CREATE INDEX idx_config_entity_rev_lookup
    ON config_entity_revisions (org_id, entity_kind, entity_id, rev_seq DESC);

-- 3. Multi-entity workspace checkpoint manifests (GitOps apply, Solution Pack install, .tppromote)
CREATE TABLE config_workspace_revisions (
    id                    VARCHAR(40)  NOT NULL, -- 'wrev_<26_base32>'
    org_id                VARCHAR(40)  NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id            VARCHAR(40),           -- NULL = org-wide checkpoint; NOT NULL = project-scoped checkpoint
    workspace_seq         BIGINT       NOT NULL CHECK (workspace_seq >= 1),
    label                 VARCHAR(128) NOT NULL,
    origin_surface        VARCHAR(24)  NOT NULL,
    lockfile_sha256       CHAR(64),              -- Pinned tanpopo.lock SHA-256 when extensions are referenced
    manifest_merkle_root  CHAR(64)     NOT NULL, -- JCS SHA-256 over sorted (entity_kind, entity_id, rev_seq, payload_jcs_sha256)
    what_if_receipt_id    VARCHAR(40),           -- Optional FEAT-139 simulation receipt reference
    author_principal_id   VARCHAR(40)  NOT NULL,
    approver_principal_id VARCHAR(40),
    created_at_ms         BIGINT       NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (org_id, COALESCE(project_id, ''), workspace_seq)
);

CREATE TABLE config_workspace_revision_items (
    org_id                VARCHAR(40) NOT NULL,
    workspace_revision_id VARCHAR(40) NOT NULL,
    entity_kind           VARCHAR(32) NOT NULL,
    entity_id             VARCHAR(64) NOT NULL,
    entity_revision_id    VARCHAR(40) NOT NULL,
    rev_seq               BIGINT      NOT NULL,
    PRIMARY KEY (org_id, workspace_revision_id, entity_kind, entity_id),
    FOREIGN KEY (org_id, workspace_revision_id) REFERENCES config_workspace_revisions(org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, entity_revision_id) REFERENCES config_entity_revisions(org_id, id) ON DELETE RESTRICT
);
```

- **Immutability Enforcement:** Both SQLite (`BEFORE UPDATE` / `BEFORE DELETE` triggers matching `0012_budget_ledger.sql:101-113`) and PostgreSQL (`BEFORE UPDATE` trigger + `FORCE ROW LEVEL SECURITY` tenant predicate `org_id = current_setting('app.current_org_id', true)`) block in-place mutation of `config_entity_revisions` and `config_workspace_revisions`. Retention pruning (`FEAT-051`) may only purge aged `SUPERSEDED` revisions that are (a) not the current active head, (b) not pinned by an active alias/bundle, and (c) not covered by an active scoped Legal Hold (`ADR-CAND-24`).

### 4.2 Secret-Slot-Only Canonical Envelope (`BRULE-054`)
Before any entity snapshot is canonicalized into `config_jcs_blobs`, the host `ConfigRevisionSerializer` transforms credential bindings into secret-free `SecretSlotRef` descriptors and runs `CanaryScanner` + structural secret-field rejection:

```json
{
  "credential_binding": {
    "slot_id": "sec_01j8x9m2v4k7q8r5t6w3y2z1a0",
    "logical_slot_name": "openai-prod-primary",
    "expected_secret_kind": "API_KEY",
    "bound_audience": "https://api.openai.com",
    "min_key_generation": 1
  }
}
```
Any payload containing raw secret fields (`api_key`, `client_secret`, `private_key_pem`, `webhook_secret`) with literal values rather than a `slot_id` or external `${ENV:NAME}` reference (in local file mode) is deterministically rejected with `HTTP 422 config_raw_secret_prohibited` before database persistence.

### 4.3 Typed Semantic AST Diff Engine (`FEAT-143`, `FEAT-144`)
Rather than line-based unified text diffs (which produce noisy false positives on map/slice ordering and fail to identify governance risk), `internal/ops/revision` (`Tier 6` operations layer, preserving the one-way package DAG `scripts/ci/check.go --dag` above Tier 5 `policy`/`routing`/`provider`/`finops` domain ASTs per `DOC-03`) parses two `payload_jcs_json` blobs into typed domain AST nodes and emits localized `SemanticDiffOp` records:
- **Change Classifications:** `FIELD_MODIFIED`, `TARGET_ADDED`, `TARGET_REMOVED`, `PRIORITY_REORDERED`, `SECRET_SLOT_CHANGED`, `POLICY_NARROWED_SAFE`, `POLICY_WIDENED_HIGH_RISK`, `BUDGET_CEILING_INCREASED`, `BUDGET_CEILING_DECREASED`.
- **Governance Coupling:** Any diff containing `POLICY_WIDENED_HIGH_RISK` (e.g., relaxing `restricted_jurisdictions`, enabling `allow_private_ip`, or lowering extension trust tier) automatically flags Four-Eyes approval (`LC-11`, `BRULE-031`) when organization governance policy requires dual sign-off, binding `admin_change_requests.payload_sha256` directly to the proposed `manifest_merkle_root`.

### 4.4 Forward-Revision `If-Match` Rollback & 7-Gate Non-Resurrection Protocol (`BRULE-053`)

```mermaid
sequenceDiagram
    autonumber
    actor Admin as Authorized Operator (Console / CLI / API / GitOps)
    participant CP as Control-Plane Rollback Engine
    participant Witness as TombstoneWitnessPort (ADR-CAND-27)
    participant DB as SQLite WAL / PG16 (Serializable / Row-Locked TX)
    participant Bus as Valkey Pub/Sub + ConfigChangelog (ARCH-006)

    Admin->>CP: POST /admin/v1/revisions/{entityKind}/{entityId}:rollback<br/>If-Match: "rev:ROUTE:rt_01:5:9f82a1"<br/>{"target_rev_seq": 3, "reason": "Revert canary weight"}
    CP->>Witness: CheckTombstones(org_id, project_id, referenced_subjects, referenced_keys)
    alt Erased Org / Erased Subject / Shredded Scope Tombstoned
        Witness-->>CP: TOMBSTONED (Irreversible)
        CP-->>Admin: HTTP 410 Gone (tombstone_non_resurrection_enforced)
    else Scope Alive
        CP->>DB: BEGIN TX + Lock Live Entity Row (Verify current rev_seq == 5 matches If-Match)
        CP->>DB: Load Target JCS Payload (rev_seq = 3) & Run 7-Gate Non-Resurrection Validator
        Note over CP,DB: Gate 1: Org/Project not DELETING_FENCED / CRYPTO_SHREDDED<br/>Gate 2: Referenced VirtualKeys/PATs/SAKs != REVOKED (never un-revoke)<br/>Gate 3: Missing/Shredded secret_credentials -> mark REQUIRES_REBIND<br/>Gate 4: Monotonic Parent ABAC Ceiling check (BRULE-029)<br/>Gate 5: Scoped Legal-Hold freeze check (LC-12 / BRULE-033)<br/>Gate 6: Four-Eyes approval verified if rollback widens policy (BRULE-031)<br/>Gate 7: Zero mutation of usage_settlements / budget_ledgers settled / audit_events
        CP->>DB: Upsert Live Projection + INSERT config_entity_revisions (rev_seq = 6, operation_kind = 'ROLLBACK_FORWARD', rollback_from_rev_seq = 5, restored_target_rev_seq = 3)
        CP->>DB: Append JCS Audit Event + Bump config_changelog Epoch
        CP->>DB: COMMIT
        CP->>Bus: Publish incremental delta (config_epoch)
        CP-->>Admin: HTTP 200 OK (ETag: "rev:ROUTE:rt_01:6:...", rebind_warnings: [...])
    end
```

**Explicit Non-Resurrection Enforcement Rules (`7` Mandatory Gates):**
1. **Erased Tenant / Subject Fence:** Queries both live `organizations`/`subject_privacy_salts` and `TombstoneWitnessPort` (`ADR-CAND-27`); aborts with `HTTP 410 tombstone_non_resurrection_enforced` if the tenant, project, or any bound subject identifier was erased.
2. **Terminal Credential Revocation Fence (`LC-04`):** Credentials (`vk_tp_*`, `pat_tp_*`, `sak_tp_*`, `scim_tp_*`) are excluded from declarative rollback restoration; any checkpoint referencing a `REVOKED` credential refuses to re-enable it and surfaces a structured warning.
3. **Shredded / Missing Secret-Slot Quarantine (`LC-01`, `LC-09`):** If target revision `rev=K` references `slot_id = sec_X`, and `sec_X` has been deleted or crypto-shredded, the entity's declarative settings are restored in `DISABLED` / `DEGRADED` state with `rebind_warnings = [{"slot_id": "sec_X", "status": "REQUIRES_REBIND"}]` — failing closed on Data-Plane routing until an operator binds a valid live Vault secret.
4. **Live Monotonic `ABAC` Ceiling Check (`BRULE-029`):** Target revision `rev=K` is re-evaluated against the **current** parent `Enterprise -> Org -> OrgUnit` policy ceilings; if ancestor policies narrowed since `rev=K` was authored, rollback fails closed (`HTTP 422 rollback_violates_parent_policy_ceiling`) unless narrowed to comply.
5. **Active Scoped Legal-Hold Check (`LC-12`, `BRULE-033`):** Rollback of `RETENTION_POLICY` cannot shorten retention windows below active `DUAL_CUSTODY_ACTIVE` legal-hold preservation bounds, while never blocking emergency route/provider disablement (`SUSPEND` orthogonality).
6. **Four-Eyes Approval Gate (`LC-11`, `BRULE-031`):** If rolling back from `rev=5` to `rev=3` effectively widens security posture (e.g., rolling back a guardrail enforcement tightening), Four-Eyes policies apply identically to forward edits.
7. **Financial & Audit Immutability (`BRULE-006`, `018`, `053`):** `BUDGET_SPEC` rollback updates prospective `hard_limit` configuration only (never zeroing `settled_exact` / `settled_estimated` spend or altering `usage_settlements` / `audit_events`).

---

## 5. Consequences, Residual Risks & Explicit Trade-Offs

- **Positive Consequences:**
  - Delivers `1:1` multi-surface revision history, semantic AST diffing, dry-run `plan`, and safe `If-Match` rollback across Web Console (`TDS` `SemanticDiffViewer` pattern via `src/ui/patterns`, `0` horizontal overflow `320–1920 px`, [`ADR-CAND-15`](./ADR-CAND-15-ASTRYX-NEUTRAL-LAYOUT-AND-DECLARATIVE-UI.md)), Admin API, Remote CLI, GitOps, and `.tppromote` Fleet couriers (`BRULE-049`).
  - Eliminates `O(N_entities)` snapshot write amplification via content-addressed `config_jcs_blobs` while feeding `ARCH-006` incremental `ConfigSnapshot` synchronization directly from `config_epoch`.
  - Guarantees mathematically that configuration rollback is an auditable forward transition (`rev_seq = N + 1`) that can never silently undo security revocations, Vault key destruction, or privacy erasures.
- **Explicit Trade-Offs & Residual Risks:**
  - *Storage Growth vs Compaction:* Frequent automated GitOps `apply` loops could grow `config_entity_revisions` over multi-year operation. Mitigated by `payload_jcs_sha256` blob deduplication (`no-op applies write 0 revision rows`) and configurable retention compaction (`default: retain last 200 revisions or 365 days per entity` `[DESIGN_PROPOSAL]`) for non-active, non-held revisions.
  - *Manual Secret Rebind After Destructive Secret Rotation:* When a secret slot was intentionally shredded during an incident, rolling back a connection intentionally enters `REQUIRES_REBIND` rather than restoring connectivity automatically — an explicit security-over-convenience trade-off mandated by `BRULE-053` and `BRULE-054`.

---

## 6. Phase Boundaries, Falsification Criteria & `COND-PO-05` Change-Request Trigger

- **Phase Boundaries:** `TEEP-04` defines exact SQL DDL, JCS AST schemas, and `:rollback` OpenAPI error contracts; `TEEP-05` defines implementation waves and `TP-IMP-*` work-unit decomposition.

Per `COND-PO-05` (*Stop-and-CR on Disproof*), post-`TEEP-05` implementation and verification must **halt immediately and escalate a formal Change Request** (never weakening [`CONSTRAINTS.md`](../../../../CONSTRAINTS.md) or `BRULE-053`/`054`) if any of the following falsification conditions occur:
1. **Non-Determinism Across Platforms (`NFR-017`):** `RFC 8785 JCS` canonicalization of identical configuration ASTs produces divergent `payload_jcs_sha256` digests across `linux/amd64`, `linux/arm64`, `darwin/arm64`, or `windows/amd64` under `CGO_ENABLED=0`.
2. **Secret Leakage Vector (`BRULE-054`):** Fuzzing or security testing discovers any code path where a secret value, OAuth refresh token, or wrapped `DEK` ciphertext is persisted into `config_jcs_blobs` or emitted by `tanpopo config export` / semantic diff endpoints.
3. **Resurrection Bypass (`BRULE-053`):** Any concurrent race between `RevokeVirtualKey` / `ShredOrgDEK` / `EraseSubject` and an in-flight `:rollback` transaction succeeds in restoring an active credential, resurrected tenant/subject state, or altered `usage_settlements` balance on either SQLite WAL or PostgreSQL 16.
4. **Scale Degradation (`NFR-009`):** Appending an entity revision + workspace checkpoint exceeds `p99 > 25 ms` on a seeded `10,000`-organization PostgreSQL 16 instance (`[HYPOTHESIS]`).
