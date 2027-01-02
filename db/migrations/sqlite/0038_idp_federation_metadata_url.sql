-- TP-IMP-0060 (DEC-106 migration refinement) — IdP metadata URL for SAML.
-- SAML 2.0 federation rows need a durable IdP metadata endpoint URL so the
-- SP can fetch (and fingerprint-pin) current signing certificates at
-- handshake/login time instead of persisting ephemeral cert material.
-- Expand-only nullable column; SQLite 0036 remains reserved for
-- TP-IMP-0097, 0037 is claimed by TP-IMP-0060 scim_groups.
ALTER TABLE idp_federations ADD COLUMN metadata_url TEXT CHECK (metadata_url IS NULL OR length(metadata_url) <= 1024);
