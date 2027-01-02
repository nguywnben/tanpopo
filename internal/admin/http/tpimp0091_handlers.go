// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

// TP-IMP-0091 (PAND-129) handler adapters (Tech Lead ruling
// 01a2c432-365b-77b7-8a3c-f2ea7bffddba items 1+3): thin transport
// adapters over the owned notification core. All verification
// semantics live in internal/notification (hitl.go); the approval
// decision reuses the MCP approval store's transactional path —
// no parallel approval state is introduced.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/iam/vkey"
	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
	"github.com/nguywnben/tanpopo/internal/ingress/mcp/approval"
	"github.com/nguywnben/tanpopo/internal/notification"
	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// handleInteractiveChatOpsCallback consumes tenant-namespaced,
// signature-verified ChatOps HITL callbacks (FEAT-115). Public per
// target security: []; authority comes from the vendor signature,
// the OIDC-linked principal, and the binding digest — never from
// chat display identity.
func (s *Server) handleInteractiveChatOpsCallback(w http.ResponseWriter, r *http.Request) {
	provider := notification.ChatOpsProvider(r.PathValue("provider"))
	if !provider.ValidHITL() {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unsupported callback provider", false, nil)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, notification.CallbackMaxBodyBytes+1))
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "failed reading callback body", false, nil)
		return
	}
	signature := firstHeader(r, "X-Webhook-Signature", "X-Slack-Signature", "X-Signature-Ed25519", "Authorization")
	timestamp := firstHeader(r, "X-Webhook-Timestamp", "X-Slack-Request-Timestamp", "X-Signature-Timestamp")
	req := notification.CallbackRequest{
		Provider:      provider,
		OrgSlug:       r.PathValue("orgSlug"),
		Signature:     signature,
		Timestamp:     timestamp,
		Authorization: r.Header.Get("Authorization"),
		Body:          body,
	}
	if req.Authorization == "" {
		req.Authorization = signature
	}
	outcome, err := notification.ProcessCallback(r.Context(), s.chatOpsDeps(r), req)
	if err != nil {
		if aerr := s.auditChatOpsDenial(r, req, err); aerr != nil {
			mcpInternal(w, r, "failed audit-logging chatops denial")
			return
		}
		code, errType := hitlErrorCode(err)
		writeErrorEnvelope(w, r, notification.CallbackHTTPStatus(err), code, errType, "chatops callback denied", false, nil)
		return
	}
	if len(outcome.CardUpdate) > 0 && outcome.ResponseURL != "" {
		postSlackCardUpdate(r.Context(), outcome.ResponseURL, outcome.CardUpdate)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":              "processed",
		"approval_request_id": outcome.ApprovalRequestID,
		"decision":            outcome.Decision,
	})
}

func firstHeader(r *http.Request, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(r.Header.Get(name)); v != "" {
			return v
		}
	}
	return ""
}

func hitlErrorCode(err error) (string, string) {
	switch {
	case errors.Is(err, notification.ErrCallbackTooLarge):
		return "chatops_payload_too_large", "invalid_request_error"
	case errors.Is(err, notification.ErrCallbackNotConfigured):
		return "chatops_not_configured", "upstream_error"
	case errors.Is(err, notification.ErrCallbackOrgNotFound), errors.Is(err, notification.ErrHITLNotFound):
		return "resource_not_found", "not_found_error"
	case errors.Is(err, notification.ErrHITLStale):
		return "approval_already_decided_or_expired", "conflict_error"
	case errors.Is(err, notification.ErrCallbackBadSignature):
		return "chatops_signature_failed", "permission_error"
	case errors.Is(err, notification.ErrCallbackStaleTimestamp):
		return "chatops_replay_rejected", "permission_error"
	case errors.Is(err, notification.ErrCallbackUnlinked):
		return "chatops_identity_unlinked", "permission_error"
	case errors.Is(err, notification.ErrHITLBindingMismatch):
		return "chatops_binding_mismatch", "permission_error"
	case errors.Is(err, notification.ErrHITLSelfApproval):
		return "chatops_self_approval_forbidden", "permission_error"
	case errors.Is(err, notification.ErrHITLForbidden):
		return "chatops_approval_forbidden", "permission_error"
	case errors.Is(err, notification.ErrCallbackInvalid):
		return "invalid_request", "invalid_request_error"
	default:
		return "internal_error", "upstream_error"
	}
}

