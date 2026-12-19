// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/bootstrap"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

type bootstrapAvailableAdapter struct {
	ID                string   `json:"id"`
	AdapterSlug       string   `json:"adapter_slug"`
	Name              string   `json:"name"`
	ExecutionTier     string   `json:"execution_tier"`
	SupportedDialects []string `json:"supported_dialects,omitempty"`
	AllowedHosts      []string `json:"allowed_hosts,omitempty"`
	AllowPrivateIP    bool     `json:"allow_private_ip"`
}

type bootstrapStatusResponse struct {
	Initialized             bool                        `json:"initialized"`
	OfflineMode             bool                        `json:"offline_mode"`
	MultiOrgEnabled         bool                        `json:"multi_org_enabled"`
	Version                 string                      `json:"version,omitempty"`
	MarketplaceCatalogCount int                         `json:"marketplace_catalog_count"`
	AvailableAdapters       []bootstrapAvailableAdapter `json:"available_adapters"`
}

type bootstrapInitialConnectionReq struct {
	AdapterID      string   `json:"adapter_id"`
	Name           string   `json:"name"`
	BillingMode    string   `json:"billing_mode"`
	EndpointURL    string   `json:"endpoint_url"`
	AllowPrivateIP bool     `json:"allow_private_ip"`
	AllowedCIDRs   []string `json:"allowed_cidrs"`
	SecretValue    string   `json:"secret_value"`
	ModelID        string   `json:"model_id"`
	DataRegion     string   `json:"data_region"`
}

type bootstrapCompleteRequest struct {
	BootstrapToken              string                         `json:"bootstrap_token"`
	OwnerEmail                  string                         `json:"owner_email"`
	OwnerPassword               string                         `json:"owner_password"`
	OrgName                     string                         `json:"org_name"`
	ProjectName                 string                         `json:"project_name"`
	MasterKEKBackupAcknowledged bool                           `json:"master_kek_backup_acknowledged"`
	InitialConnection           *bootstrapInitialConnectionReq `json:"initial_connection,omitempty"`
}

type bootstrapCompleteResponse struct {
	OrgID             string                `json:"org_id"`
	ProjectID         string                `json:"project_id"`
	EnvID             string                `json:"env_id"`
	OwnerPrincipalID  string                `json:"owner_principal_id"`
	CSRFToken         string                `json:"csrf_token"`
	ConnectionID      string                `json:"connection_id,omitempty"`
	DeploymentID      string                `json:"deployment_id,omitempty"`
	DefaultRouteID    string                `json:"default_route_id,omitempty"`
	InitialVirtualKey *virtualKeyCreatedDTO `json:"initial_virtual_key,omitempty"`
}

func (s *Server) handleBootstrapStatus(w http.ResponseWriter, r *http.Request) {
	initialized, err := s.bootstrap.IsBootstrapped(r.Context())
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking bootstrap status", true, nil)
		return
	}
	availableAdapters := make([]bootstrapAvailableAdapter, 0)
	if !initialized && s.db != nil {
		loaded, loadErr := s.listBootstrapAvailableAdapters(r.Context())
		if loadErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed listing available adapters", true, nil)
			return
		}
		availableAdapters = loaded
	}
	writeJSON(w, http.StatusOK, bootstrapStatusResponse{
		Initialized:             initialized,
		OfflineMode:             s.offlineMode,
		MultiOrgEnabled:         !s.multiOrgDisabled,
		Version:                 s.version,
		MarketplaceCatalogCount: len(s.marketplace),
		AvailableAdapters:       availableAdapters,
	})
}

