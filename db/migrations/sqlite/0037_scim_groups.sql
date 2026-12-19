-- TP-IMP-0060 (DEC-106 migration refinement) — SCIM 2.0 group directory rows.
-- The frozen 129-table canonical schema carries scim_tokens + principals +
-- role_bindings but no group resource table; FEAT-062 SCIM Groups are
-- first-class RFC 7643 resources (Okta/Entra/Google/Keycloak sync by group
-- id), so membership is persisted here (principal IDs as a JSON array,
-- bounded by the SCIM service) and materialized into role_bindings at
-- sync time. Expand-only; SQLite 0036 remains reserved for TP-IMP-0097.
CREATE TABLE IF NOT EXISTS scim_groups (
    id              TEXT NOT NULL CHECK (length(id) <= 40),
    org_id          TEXT NOT NULL CHECK (length(org_id) <= 40),
    external_id     TEXT CHECK (external_id IS NULL OR length(external_id) <= 128),
    display_name    TEXT NOT NULL CHECK (length(display_name) <= 128),
    members_json    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(members_json)),
    version         INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at_ms   INTEGER NOT NULL,
    updated_at_ms   INTEGER NOT NULL,
    PRIMARY KEY (org_id, id),
    UNIQUE (id),
    UNIQUE (org_id, display_name),
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE
) STRICT;

CREATE INDEX IF NOT EXISTS idx_scim_groups_org_external
    ON scim_groups (org_id, external_id);