// chatOpsDeps assembles the callback collaborators. Provider
// secrets resolve from deployment environment because vault unseal
// capability minting is broker-exclusive (TP-IMP-0008 AST floor).
// PAND-179 D-C provisioning: Slack signing secret and Discord
// Ed25519 public key from TANPOPO_CHATOPS_* env; Teams JWS via the
// JWKS verifier below. Empty configuration fails closed (503 +
// denial audit), never skips.
//
// Operator provisioning (D-C):
//   - TANPOPO_CHATOPS_SLACK_SIGNING_SECRET (Slack app signing secret)
//   - TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX (Discord application
//     public key, 64-char hex / 32 bytes)
//   - TANPOPO_CHATOPS_TEAMS_APP_ID (Bot Framework audience; required
//     to enable Teams verification)
//   - TANPOPO_CHATOPS_TEAMS_TENANT_ID (optional; enables the
//     tenant v2.0 issuer alongside the Bot Framework issuer)
//   - TANPOPO_CHATOPS_TEAMS_JWKS_URI (optional https override;
//     defaults to login.microsoftonline.com discovery keys)
func (s *Server) chatOpsDeps(r *http.Request) notification.CallbackDeps {
	return notification.CallbackDeps{
		Now: func() time.Time { return time.UnixMilli(s.nowMs()).UTC() },
		SlackSecretFunc: func(ctx context.Context) ([]byte, func(), error) {
			secret := strings.TrimSpace(os.Getenv("TANPOPO_CHATOPS_SLACK_SIGNING_SECRET"))
			if secret == "" {
				return nil, nil, errors.New("slack signing secret not configured")
			}
			return []byte(secret), func() {}, nil
		},
		DiscordKeyFunc: func(ctx context.Context) (ed25519.PublicKey, error) {
			hexKey := strings.TrimSpace(os.Getenv("TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX"))
			if hexKey == "" {
				return nil, errors.New("discord public key not configured")
			}
			raw, err := hex.DecodeString(hexKey)
			if err != nil || len(raw) != ed25519.PublicKeySize {
				return nil, errors.New("discord public key malformed")
			}
			return ed25519.PublicKey(raw), nil
		},
		// Teams JWS verification: production JWKS verifier built
		// from TANPOPO_CHATOPS_TEAMS_* env (PAND-179 D-C); unwired
		// (no app id) stays nil and fails closed.
		TeamsVerifier: s.teamsVerifierConn(),
		LinkResolver:  chatPrincipalResolver{s: s},
		Port:          &chatOpsHITLAdapter{s: s, r: r},
		OrgResolver:   s.resolveChatOpsOrg,
	}
}

// teamsVerifierConn lazily builds the production Teams JWKS
// verifier once from deployment env. Misconfiguration (bad JWKS
// URI) leaves the verifier nil — fail-closed, never a skip.
func (s *Server) teamsVerifierConn() notification.TeamsTokenVerifier {
	s.teamsVerifierOnce.Do(func() {
		verifier, err := notification.TeamsVerifierFromEnv(os.Getenv)
		if err == nil {
			s.teamsVerifier = verifier
		}
	})
	return s.teamsVerifier
}

func (s *Server) resolveChatOpsOrg(ctx context.Context, orgSlug string) (string, error) {
	if s.fedRegistry != nil {
		if orgID, err := s.fedRegistry.ResolveOrgBySlug(ctx, orgSlug); err == nil && orgID != "" {
			return orgID, nil
		}
	}
	var orgID string
	err := s.withOrgReadTx(ctx, "", func(q adminDBQuerier) error {
		return q.QueryRowContext(ctx, s.rebind(
			`SELECT id FROM organizations WHERE slug = ? AND status = 'ACTIVE' LIMIT 1`), orgSlug).Scan(&orgID)
	})
	if err != nil {
		return "", err
	}
	return orgID, nil
}

// auditChatOpsDenial records a transport-stage denial
// (AC-115-02). The actor is the fixed unverified label — never
// attacker-controlled body content (SA finding 5); the claimed
// external ID travels in metadata marked unverified. Audit-write
// failures surface as errors (handler fails closed with 500).
// Decide-stage denials additionally carry mcp.* audit rows from
// the adapter transaction. Unknown-org denials have no org chain
// to append to and return nil.
func (s *Server) auditChatOpsDenial(r *http.Request, req notification.CallbackRequest, cause error) error {
	orgID, err := s.resolveChatOpsOrg(r.Context(), req.OrgSlug)
	if err != nil || orgID == "" || s.db == nil {
		return nil
	}
	action, _ := notification.ParseCallbackAction(req.Provider, req.Body)
	targetID := action.ApprovalRequestID
	if targetID == "" {
		targetID = "unknown"
	}
	code, _ := hitlErrorCode(cause)
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return fmt.Errorf("begin callback denial audit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(r.Context(), tx, s.dialect, orgID); err != nil {
		return err
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, "chatops-unverified", "chatops.callback_denied", "approval_request", targetID, map[string]any{
		"provider":          string(req.Provider),
		"reason":            code,
		"unverified_actor":  action.ExternalActorID,
		"unverified_source": "callback_body_unverified",
	}); err != nil {
		return fmt.Errorf("append callback denial audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit callback denial audit: %w", err)
	}
	return nil
}