func (s *Server) listBootstrapAvailableAdapters(ctx context.Context) ([]bootstrapAvailableAdapter, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(ctx, s.rebind(`
		SELECT pa.id, pa.adapter_slug, ep.canonical_name, COALESCE(ev.execution_tier, 'DECLARATIVE_T1'),
		       pa.supported_dialects_json, pa.allowed_hosts_json, ei.approved_permissions_json
		FROM provider_adapters pa
		JOIN extension_installations ei ON ei.id = pa.installation_id
		JOIN extension_packages ep ON ep.id = ei.package_id
		LEFT JOIN extension_versions ev ON ev.id = ei.active_version_id
		WHERE ei.state IN ('ENABLED_ACTIVE', 'ROLLED_BACK', 'UPDATING_PENDING_RECONSENT')
		  AND ei.active_version_id IS NOT NULL
		ORDER BY pa.adapter_slug ASC, pa.id ASC`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]bootstrapAvailableAdapter, 0)
	for rows.Next() {
		var (
			id, slug, name, execTier string
			dialectsJSON, hostsJSON  string
			permsJSON                string
		)
		if scanErr := rows.Scan(&id, &slug, &name, &execTier, &dialectsJSON, &hostsJSON, &permsJSON); scanErr != nil {
			return nil, scanErr
		}
		var dialects, hosts []string
		_ = json.Unmarshal([]byte(dialectsJSON), &dialects)
		_ = json.Unmarshal([]byte(hostsJSON), &hosts)
		var perms struct {
			AllowPrivateIP bool `json:"allow_private_ip"`
		}
		_ = json.Unmarshal([]byte(permsJSON), &perms)
		out = append(out, bootstrapAvailableAdapter{
			ID:                id,
			AdapterSlug:       slug,
			Name:              name,
			ExecutionTier:     execTier,
			SupportedDialects: dialects,
			AllowedHosts:      hosts,
			AllowPrivateIP:    perms.AllowPrivateIP,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) resolveBootstrapAvailableAdapterID(ctx context.Context, adapterRef string) (string, string, string, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", "", "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOperatorRLSTx(ctx, tx, s.dialect); err != nil {
		return "", "", "", err
	}
	var adapterID, hostsJSON, approvedPermsJSON string
	err = tx.QueryRowContext(ctx, s.rebind(`
		SELECT pa.id, pa.allowed_hosts_json, ei.approved_permissions_json
		FROM provider_adapters pa
		JOIN extension_installations ei ON ei.id = pa.installation_id
		WHERE (pa.id = ? OR pa.adapter_slug = ?)
		  AND ei.state IN ('ENABLED_ACTIVE', 'ROLLED_BACK', 'UPDATING_PENDING_RECONSENT')
		  AND ei.active_version_id IS NOT NULL
		ORDER BY (pa.id = ?) DESC, pa.id ASC
		LIMIT 1`),
		adapterRef, adapterRef, adapterRef,
	).Scan(&adapterID, &hostsJSON, &approvedPermsJSON)
	return adapterID, hostsJSON, approvedPermsJSON, err
}

var errBootstrapInitialConnectionFailed = errors.New("initial_connection provisioning failed")

func (s *Server) handleBootstrapComplete(w http.ResponseWriter, r *http.Request) {
	var req bootstrapCompleteRequest
	if !decodePublicJSON(w, r, &req) {
		return
	}

	// Verify bootstrap completion status, token rate-limits, and Bootstrap Token
	// BEFORE probing initial_connection DNS/SSRF or provider_adapters, without burning the token.
	if err := s.bootstrap.PreflightCompleteRequest(r.Context(), bootstrap.CompleteRequest{
		BootstrapToken:              req.BootstrapToken,
		OwnerEmail:                  req.OwnerEmail,
		OwnerPassword:               req.OwnerPassword,
		OrgName:                     req.OrgName,
		ProjectName:                 req.ProjectName,
		MasterKEKBackupAcknowledged: req.MasterKEKBackupAcknowledged,
	}); err != nil {
		s.writeBootstrapCompleteError(w, r, err)
		return
	}

	var resolvedAdapterID string
	if req.InitialConnection != nil {
		ic := req.InitialConnection
		name := strings.TrimSpace(ic.Name)
		modelID := strings.TrimSpace(ic.ModelID)
		if strings.TrimSpace(ic.AdapterID) == "" || name == "" || modelID == "" ||
			len(name) > 128 || len(modelID) > 128 || strings.ContainsAny(modelID, "\x00\r\n") {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_initial_connection", "invalid_request_error", "initial_connection requires valid adapter_id, name (<=128), billing_mode, endpoint_url, model_id (<=128), and data_region", false, nil)
			return
		}
		if ic.BillingMode != "COMMERCIAL_API" && ic.BillingMode != "SELF_HOSTED_INFRA" {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_billing_mode", "invalid_request_error", "billing_mode must be COMMERCIAL_API or SELF_HOSTED_INFRA", false, nil)
			return
		}
		if !isValidDataRegion(ic.DataRegion) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_data_region", "invalid_request_error", "data_region must be one of EU, US, APAC, ON_PREM", false, nil)
			return
		}
		if ic.SecretValue != "" && s.vault == nil {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "vault_unavailable", "invalid_request_error", "vault is required to store initial_connection.secret_value", false, nil)
			return
		}

		for _, rawCIDR := range ic.AllowedCIDRs {
			pfx, perr := netip.ParsePrefix(strings.TrimSpace(rawCIDR))
			if perr != nil || pfx.Masked().Bits() == 0 {
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_initial_connection", "invalid_request_error", "initial_connection.allowed_cidrs must contain valid non-wildcard CIDR prefixes", false, nil)
				return
			}
		}
		if ic.AllowPrivateIP && len(ic.AllowedCIDRs) == 0 {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_initial_connection", "invalid_request_error", "initial_connection.allowed_cidrs is required when allow_private_ip is true", false, nil)
			return
		}

		// Validate endpoint SSRF rules BEFORE consuming the single-use Bootstrap Token.
		if ssrfErr := validateEndpointSSRF(r.Context(), ic.EndpointURL, ic.AllowPrivateIP, s.hostResolver, s.blockedPorts); ssrfErr != nil {
			code := "ssrf_blocked_private_ip"
			msg := "endpoint_url violates egress SSRF policy"
			if errors.Is(ssrfErr, egress.ErrPortDenied) {
				code = "egress_port_denied"
				msg = "endpoint_url targets a blocked local control-plane port"
			} else if errors.Is(ssrfErr, egress.ErrInvalidPolicy) || errors.Is(ssrfErr, port.ErrInvalidInput) {
				code = "invalid_endpoint_url"
				msg = "valid http or https endpoint_url is required"
			}
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, code, "invalid_request_error", msg, false, nil)
			return
		}

		var (
			hostsJSON, approvedPermsJSON string
			adpErr                       error
		)
		resolvedAdapterID, hostsJSON, approvedPermsJSON, adpErr = s.resolveBootstrapAvailableAdapterID(r.Context(), strings.TrimSpace(ic.AdapterID))
		if errors.Is(adpErr, sql.ErrNoRows) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "unknown_provider_adapter", "invalid_request_error", "initial_connection.adapter_id does not reference an active installed provider adapter", false, nil)
			return
		}
		if adpErr != nil {
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed validating initial_connection adapter", true, nil)
			return
		}
		if permErr := catalog.ValidateEndpointAgainstApprovedPermissions(ic.EndpointURL, ic.AllowPrivateIP, hostsJSON, approvedPermsJSON); permErr != nil {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "egress_policy_denied", "invalid_request_error", permErr.Error(), false, nil)
			return
		}
	}

	var (
		connID     string
		deployID   string
		routeID    string
		createdKey *vkey.CreatedVirtualKey
		commitDEKs []func()
	)
	res, err := s.bootstrap.CompleteWithProvisioner(r.Context(), bootstrap.CompleteRequest{
		BootstrapToken:              req.BootstrapToken,
		OwnerEmail:                  req.OwnerEmail,
		OwnerPassword:               req.OwnerPassword,
		OrgName:                     req.OrgName,
		ProjectName:                 req.ProjectName,
		MasterKEKBackupAcknowledged: req.MasterKEKBackupAcknowledged,
	}, func(ctx context.Context, tx *sql.Tx, res *bootstrap.CompleteResult) error {
		if s.vault != nil {
			cOrg, derr := s.vault.EnsureOrgDEKTx(ctx, tx, res.OrgID)
			if derr != nil {
				return fmt.Errorf("vault org DEK: %w", derr)
			}
			commitDEKs = append(commitDEKs, cOrg)

			cProj, perr := s.vault.EnsureProjectDEKTx(ctx, tx, res.OrgID, res.ProjectID)
			if perr != nil {
				return fmt.Errorf("vault project DEK: %w", perr)
			}
			commitDEKs = append(commitDEKs, cProj)
		}

		if req.InitialConnection != nil {
			var cSec func()
			var provErr error
			connID, deployID, routeID, createdKey, cSec, provErr = s.provisionInitialBootstrapTopologyTx(
				ctx,
				tx,
				res.OrgID,
				res.ProjectID,
				res.EnvID,
				res.OwnerPrincipalID,
				resolvedAdapterID,
				req.InitialConnection,
			)
			if provErr != nil {
				return fmt.Errorf("%w: %v", errBootstrapInitialConnectionFailed, provErr)
			}
			if cSec != nil {
				commitDEKs = append(commitDEKs, cSec)
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errBootstrapInitialConnectionFailed) {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "initial_connection_failed", "invalid_request_error", "initial_connection provisioning failed; bootstrap token was not consumed", false, nil)
			return
		}
		s.writeBootstrapCompleteError(w, r, err)
		return
	}
	for _, fn := range commitDEKs {
		if fn != nil {
			fn()
		}
	}

	resp := bootstrapCompleteResponse{
		OrgID:            res.OrgID,
		ProjectID:        res.ProjectID,
		EnvID:            res.EnvID,
		OwnerPrincipalID: res.OwnerPrincipalID,
		ConnectionID:     connID,
		DeploymentID:     deployID,
		DefaultRouteID:   routeID,
	}
	if createdKey != nil {
		dto := toVirtualKeyCreatedDTO(createdKey)
		resp.InitialVirtualKey = &dto
	}

	clientIP := s.extractClientIP(r)
	sessInfo, cookie, err := s.auth.LoginForOrg(r.Context(), clientIP, res.OrgID, req.OwnerEmail, req.OwnerPassword)
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "bootstrap completed but session creation failed", true, nil)
		return
	}
	resp.CSRFToken = sessInfo.CSRFToken

	if s.snapshots != nil {
		if refErr := s.snapshots.Refresh(r.Context()); refErr != nil {
			w.Header().Set("X-Tanpopo-Snapshot-Sync", "pending")
			s.emitSecurityAudit(r.Context(), &authSessionContext{OrgID: res.OrgID}, "bootstrap.snapshot_sync_pending", map[string]any{
				"error": refErr.Error(),
			})
		}
	}

	http.SetCookie(w, cookie)
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) writeBootstrapCompleteError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, bootstrap.ErrBootstrapAlreadyCompleted):
		writeErrorEnvelope(w, r, http.StatusGone, "bootstrap_already_completed", "conflict_error", "instance bootstrap has already been completed", false, nil)
	case errors.Is(err, bootstrap.ErrInvalidBootstrapToken):
		writeErrorEnvelope(w, r, http.StatusUnauthorized, "invalid_bootstrap_token", "authentication_error", "invalid or unreadable bootstrap token", false, nil)
	case errors.Is(err, bootstrap.ErrBootstrapRateLimited):
		writeErrorEnvelope(w, r, http.StatusTooManyRequests, "auth_rate_limited", "rate_limit_error", "too many invalid bootstrap token attempts", true, nil)
	case errors.Is(err, bootstrap.ErrMasterKEKAckRequired):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "master_kek_ack_required", "invalid_request_error", "master_kek_backup_acknowledged must be true", false, nil)
	case errors.Is(err, port.ErrInvalidInput):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_bootstrap_request", "invalid_request_error", err.Error(), false, nil)
	default:
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "bootstrap transaction failed; retry bootstrap", true, nil)
	}
}

