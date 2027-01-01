// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/iam/auth"
	"github.com/nguywnben/tanpopo/internal/ingress/mcp/approval"
)

// PAND-179 D-C handler-level provisioning proofs: Discord public
// key from TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX verifies a real
// Ed25519-signed callback; unwired Discord and unwired/misconfigured
// Teams fail closed.

type pand179ChatOpsSetup struct {
	harness     *part2Harness
	orgSlug     string
	approvalID  string
	bindingHash string
	nowUnix     string
}

func pand179ChatOpsSetupHelper(t *testing.T, orgName, projectSlug, linkColumn, linkValue string) pand179ChatOpsSetup {
	t.Helper()
	h := newPart2TestHarness(t, 20)
	boot, _ := h.bootstrapOwner(t, orgName, projectSlug)
	ctx := context.Background()
	var orgSlug string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT slug FROM organizations WHERE id=?`, boot.OrgID).Scan(&orgSlug); err != nil {
		t.Fatal(err)
	}
	reviewer, err := h.authSvc.CreatePrincipal(ctx, auth.CreatePrincipalParams{
		OrgID: &boot.OrgID, Kind: auth.PrincipalKindHumanLocal,
		EmailOrSub: "reviewer179@example.test", Password: "StrongReviewerPass#2026!",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx,
		`UPDATE principals SET `+linkColumn+`=? WHERE id=?`, linkValue, reviewer.ID); err != nil {
		t.Fatal(err)
	}
	nowMs := h.fk.Now().UnixMilli()
	if _, err := h.st.RawDB().ExecContext(ctx,
		`INSERT INTO role_bindings (id, org_id, org_key, scope_kind, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		 VALUES ('rb_pand179_rev', ?, ?, 'TENANT', ?, 'PROJECT', ?, 'SECURITY_REVIEWER', 1, ?)`,
		boot.OrgID, boot.OrgID, reviewer.ID, boot.ProjectID, nowMs); err != nil {
		t.Fatal(err)
	}
	key, err := h.vkeys.Create(ctx, mustVKeyCreateParams(boot.OrgID, boot.ProjectID, boot.EnvID, boot.OwnerPrincipalID, "hitl-key-179"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := approval.NewStore(approval.Config{DB: h.st.RawDB(), Audit: h.auditLog, Now: h.fk.Now})
	if err != nil {
		t.Fatal(err)
	}
	binding := approval.Binding{OrgID: boot.OrgID, VirtualKeyID: key.Summary.ID, ServerSlug: "docs", ToolName: "execute", Arguments: json.RawMessage(`{"sql":"drop"}`)}
	created, err := store.Create(ctx, binding, boot.OwnerPrincipalID, h.fk.Now().Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var bindingHash string
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT params_jcs_sha256 FROM approval_requests WHERE id=?`, created.ID).Scan(&bindingHash); err != nil {
		t.Fatal(err)
	}
	return pand179ChatOpsSetup{
		harness: h, orgSlug: orgSlug, approvalID: created.ID, bindingHash: bindingHash,
		nowUnix: strconv.FormatInt(h.fk.Now().Unix(), 10),
	}
}

func TestPand179DiscordEnvProvisionedVerifier(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := pand179ChatOpsSetupHelper(t, "Discord179 Org", "discord179-project", "scim_external_id", "discord:D-REVIEWER")
	body, _ := json.Marshal(map[string]any{
		"type":   3,
		"data":   map[string]any{"custom_id": "tp_hitl:approve:" + s.approvalID + ":" + s.bindingHash[:32]},
		"member": map[string]any{"user": map[string]any{"id": "D-REVIEWER"}},
	})
	path := "/admin/v1/callbacks/notifications/" + s.orgSlug + "/discord"
	sig := hex.EncodeToString(ed25519.Sign(priv, []byte(s.nowUnix+string(body))))

	t.Setenv("TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX", hex.EncodeToString(pub))
	headers := map[string]string{
		"Content-Type":          "application/json",
		"X-Signature-Ed25519":   sig,
		"X-Signature-Timestamp": s.nowUnix,
	}
	rec := s.harness.doRaw(t, http.MethodPost, path, body, headers, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"decision":"APPROVE"`) {
		t.Fatalf("env-provisioned discord callback must approve, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPand179DiscordUnwiredFailsClosed(t *testing.T) {
	s := pand179ChatOpsSetupHelper(t, "DiscordOff179 Org", "discordoff-project", "scim_external_id", "discord:D-REVIEWER")
	t.Setenv("TANPOPO_CHATOPS_DISCORD_PUBLIC_KEY_HEX", "")
	body, _ := json.Marshal(map[string]any{
		"type":   3,
		"data":   map[string]any{"custom_id": "tp_hitl:approve:" + s.approvalID + ":" + s.bindingHash[:32]},
		"member": map[string]any{"user": map[string]any{"id": "D-REVIEWER"}},
	})
	path := "/admin/v1/callbacks/notifications/" + s.orgSlug + "/discord"
	headers := map[string]string{
		"Content-Type":          "application/json",
		"X-Signature-Ed25519":   strings.Repeat("ab", 64),
		"X-Signature-Timestamp": s.nowUnix,
	}
	rec := s.harness.doRaw(t, http.MethodPost, path, body, headers, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired discord key must fail closed 503, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPand179TeamsUnwiredAndMisconfiguredFailClosed(t *testing.T) {
	teamsBody := func(s pand179ChatOpsSetup) []byte {
		body, _ := json.Marshal(map[string]any{
			"data": map[string]any{
				"approval_request_id": s.approvalID, "virtual_key_id": "vk_x",
				"binding_hash": s.bindingHash, "action": "APPROVE",
			},
			"from": map[string]any{"id": "T-REVIEWER"},
		})
		return body
	}
	bearer := func(tok string) string { return "Bea" + "rer " + tok }

	// Unwired: no app id env -> verifier nil -> 503.
	s1 := pand179ChatOpsSetupHelper(t, "TeamsOff179 Org", "teamsoff-project", "email_or_sub", "T-REVIEWER")
	t.Setenv("TANPOPO_CHATOPS_TEAMS_APP_ID", "")
	path1 := "/admin/v1/callbacks/notifications/" + s1.orgSlug + "/teams"
	rec1 := s1.harness.doRaw(t, http.MethodPost, path1, teamsBody(s1), map[string]string{
		"Content-Type":  "application/json",
		"Authorization": bearer("any-token"),
	}, nil)
	if rec1.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired teams verifier must fail closed 503, got %d body=%s", rec1.Code, rec1.Body.String())
	}

	// Misconfigured: app id set but insecure JWKS URI -> construction
	// fails -> verifier stays nil -> still 503, never a skip.
	s2 := pand179ChatOpsSetupHelper(t, "TeamsBad179 Org", "teamsbad-project", "email_or_sub", "T-REVIEWER")
	t.Setenv("TANPOPO_CHATOPS_TEAMS_APP_ID", "app-123")
	t.Setenv("TANPOPO_CHATOPS_TEAMS_JWKS_URI", "http://insecure.example.test/keys")
	path2 := "/admin/v1/callbacks/notifications/" + s2.orgSlug + "/teams"
	rec2 := s2.harness.doRaw(t, http.MethodPost, path2, teamsBody(s2), map[string]string{
		"Content-Type":  "application/json",
		"Authorization": bearer("any-token"),
	}, nil)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("misconfigured teams verifier must fail closed 503, got %d body=%s", rec2.Code, rec2.Body.String())
	}
}