// postSlackCardUpdate best-effort POSTs the decided card to Slack's
// response_url (https://hooks.slack.com only, SSRF-guarded). The
// decision is already committed; update failures never fail the
// callback (duplicate-click protection comes from the store CAS).
func postSlackCardUpdate(ctx context.Context, responseURL string, payload []byte) {
	parsed, err := url.Parse(responseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() != "hooks.slack.com" {
		return
	}
	client, err := guardedSlackClient()
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, responseURL, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
}

// chatPrincipalResolver maps verified chat identities to Tanpopo
// principals by operator-seeded external identity columns
// (scim_external_id) or exact email_or_sub (Teams UPNs are
// email-shaped). Chat account-link enrollment storage is the D-C
// tracked residual; unresolved identities fail closed unlinked.
type chatPrincipalResolver struct{ s *Server }

func (res chatPrincipalResolver) ResolveChatPrincipal(ctx context.Context, orgID string, provider notification.ChatOpsProvider, externalID string) (string, error) {
	if strings.TrimSpace(externalID) == "" {
		return "", nil
	}
	// SA finding 4 remediation: provider-scoped matching only —
	// Teams UPNs are email-shaped (email_or_sub), Slack/Discord
	// IDs are opaque and match the provider-namespaced seeded
	// scim_external_id ("<provider>:<id>"). Anything other than
	// exactly one ACTIVE match fails closed as unlinked.
	var matchColumn, matchValue string
	switch provider {
	case notification.ChatOpsTeams:
		matchColumn, matchValue = "email_or_sub", externalID
	case notification.ChatOpsSlack, notification.ChatOpsDiscord:
		matchColumn, matchValue = "scim_external_id", string(provider)+":"+externalID
	default:
		return "", nil
	}
	var principalID string
	var matches int
	err := res.s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		where := "org_id = ? AND status = 'ACTIVE' AND " + matchColumn + " = ?"
		if err := q.QueryRowContext(ctx, res.s.rebind(`SELECT COUNT(*) FROM principals WHERE `+where),
			orgID, matchValue).Scan(&matches); err != nil {
			return err
		}
		if matches != 1 {
			return nil
		}
		return q.QueryRowContext(ctx, res.s.rebind(`SELECT id FROM principals WHERE `+where),
			orgID, matchValue).Scan(&principalID)
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("resolve chat principal: %w", err)
	}
	if matches != 1 {
		return "", nil
	}
	return principalID, nil
}

// chatOpsHITLAdapter applies callback decisions through the same
// transactional path as handleDecideApproval (lock, broad
// four-eyes, binding CAS, audit) — no parallel approval state.
type chatOpsHITLAdapter struct {
	s *Server
	r *http.Request
}

func (a *chatOpsHITLAdapter) LookupBinding(ctx context.Context, orgID, approvalID string) (notification.HITLBinding, error) {
	var binding notification.HITLBinding
	err := a.s.withOrgReadTx(ctx, orgID, func(q adminDBQuerier) error {
		row := q.QueryRowContext(ctx, a.s.rebind(approvalSelectQuery(a.s.dialect)+" AND a.id=?"),
			a.s.nowMs(), "", "", "", "", "", orgID, approvalID)
		res, err := readApproval(row)
		if err != nil {
			return err
		}
		binding = notification.HITLBinding{
			ProposerPrincipalID: res.RequestedBy,
			ParamsHash:          res.Hash,
			Version:             res.Version,
			ExpiresAtMs:         res.expiresMs,
			State:               string(res.State),
			ProjectID:           res.ProjectID,
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notification.HITLBinding{}, notification.ErrHITLNotFound
		}
		return notification.HITLBinding{}, fmt.Errorf("lookup approval binding: %w", err)
	}
	return binding, nil
}

func (a *chatOpsHITLAdapter) DecideBinding(ctx context.Context, in notification.HITLDecision) error {
	s := a.s
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin approval decision: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, in.OrgID); err != nil {
		return err
	}
	locked, err := tx.ExecContext(ctx, s.rebind(`UPDATE virtual_keys SET id=id
		WHERE org_id=? AND id=(SELECT requester_virtual_key_id FROM approval_requests WHERE org_id=? AND id=?)`),
		in.OrgID, in.OrgID, in.ApprovalID)
	if err != nil {
		return fmt.Errorf("lock approval requester key: %w", err)
	}
	if n, err := locked.RowsAffected(); err != nil || n != 1 {
		return notification.ErrHITLNotFound
	}
	args := []any{s.nowMs(), in.ActorPrincipalID, in.ActorPrincipalID, in.ActorPrincipalID, in.ActorPrincipalID, in.ActorPrincipalID, in.OrgID, in.ApprovalID}
	res, err := readApproval(tx.QueryRowContext(ctx, s.rebind(approvalSelectQuery(s.dialect)+" AND a.id=?"), args...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notification.ErrHITLNotFound
		}
		return fmt.Errorf("load approval: %w", err)
	}
	if res.Version != in.Version {
		return notification.ErrHITLStale
	}
	if res.State != approval.StatePending || res.expiresMs <= s.nowMs() {
		return notification.ErrHITLStale
	}
	// Broad four-eyes (requester, credential principal, key
	// owner/recipients) mirrors handleDecideApproval exactly.
	if res.selfRequested {
		_ = s.appendMCPAuditTx(a.r, tx, in.OrgID, in.ActorPrincipalID, "mcp.self_approval_blocked", "approval_request", res.ID, nil)
		_ = tx.Commit()
		return notification.ErrHITLSelfApproval
	}
	if res.Hash != in.ExpectedHash {
		_ = s.appendMCPAuditTx(a.r, tx, in.OrgID, in.ActorPrincipalID, "mcp.approval_binding_mismatch", "approval_request", res.ID, nil)
		_ = tx.Commit()
		return notification.ErrHITLBindingMismatch
	}
	allowed, err := s.hasChatOpsDecideRole(ctx, tx, in.OrgID, res.ProjectID, in.ActorPrincipalID)
	if err != nil {
		return err
	}
	if !allowed {
		return notification.ErrHITLForbidden
	}
	next := approval.StateApproved
	if in.Decision != "APPROVE" {
		next = approval.StateRejected
	}
	now := s.nowMs()
	update, err := tx.ExecContext(ctx, s.rebind(`UPDATE approval_requests SET state=?,version=version+1,decided_by_principal_id=?,decided_at_ms=?,decision_reason=?
		WHERE org_id=? AND id=? AND version=? AND state='PENDING' AND params_jcs_sha256=? AND expires_at_ms>?`),
		string(next), in.ActorPrincipalID, now, in.Reason, in.OrgID, res.ID, in.Version, in.ExpectedHash, now)
	if err != nil {
		return fmt.Errorf("record approval decision: %w", err)
	}
	if n, err := update.RowsAffected(); err != nil || n != 1 {
		return notification.ErrHITLStale
	}
	if err := s.appendMCPAuditTx(a.r, tx, in.OrgID, in.ActorPrincipalID, "mcp.approval_decided", "approval_request", res.ID, map[string]any{
		"decision": in.Decision, "approval_binding_hash": res.Hash, "source": "chatops",
	}); err != nil {
		return fmt.Errorf("audit approval decision: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit approval decision: %w", err)
	}
	return nil
}