func (s *Server) provisionInitialBootstrapTopologyTx(
	ctx context.Context,
	tx *sql.Tx,
	orgID, projectID, envID, ownerPrincipalID, adapterID string,
	ic *bootstrapInitialConnectionReq,
) (string, string, string, *vkey.CreatedVirtualKey, func(), error) {
	var (
		credIDPtr   *string
		commitCache func()
	)
	if ic.SecretValue != "" {
		if s.vault == nil {
			return "", "", "", nil, nil, fmt.Errorf("vault is required to store initial_connection.secret_value")
		}
		secretBuf := []byte(ic.SecretValue)
		defer clear(secretBuf)
		meta, cFn, err := s.vault.SealSecretTx(ctx, tx, vault.SealSecretParams{
			OrgID:      orgID,
			Name:       strings.TrimSpace(ic.Name) + " API Key",
			SecretKind: vault.SecretKindAPIKey,
			Plaintext:  secretBuf,
		})
		if err != nil {
			return "", "", "", nil, nil, fmt.Errorf("seal initial secret: %w", err)
		}
		credIDPtr = &meta.ID
		commitCache = cFn
	}

	connID, err := idgen.New(idgen.PrefixConnection)
	if err != nil {
		return "", "", "", nil, nil, err
	}
	deployID, err := idgen.New(idgen.PrefixDeployment)
	if err != nil {
		return "", "", "", nil, nil, err
	}
	routeID, err := idgen.New(idgen.PrefixRoute)
	if err != nil {
		return "", "", "", nil, nil, err
	}

	now := s.nowMs()
	cidrsJSON := "[]"
	if len(ic.AllowedCIDRs) > 0 {
		trimmedCIDRs := make([]string, 0, len(ic.AllowedCIDRs))
		for _, c := range ic.AllowedCIDRs {
			trimmedCIDRs = append(trimmedCIDRs, strings.TrimSpace(c))
		}
		rawCIDRs, merr := json.Marshal(trimmedCIDRs)
		if merr != nil {
			return "", "", "", nil, nil, fmt.Errorf("marshal allowed_cidrs: %w", merr)
		}
		cidrsJSON = string(rawCIDRs)
	}
	authMode := "API_KEY"
	if credIDPtr == nil {
		authMode = "NONE"
	}
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return "", "", "", nil, nil, err
	}

	if _, err := tx.ExecContext(ctx, s.rebind(`
		INSERT INTO provider_connections (
			id, org_id, owner_project_id, adapter_id, credential_id, name,
			endpoint_base_url, allow_private_ip, allowed_cidrs_json, data_region,
			billing_mode, auth_mode, state, shared_project_ids_json, config_json,
			version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'ACTIVE', '[]', '{}', 1, ?, ?)`),
		connID, orgID, projectID, adapterID, nullStrPtr(credIDPtr), strings.TrimSpace(ic.Name),
		strings.TrimSpace(ic.EndpointURL), port.BoolVal(s.dialect, ic.AllowPrivateIP), cidrsJSON, ic.DataRegion,
		ic.BillingMode, authMode, now, now,
	); err != nil {
		return "", "", "", nil, nil, err
	}

	if credIDPtr != nil {
		if _, err := tx.ExecContext(ctx, s.rebind(`
			INSERT INTO connection_secret_bindings (
				org_id, connection_id, slot_name, credential_id, inject_mode, created_at_ms
			) VALUES (?, ?, 'api_key', ?, 'HOST_BLIND_INJECT', ?)`),
			orgID, connID, *credIDPtr, now,
		); err != nil {
			return "", "", "", nil, nil, err
		}
	}

	modelSlug := strings.TrimSpace(ic.ModelID)
	var logicalModelID string
	err = tx.QueryRowContext(ctx, s.rebind(`
		SELECT id FROM logical_models
		WHERE canonical_slug = ? AND (org_id = ? OR org_id IS NULL)
		ORDER BY (org_id IS NOT NULL) DESC
		LIMIT 1`),
		modelSlug, orgID,
	).Scan(&logicalModelID)
	if errors.Is(err, sql.ErrNoRows) {
		logicalModelID, err = idgen.New(idgen.PrefixLogicalModel)
		if err != nil {
			return "", "", "", nil, nil, err
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`
			INSERT INTO logical_models (
				id, org_id, canonical_slug, modality_kind, context_window, max_output_tokens,
				base_capabilities_json, version, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, 'CHAT', 128000, 8192, '{"streaming":"VERIFIED"}', 1, ?, ?)`),
			logicalModelID, orgID, modelSlug, now, now,
		); err != nil {
			return "", "", "", nil, nil, err
		}
	} else if err != nil {
		return "", "", "", nil, nil, err
	}

	pricingJSON := `{"input_token_nano_usd":0,"output_token_nano_usd":0}`
	if _, err := tx.ExecContext(ctx, s.rebind(`
		INSERT INTO model_deployments (
			id, org_id, connection_id, logical_model_id, upstream_model_name,
			native_dialect, capability_overrides_json, assurance_level,
			pricing_nano_usd_json, state, cooldown_until_ms,
			connect_timeout_ms, first_byte_timeout_ms, idle_chunk_timeout_ms,
			version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, NULL, '{}', 'DECLARED', ?, 'ACTIVE_HEALTHY', NULL, 5000, 30000, 15000, 1, ?, ?)`),
		deployID, orgID, connID, logicalModelID, modelSlug, pricingJSON, now, now,
	); err != nil {
		return "", "", "", nil, nil, err
	}

	if _, err := tx.ExecContext(ctx, s.rebind(`
		INSERT INTO route_policies (
			id, org_id, project_id, env_id, route_slug, strategy,
			max_failover_hops, required_region, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, 'default', 'PRIORITY_FAILOVER', 3, ?, 1, ?, ?)`),
		routeID, orgID, projectID, envID, ic.DataRegion, now, now,
	); err != nil {
		return "", "", "", nil, nil, err
	}

	if _, err := tx.ExecContext(ctx, s.rebind(`
		INSERT INTO route_targets (
			org_id, route_id, deployment_id, priority_order, weight
		) VALUES (?, ?, ?, 1, 100)`),
		orgID, routeID, deployID,
	); err != nil {
		return "", "", "", nil, nil, err
	}

	if _, err := s.appendChangelogTx(ctx, tx, orgID, "route_policy", routeID, port.MutationUpsert, false, now); err != nil {
		return "", "", "", nil, nil, err
	}

	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return "", "", "", nil, nil, err
	}
	metaJSON, _ := json.Marshal(map[string]any{
		"connection_id": connID,
		"deployment_id": deployID,
		"route_id":      routeID,
	})
	if err := s.txAudit.AppendTx(ctx, tx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  now,
		OrgID:        &orgID,
		ActorKind:    "PRINCIPAL",
		ActorID:      ownerPrincipalID,
		EntryPoint:   port.AuditEntryPointAdminAPI,
		EventType:    "bootstrap.initial_topology_provisioned",
		TargetType:   "provider_connection",
		TargetID:     connID,
		RequestID:    ptrOrNil(requestIDFromContext(ctx)),
		MetadataJSON: string(metaJSON),
	}); err != nil {
		return "", "", "", nil, nil, err
	}

	createdKey, err := s.vkeys.CreateTx(ctx, tx, vkey.CreateParams{
		OrgID:            orgID,
		ProjectID:        projectID,
		EnvID:            envID,
		OwnerPrincipalID: &ownerPrincipalID,
		Name:             "bootstrap-default-key",
		AllowedPlanes:    "PROVIDER",
		ActorID:          ownerPrincipalID,
	})
	if err != nil {
		return "", "", "", nil, nil, err
	}
	return connID, deployID, routeID, createdKey, commitCache, nil
}

