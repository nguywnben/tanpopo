-- =============================================================================
-- TP-IMP-0050 Step 1 (SQLite 0028) — schema_roles_definer_and_hot_indexes
-- SQLite mirror of PG 0008 hot pack: ARCH-011 composite/partial indexes on
-- RC9-existing tables (SQLite has no CONCURRENTLY; IF NOT EXISTS keeps the
-- step idempotent). Extracted from the STRICT target contract index pack.
-- Deferred to TP-IMP-0051: idx_outbox_org_pending (needs outbox.state from
-- Step 7) and idx_settlements_period_seal (needs billing_period_ref_ms
-- from Step 4); same-named RC9 indexes are kept via IF NOT EXISTS.
-- =============================================================================
CREATE INDEX IF NOT EXISTS idx_org_encryption_keys_kek_id ON org_encryption_keys (kek_key_id);
CREATE INDEX IF NOT EXISTS idx_provider_connections_org_adapter ON provider_connections (org_id, adapter_id);
CREATE INDEX IF NOT EXISTS idx_org_ext_policies_pkg_pinned ON org_extension_policies (package_id, org_id, pinned_installation_id);
CREATE INDEX IF NOT EXISTS idx_killswitches_org_active_time ON emergency_kill_switches (org_id, active, triggered_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_role_bindings_org_scope_role ON role_bindings (org_id, scope_type, scope_id, role_name);
CREATE INDEX IF NOT EXISTS idx_admin_change_requests_principals ON admin_change_requests (initiator_principal_id, approver_principal_id);
CREATE INDEX IF NOT EXISTS idx_audit_chain_target_time ON audit_events (chain_key, target_type, target_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_extension_installations_state ON extension_installations (state);
CREATE INDEX IF NOT EXISTS idx_org_extension_policies_org_enabled ON org_extension_policies (org_id, enabled);
CREATE INDEX IF NOT EXISTS idx_provider_connections_org_state ON provider_connections (org_id, state);
CREATE INDEX IF NOT EXISTS idx_connection_secret_bindings_cred ON connection_secret_bindings (org_id, credential_id);
CREATE INDEX IF NOT EXISTS idx_model_deployments_org_conn ON model_deployments (org_id, connection_id);
CREATE INDEX IF NOT EXISTS idx_model_deployments_org_model ON model_deployments (org_id, logical_model_id);
CREATE INDEX IF NOT EXISTS idx_idempotency_records_expires ON idempotency_records (expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_policies_scope ON policies (org_id, scope_type, scope_id, policy_type, enabled);
CREATE INDEX IF NOT EXISTS idx_route_targets_order ON route_targets (org_id, route_id, priority_order, deployment_id);
CREATE INDEX IF NOT EXISTS idx_response_cache_entries_expires ON response_cache_entries (org_id, project_id, expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_agent_endpoints_org_project ON agent_endpoints (org_id, project_id, status, agent_slug);
CREATE INDEX IF NOT EXISTS idx_a2a_tasks_org_project_state ON a2a_tasks (org_id, project_id, state, created_at_ms);
CREATE INDEX IF NOT EXISTS idx_vault_pending_shred_cleanups_org ON vault_pending_shred_cleanups (org_id, shred_epoch);
CREATE INDEX IF NOT EXISTS idx_vault_shred_requests_scope ON vault_shred_requests (org_id, scope_key, status);
CREATE INDEX IF NOT EXISTS idx_member_enrollment_principal ON member_enrollment_tokens (org_id, principal_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_vkeys_env_active ON virtual_keys (org_id, project_id, env_id) WHERE state IN ('ISSUED_ACTIVE', 'ROTATING_GRACE', 'CREATED_ACTIVE', 'ROTATING_DUAL_VALID');
CREATE INDEX IF NOT EXISTS idx_vkeys_expiry_reaper ON virtual_keys (expires_at_ms, org_id) WHERE expires_at_ms IS NOT NULL AND state NOT IN ('EXPIRED', 'REVOKED', 'PURGED_METADATA_RETAINED');
CREATE INDEX IF NOT EXISTS idx_vkeys_grace_expiry_reaper ON virtual_keys (grace_expires_at_ms, org_id) WHERE previous_key_hash IS NOT NULL AND grace_expires_at_ms IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_oauth_sessions_pending_expiry ON oauth_authorization_sessions (org_id, principal_id, expires_at_ms) WHERE session_status = 'PENDING';
CREATE INDEX IF NOT EXISTS idx_oauth_token_states_refresh ON oauth_token_states (state, access_expires_at_ms) WHERE state IN ('TOKEN_VALID', 'REFRESH_GRACE_DEGRADED');
CREATE INDEX IF NOT EXISTS idx_extension_revocation_actions_pending ON extension_revocation_actions (created_at_ms) WHERE completed_at_ms IS NULL;
CREATE INDEX IF NOT EXISTS idx_ledgers_scope_active ON budget_ledgers (org_id, scope_type, scope_id, period_start_ms, period_end_ms);
CREATE INDEX IF NOT EXISTS idx_rsv_orphan_lease ON budget_reservations (lease_expires_at_ms, org_id) WHERE state IN ('RESERVATION_HELD', 'RESERVED_HOLD', 'STREAMING_ACCRUING');
CREATE INDEX IF NOT EXISTS idx_rsv_ledgers_ledger ON budget_reservation_ledgers (org_id, ledger_id);
CREATE INDEX IF NOT EXISTS idx_hold_checkpoints_updated ON valkey_hold_checkpoints (org_id, ledger_id, updated_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_chargeback ON usage_settlements (org_id, project_id, usage_accuracy, settled_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_settlements_reservation ON usage_settlements (org_id, reservation_id) WHERE reservation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_settlements_rollup ON usage_settlements (settled_at_ms, org_id, project_id, env_id, virtual_key_id);
CREATE INDEX IF NOT EXISTS idx_traces_project_time ON request_traces_meta (org_id, project_id, env_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_traces_error_lookup ON request_traces_meta (org_id, canonical_error_code, created_at_ms DESC) WHERE canonical_error_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_ext ON request_traces_meta (extension_installation_id, created_at_ms DESC) WHERE extension_installation_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_traces_blast_radius_conn ON request_traces_meta (org_id, connection_id, created_at_ms DESC) WHERE connection_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_debug_blobs_ttl ON debug_payload_blobs (expires_at_ms);
CREATE INDEX IF NOT EXISTS idx_audit_org_time ON audit_events (chain_key, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_audit_target_time ON audit_events (target_type, target_id, created_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_queue ON webhook_deliveries (status, next_attempt_at_ms) WHERE status IN ('PENDING', 'RETRY_SCHEDULED', 'RETRY_BACKOFF');
CREATE INDEX IF NOT EXISTS idx_webhook_event_outbox_pending ON webhook_event_outbox (next_attempt_at_ms, created_at_ms, id) WHERE dispatched_at_ms IS NULL AND state IN ('ENQUEUED_TX', 'RETRY_BACKOFF');
CREATE INDEX IF NOT EXISTS idx_config_changelog_org_epoch ON config_changelog (org_id, config_epoch DESC);
CREATE INDEX IF NOT EXISTS idx_cluster_nodes_heartbeat ON cluster_nodes (last_heartbeat_ms DESC);
CREATE INDEX IF NOT EXISTS idx_provider_connections_adapter_active ON provider_connections (adapter_id) WHERE state <> 'DELETED';
CREATE INDEX IF NOT EXISTS idx_model_deployments_model_active ON model_deployments (logical_model_id) WHERE state <> 'DELETED';