// hasChatOpsDecideRole mirrors the reviewer-binding filter in
// handleDecideApproval: SECURITY_REVIEWER, ORG_OWNER, or TEAM_ADMIN
// bound at org or the approval's project scope.
func (s *Server) hasChatOpsDecideRole(ctx context.Context, tx *sql.Tx, orgID, projectID, principalID string) (bool, error) {
	var count int
	err := tx.QueryRowContext(ctx, s.rebind(
		`SELECT COUNT(*) FROM role_bindings
		 WHERE org_id = ? AND principal_id = ?
		   AND role_name IN ('SECURITY_REVIEWER', 'ORG_OWNER', 'TEAM_ADMIN')
		   AND ((scope_type = 'ORG' AND scope_id = ?) OR (scope_type = 'PROJECT' AND scope_id = ?))`),
		orgID, principalID, orgID, projectID).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check approval decider role: %w", err)
	}
	return count > 0, nil
}

// guardedSlackClient builds the SSRF-guarded hooks.slack.com
// client for in-place card updates.
func guardedSlackClient() (*http.Client, error) {
	return egress.NewGuardedHTTPClient(egress.ClientConfig{
		Policy: egress.Policy{
			AllowedHosts: []string{"hooks.slack.com:443"},
			AllowedPorts: []int{443},
			RequireTLS:   true,
		},
		Timeout:                  5 * time.Second,
		MaxRedirects:             -1,
		DenyCrossOriginRedirects: true,
	})
}

// ideKeyPolicy is the strict org self-service IDE key policy seeded
// out-of-band in organizations.retention_config_json under
// "ide_key_policy" (D-0091-A as amended by ruling 01a2c432: no
// writer endpoint in this slice; unknown/malformed fails closed).
type ideKeyPolicy struct {
	Enabled                *bool    `json:"enabled"`
	MaxBudgetCeilingMicros *int64   `json:"max_budget_ceiling_micros"`
	MaxTTLDays             *int     `json:"max_ttl_days"`
	AllowedModels          []string `json:"allowed_models"`
}

type ideKeyCreateRequest struct {
	ProjectID           string   `json:"project_id"`
	EnvID               string   `json:"env_id"`
	Name                string   `json:"name"`
	AgentProfile        string   `json:"agent_profile"`
	BudgetCeilingMicros *int64   `json:"budget_ceiling_micros"`
	AllowedModels       []string `json:"allowed_models"`
	ExpiresAt           *string  `json:"expires_at"`
	PrincipalID         *string  `json:"principal_id"`
}

var errIdeKeyPolicy = errors.New("ide_key_policy_invalid")