func isValidDataRegion(r string) bool {
	switch r {
	case "EU", "US", "APAC", "ON_PREM":
		return true
	default:
		return false
	}
}

func extractClientIP(r *http.Request) string {
	raw := strings.TrimSpace(r.RemoteAddr)
	if raw == "" {
		return "unknown"
	}
	if host, _, err := net.SplitHostPort(raw); err == nil && host != "" {
		raw = host
	}
	if addr, err := netip.ParseAddr(strings.Trim(raw, "[]")); err == nil {
		return addr.Unmap().String()
	}
	return raw
}

func (s *Server) extractClientIP(r *http.Request) string {
	remote := extractClientIP(r)
	if s == nil || !s.isTrustedProxy(r.RemoteAddr) {
		return remote
	}
	// Walk X-Forwarded-For right-to-left and stop at the first hop outside trustedProxyCIDRs.
	var hops []string
	for _, hdr := range r.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(hdr, ",") {
			if ip := strings.TrimSpace(part); ip != "" {
				hops = append(hops, ip)
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if addr, err := netip.ParseAddr(strings.Trim(hops[i], "[]")); err == nil {
			norm := addr.Unmap().String()
			if !s.isTrustedProxy(norm) {
				return norm
			}
		}
	}
	if xReal := strings.TrimSpace(r.Header.Get("X-Real-IP")); xReal != "" {
		if addr, err := netip.ParseAddr(strings.Trim(xReal, "[]")); err == nil {
			norm := addr.Unmap().String()
			if !s.isTrustedProxy(norm) {
				return norm
			}
		}
	}
	return remote
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullStrPtr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}