func parseIdeKeyPolicy(retentionJSON string) (ideKeyPolicy, error) {
	var policy ideKeyPolicy
	if strings.TrimSpace(retentionJSON) == "" {
		return policy, nil
	}
	var outer map[string]json.RawMessage
	if err := json.Unmarshal([]byte(retentionJSON), &outer); err != nil {
		return policy, fmt.Errorf("%w: retention config malformed", errIdeKeyPolicy)
	}
	raw, ok := outer["ide_key_policy"]
	if !ok {
		return policy, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil {
		return policy, fmt.Errorf("%w: ide_key_policy malformed", errIdeKeyPolicy)
	}
	if policy.MaxTTLDays != nil && (*policy.MaxTTLDays < 1 || *policy.MaxTTLDays > 30) {
		return policy, fmt.Errorf("%w: max_ttl_days out of range", errIdeKeyPolicy)
	}
	if policy.MaxBudgetCeilingMicros != nil && *policy.MaxBudgetCeilingMicros <= 0 {
		return policy, fmt.Errorf("%w: max_budget_ceiling_micros must be positive", errIdeKeyPolicy)
	}
	return policy, nil
}

// handleIssueSelfServiceIdeVirtualKey mints a principal-bound IDE
// virtual key (FEAT-118, LC-04). Self-only: the owner is always the
// authenticated principal; org policy and parent USER/PROJECT
// budget ceilings intersect monotonically (BRULE-029, AC-118-03).
//
// PAND-179 SA-7: when the caller supplies Idempotency-Key, retries
// with the same key and payload never mint a second key. Concurrent
// retries singleflight onto one mint (ideIdemFlights); sequential
// retries replay the durable registration row written to
// idempotency_records after the mint commits (virtual_key_id is the
// minted key, so the FK holds without a schema change). Replays
// return 201 with the summary DTO and NO secret_key — the secret is
// strictly once and is never cached at rest. Payload mismatch on a
// registered key fails closed 422. Cross-node concurrent duplicates
// (both nodes miss the lookup before either registers) remain a
// documented residual bounded by the parent ceilings.
func (s *Server) handleIssueSelfServiceIdeVirtualKey(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	idemKey, hasKey, keyOK := parseIdeIdempotencyKey(w, r)
	if !keyOK {
		return
	}
	var capture *ideKeyBodyCapture
	if hasKey {
		capture = &ideKeyBodyCapture{rc: r.Body}
		r.Body = capture
	}
	var req ideKeyCreateRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if req.PrincipalID != nil && *req.PrincipalID != sc.Actor.PrincipalID {
		writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_principal_mismatch", "permission_error", "ide keys are self-service only", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(req.ProjectID)
	envID := strings.TrimSpace(req.EnvID)
	if projectID == "" || len(projectID) > 40 || envID == "" || len(envID) > 40 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "project_id and env_id are required", false, nil)
		return
	}
	if req.BudgetCeilingMicros != nil && *req.BudgetCeilingMicros < 0 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "budget_ceiling_micros must be >= 0", false, nil)
		return
	}
	var profile notification.AgentProfile
	hasProfile := false
	if strings.TrimSpace(req.AgentProfile) != "" {
		found, valid := notification.AgentProfileByID(strings.TrimSpace(req.AgentProfile))
		if !valid {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "unknown agent_profile", false, nil)
			return
		}
		profile, hasProfile = found, true
	}
	if !hasKey {
		_ = s.mintIdeKey(w, r, sc, req, orgID, projectID, envID, profile, hasProfile, false)
		return
	}
	digest := idempotency.ComputePayloadSHA256(http.MethodPost, "/admin/v1/users/me/ide-keys", capture.buf.Bytes())
	// Authorization precedes replay as well as mint (SA low
	// remediation): a principal who lost vkey:create cannot replay
	// or probe registrations either.
	if !s.authorize(w, r, sc, rbac.ActionVKeyCreate, rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) {
		return
	}
	if s.replayRegisteredIdeKey(w, r, sc, orgID, projectID, idemKey, digest) {
		return
	}
	scope := ideIdemScope(orgID, sc.Actor.PrincipalID, projectID, idemKey)
	flight, leader, mismatch := s.ideIdemBegin(scope, digest)
	if mismatch {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "payload_mismatch", "invalid_request_error", "Idempotency-Key was reused with a modified request payload.", false, nil)
		return
	}
	if !leader {
		select {
		case <-flight.done:
		case <-r.Context().Done():
			return
		}
		if flight.status == http.StatusCreated {
			if flight.keyID != "" {
				s.writeIdeKeyReplay(w, r, orgID, flight.keyID)
				return
			}
			// Hardened invariant (SA low remediation): a 201 flight
			// without a minted key ID must never copy the recorded
			// body (it may carry secret_key). Fall back to the
			// durable replay; failing that, fail closed 409.
			if s.replayRegisteredIdeKey(w, r, sc, orgID, projectID, idemKey, digest) {
				return
			}
			writeErrorEnvelope(w, r, http.StatusConflict, "idempotency_in_flight", "conflict_error", "idempotent request already completed; retry with the same Idempotency-Key", true, nil)
			return
		}
		copyRecordedResponse(w, flight.status, flight.header, flight.body)
		return
	}
	rec := &ideIdemRecorder{header: http.Header{}}
	keyID := s.mintIdeKey(rec, r, sc, req, orgID, projectID, envID, profile, hasProfile, true)
	status := rec.status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	if status == http.StatusCreated && keyID != "" {
		s.registerIdeKeyIdempotency(r.Context(), orgID, projectID, keyID, idemKey, digest)
	}
	s.ideIdemFinish(scope, flight, status, keyID, rec)
	copyRecordedResponse(w, status, rec.header, rec.body.Bytes())
}

// mintIdeKey runs authorization, org policy/ceiling intersection,
// mint, and budget-ledger provisioning (formerly the tail of
// handleIssueSelfServiceIdeVirtualKey). It returns the minted key ID
// ("" on any failure response) for SA-7 idempotency registration.
func (s *Server) mintIdeKey(w http.ResponseWriter, r *http.Request, sc *authSessionContext, req ideKeyCreateRequest, orgID, projectID, envID string, profile notification.AgentProfile, hasProfile, alreadyAuthorized bool) (mintedKeyID string) {
	if !alreadyAuthorized && !s.authorize(w, r, sc, rbac.ActionVKeyCreate, rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) {
		return ""
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
		return
	}
	var policy ideKeyPolicy
	var parentCeiling int64
	var ownerInOrg int
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		var retention string
		if err := q.QueryRowContext(r.Context(), s.rebind(
			`SELECT retention_config_json FROM organizations WHERE id = ?`), orgID).Scan(&retention); err != nil {
			return err
		}
		parsed, perr := parseIdeKeyPolicy(retention)
		if perr != nil {
			return perr
		}
		policy = parsed
		rows, qerr := q.QueryContext(r.Context(), s.rebind(
			`SELECT hard_limit_micros FROM budget_ledgers
			 WHERE org_id = ? AND hard_limit_micros > 0
			   AND ((scope_type = 'PRINCIPAL' AND scope_id = ?) OR (scope_type = 'PROJECT' AND scope_id = ?))`),
			orgID, sc.Actor.PrincipalID, projectID)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var limit int64
			if serr := rows.Scan(&limit); serr != nil {
				return serr
			}
			if parentCeiling == 0 || limit < parentCeiling {
				parentCeiling = limit
			}
		}
		if rerr := rows.Err(); rerr != nil {
			return rerr
		}
		return q.QueryRowContext(r.Context(), s.rebind(
			`SELECT 1 FROM principals WHERE id = ? AND org_id = ?`), sc.Actor.PrincipalID, orgID).Scan(&ownerInOrg)
	})
	if err != nil {
		if errors.Is(err, errIdeKeyPolicy) {
			writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_policy_invalid", "permission_error", "organization ide_key_policy is malformed", false, nil)
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_policy_denied", "permission_error", "caller principal is not in the organization", false, nil)
			return
		}
		mcpInternal(w, r, "failed loading ide key policy")
		return
	}
	if policy.Enabled == nil || !*policy.Enabled {
		writeErrorEnvelope(w, r, http.StatusForbidden, "ide_keys_disabled", "permission_error", "self-service ide keys are disabled for this organization", false, nil)
		return
	}
	if parentCeiling <= 0 {
		// Unavailable parent ceiling fails closed (ruling D-A).
		writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_ceiling_exceeded", "permission_error", "no parent budget ceiling available", false, nil)
		return
	}
	capMicros := parentCeiling
	if policy.MaxBudgetCeilingMicros != nil && *policy.MaxBudgetCeilingMicros < capMicros {
		capMicros = *policy.MaxBudgetCeilingMicros
	}
	effectiveBudget := capMicros
	if req.BudgetCeilingMicros != nil && *req.BudgetCeilingMicros > 0 {
		if *req.BudgetCeilingMicros > capMicros {
			writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_ceiling_exceeded", "permission_error", "requested budget exceeds parent ceiling", false, nil)
			return
		}
		effectiveBudget = *req.BudgetCeilingMicros
	}
	effectiveModels := req.AllowedModels
	if len(policy.AllowedModels) > 0 {
		allowed := map[string]bool{}
		for _, m := range policy.AllowedModels {
			allowed[m] = true
		}
		for _, m := range req.AllowedModels {
			if !allowed[m] {
				writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_ceiling_exceeded", "permission_error", "requested model outside ide_key_policy allowed_models", false, nil)
				return
			}
		}
		// SA finding 1 remediation: an empty request under a
		// restrictive policy inherits the policy list — never mint
		// an unconstrained ("*") key by omission.
		if len(effectiveModels) == 0 {
			effectiveModels = policy.AllowedModels
		}
	}
	maxDays := 30
	if policy.MaxTTLDays != nil {
		maxDays = *policy.MaxTTLDays
	}
	nowMs := s.nowMs()
	expMs := nowMs + int64(maxDays)*24*3600*1000
	if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
		parsed, perr := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt))
		if perr != nil {
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "expires_at must be valid RFC3339 timestamp", false, nil)
			return
		}
		expMs = parsed.UTC().UnixMilli()
		if expMs <= nowMs {
			writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "invalid_request", "invalid_request_error", "expires_at must be in the future", false, nil)
			return
		}
		if expMs-nowMs > int64(maxDays)*24*3600*1000 {
			writeErrorEnvelope(w, r, http.StatusForbidden, "ide_key_ceiling_exceeded", "permission_error", "requested TTL exceeds ide_key_policy max_ttl_days", false, nil)
			return
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		if hasProfile {
			name = "ide-" + profile.ID
		} else {
			name = "ide-key"
		}
	}
	if len(name) > 128 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "name must be <= 128 chars", false, nil)
		return
	}
	planList := []string{"PROVIDER"}
	if hasProfile && profile.MCPSupported {
		planList = append(planList, "MCP")
	}
	planesCSV, perr := normalizePlanesListToCSV(planList)
	if perr != nil {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "allowed_planes_required", "invalid_request_error", perr.Error(), false, nil)
		return
	}
	if effectiveBudget > 0 && s.ledgers == nil {
		// Fail closed (CR remediation): never mint an unbounded key
		// because the budget ledger service is unwired.
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "budget ledger service unavailable", true, nil)
		return
	}
	var ownerPtr *string
	if ownerInOrg == 1 {
		owner := sc.Actor.PrincipalID
		ownerPtr = &owner
	}
	created, err := s.vkeys.Create(r.Context(), vkey.CreateParams{
		OrgID:            orgID,
		ProjectID:        projectID,
		EnvID:            envID,
		OwnerPrincipalID: ownerPtr,
		Name:             name,
		AllowedPlanes:    planesCSV,
		AllowedModels:    effectiveModels,
		ExpiresAtMs:      &expMs,
		ActorID:          sc.Actor.PrincipalID,
	})
	snapshotSyncPending := false
	if err != nil {
		if errors.Is(err, vkey.ErrSnapshotSyncFailed) && created != nil {
			snapshotSyncPending = true
		} else {
			switch {
			case errors.Is(err, port.ErrNotFound):
				writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "environment or project not found", false, nil)
			case errors.Is(err, vkey.ErrAllowedPlanesRequired):
				writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "allowed_planes_required", "invalid_request_error", "allowed_planes must explicitly select at least one plane (PROVIDER, MCP, A2A)", false, nil)
			case errors.Is(err, port.ErrInvalidInput):
				writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", err.Error(), false, nil)
			default:
				writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed creating virtual key", true, nil)
			}
			return
		}
	}
	if s.ledgers != nil && effectiveBudget > 0 {
		nowTime := time.UnixMilli(s.nowMs()).UTC()
		monthStart := time.Date(nowTime.Year(), nowTime.Month(), 1, 0, 0, 0, 0, time.UTC)
		monthEnd := monthStart.AddDate(0, 1, 0)
		if _, lerr := s.ledgers.UpsertLedger(r.Context(), ledger.UpsertLedgerParams{
			OrgID:           orgID,
			ScopeType:       ledger.ScopeVirtualKey,
			ScopeID:         created.Summary.ID,
			PeriodKind:      ledger.PeriodMonthly,
			PeriodStartMs:   monthStart.UnixMilli(),
			PeriodEndMs:     monthEnd.UnixMilli(),
			HardLimitMicros: effectiveBudget,
		}); lerr != nil {
			_, _ = s.vkeys.RevokeWithReceipt(r.Context(), vkey.RevokeParams{
				OrgID:           orgID,
				KeyID:           created.Summary.ID,
				ExpectedVersion: created.Summary.Version,
				Mode:            vkey.RevokeModeStandard,
				Reason:          "rollback orphaned ide key after budget ledger creation failure",
				ActorID:         sc.Actor.PrincipalID,
			})
			writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed provisioning ide key budget ledger", true, nil)
			return
		}
	}
	if snapshotSyncPending {
		w.Header().Set("X-Tanpopo-Snapshot-Sync", "pending")
	}
	w.Header().Set("ETag", FormatETag(created.Summary.Version))
	mintedKeyID = created.Summary.ID
	writeJSON(w, http.StatusCreated, toVirtualKeyCreatedDTO(created))
	return mintedKeyID
}

// --- PAND-179 SA-7: admin-plane Idempotency-Key for ide-keys ---

const ideKeyIdempotencyTTLms = 24 * 60 * 60 * 1000

type ideIdemFlight struct {
	digest string
	done   chan struct{}
	status int
	keyID  string
	header http.Header
	body   []byte
}

type ideIdemRecorder struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (r *ideIdemRecorder) Header() http.Header { return r.header }

func (r *ideIdemRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *ideIdemRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(p)
}

type ideKeyBodyCapture struct {
	rc  io.ReadCloser
	buf bytes.Buffer
}

func (c *ideKeyBodyCapture) Read(p []byte) (int, error) {
	n, err := c.rc.Read(p)
	if n > 0 {
		c.buf.Write(p[:n])
	}
	return n, err
}

func (c *ideKeyBodyCapture) Close() error { return c.rc.Close() }

func copyRecordedResponse(w http.ResponseWriter, status int, header http.Header, body []byte) {
	for k, vv := range header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func parseIdeIdempotencyKey(w http.ResponseWriter, r *http.Request) (string, bool, bool) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) == 0 {
		return "", false, true
	}
	if len(values) > 1 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "Multiple Idempotency-Key headers are prohibited.", false, nil)
		return "", false, false
	}
	key, err := idempotency.ValidateKey(values[0])
	if err != nil {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "Idempotency-Key must be 1..128 printable non-whitespace ASCII characters.", false, nil)
		return "", false, false
	}
	return key, true, true
}

func ideIdemScope(orgID, principalID, projectID, key string) string {
	return orgID + "\x00" + principalID + "\x00" + projectID + "\x00" + key
}

func (s *Server) ideIdemBegin(scope, digest string) (*ideIdemFlight, bool, bool) {
	s.ideIdemMu.Lock()
	defer s.ideIdemMu.Unlock()
	if s.ideIdemFlights == nil {
		s.ideIdemFlights = make(map[string]*ideIdemFlight)
	}
	if existing, ok := s.ideIdemFlights[scope]; ok {
		if existing.digest != digest {
			return nil, false, true
		}
		return existing, false, false
	}
	flight := &ideIdemFlight{digest: digest, done: make(chan struct{})}
	s.ideIdemFlights[scope] = flight
	return flight, true, false
}

func (s *Server) ideIdemFinish(scope string, flight *ideIdemFlight, status int, keyID string, rec *ideIdemRecorder) {
	s.ideIdemMu.Lock()
	flight.status = status
	flight.keyID = keyID
	flight.header = rec.header.Clone()
	flight.body = append([]byte(nil), rec.body.Bytes()...)
	if current, ok := s.ideIdemFlights[scope]; ok && current == flight {
		delete(s.ideIdemFlights, scope)
	}
	s.ideIdemMu.Unlock()
	close(flight.done)
}

// replayRegisteredIdeKey returns true when the response was fully
// handled (durable replay, payload mismatch 422, or fail-closed 500
// on lookup error). False means no registration exists; mint.
func (s *Server) replayRegisteredIdeKey(w http.ResponseWriter, r *http.Request, sc *authSessionContext, orgID, projectID, idemKey, digest string) bool {
	var keyID, storedDigest string
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		return q.QueryRowContext(r.Context(), s.rebind(
			`SELECT ir.virtual_key_id, ir.payload_sha256
			 FROM idempotency_records ir
			 JOIN virtual_keys vk ON vk.org_id = ir.org_id AND vk.id = ir.virtual_key_id
			 WHERE ir.org_id = ? AND ir.project_id = ? AND ir.idempotency_key = ?
			   AND vk.owner_principal_id = ?
			   AND ir.state = 'COMPLETED' AND ir.http_status = 201 AND ir.expires_at_ms > ?`),
			orgID, projectID, idemKey, sc.Actor.PrincipalID, s.nowMs()).Scan(&keyID, &storedDigest)
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed checking idempotency registration", true, nil)
		return true
	}
	if storedDigest != digest {
		writeErrorEnvelope(w, r, http.StatusUnprocessableEntity, "payload_mismatch", "invalid_request_error", "Idempotency-Key was reused with a modified request payload.", false, nil)
		return true
	}
	s.writeIdeKeyReplay(w, r, orgID, keyID)
	return true
}

// writeIdeKeyReplay rebuilds the 201 response from the minted key
// row. secret_key is strictly once: replays omit it (summary DTO)
// and carry Idempotency-Replayed: true.
func (s *Server) writeIdeKeyReplay(w http.ResponseWriter, r *http.Request, orgID, keyID string) {
	summary, err := s.vkeys.Get(r.Context(), orgID, keyID)
	if err != nil || summary == nil {
		writeErrorEnvelope(w, r, http.StatusInternalServerError, "internal_error", "upstream_error", "failed loading minted ide key for replay", true, nil)
		return
	}
	w.Header().Set("ETag", FormatETag(summary.Version))
	w.Header().Set("Idempotency-Replayed", "true")
	writeJSON(w, http.StatusCreated, toVirtualKeySummaryDTO(summary))
}

// registerIdeKeyIdempotency persists the SA-7 dedup row after a
// successful mint. Best-effort: the mint already committed, so a
// registration failure degrades only cross-node sequential dedup
// (same-node followers still replay from the flight record).
func (s *Server) registerIdeKeyIdempotency(ctx context.Context, orgID, projectID, keyID, idemKey, digest string) {
	if s.db == nil {
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return
	}
	now := s.nowMs()
	if _, err := tx.ExecContext(ctx, s.rebind(
		`INSERT INTO idempotency_records (
			org_id, project_id, virtual_key_id, idempotency_key,
			payload_sha256, state, http_status, created_at_ms, expires_at_ms)
		 VALUES (?, ?, ?, ?, ?, 'COMPLETED', 201, ?, ?)
		 ON CONFLICT(org_id, project_id, virtual_key_id, idempotency_key) DO NOTHING`),
		orgID, projectID, keyID, idemKey, digest, now, now+ideKeyIdempotencyTTLms); err != nil {
		return
	}
	_ = tx.Commit()
}
