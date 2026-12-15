// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0052 handler coverage for AC-059-01..03 over the part2 harness
// (initial loaded key kek_part2_v1; kek_v2 registered active in setup).

const vaultKEKSecondOperatorToken = "tok_vault_kek_op2"

func setupVaultKEKHarness(t *testing.T) (*part2Harness, bootstrapCompleteResponse, *http.Cookie) {
	t.Helper()
	h := newPart2TestHarness(t, 20)
	boot, ownerCookie := h.bootstrapOwner(t, "Vault KEK Org", "vault-kek-proj")
	key2 := make([]byte, 32)
	for i := range key2 {
		key2[i] = byte(i + 1)
	}
	if err := h.kek.RegisterKey("kek_v2", key2, true); err != nil {
		t.Fatalf("RegisterKey kek_v2: %v", err)
	}
	// Drain the bootstrap org DEK (wrapped under kek_part2_v1 at bootstrap)
	// onto kek_v2 so dependents(kek_part2_v1) starts at a known zero.
	if _, err := h.vault.RewrapAllOrgDEKs(context.Background(), "kek_part2_v1", "kek_v2"); err != nil {
		t.Fatalf("setup RewrapAllOrgDEKs: %v", err)
	}
	registerVaultKEKSecondOperator(t, h)
	return h, boot, ownerCookie
}

func registerVaultKEKSecondOperator(t *testing.T, h *part2Harness) {
	t.Helper()
	// Second operator must be a real principal row (admin_change_requests
	// approver FK), mirroring the part2 four-eyes test pattern.
	op2ID := idgen.MustNew(idgen.PrefixPrincipal)
	now := h.fk.Now().UTC().UnixMilli()
	if _, err := h.st.RawDB().ExecContext(context.Background(), `
		INSERT INTO principals (id, org_id, kind, email_or_sub, status, created_at_ms, updated_at_ms)
		VALUES (?, NULL, 'ADMIN_SERVICE_TOKEN', 'op2-vault-kek@example.test', 'ACTIVE', ?, ?)`,
		op2ID, now, now); err != nil {
		t.Fatalf("insert second operator principal: %v", err)
	}
	if _, err := h.st.RawDB().ExecContext(context.Background(), `
		INSERT INTO role_bindings (id, org_id, principal_id, scope_type, scope_id, role_name, version, created_at_ms)
		VALUES ('rb_vault_kek_op2', NULL, ?, 'INSTANCE', 'instance', 'OPERATOR', 1, ?)`,
		op2ID, now); err != nil {
		t.Fatalf("insert second operator binding: %v", err)
	}
	h.registerBearerToken(vaultKEKSecondOperatorToken, &rbac.Actor{
		PrincipalID:     op2ID,
		CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings:        []rbac.RoleBinding{{ScopeType: rbac.ScopeInstance, ScopeID: "instance", RoleName: rbac.RoleOperator}},
	})
}

type vaultKEKListItem struct {
	KekID        string `json:"kek_id"`
	State        string `json:"state"`
	IsActive     bool   `json:"is_active"`
	Loaded       bool   `json:"loaded"`
	Dependents   int64  `json:"dependents_count"`
	ProviderKind string `json:"provider_kind"`
}

func listVaultKEKs(t *testing.T, h *part2Harness, cookie *http.Cookie) map[string]vaultKEKListItem {
	t.Helper()
	rec := h.doAuthedCookie(t, http.MethodGet, "/admin/v1/vault/keks", cookie, "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET vault keks = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []vaultKEKListItem `json:"items"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &resp)
	out := make(map[string]vaultKEKListItem, len(resp.Items))
	for _, k := range resp.Items {
		out[k.KekID] = k
	}
	return out
}

func stageVaultKEKChange(t *testing.T, h *part2Harness, cookie *http.Cookie, csrf, path string, body map[string]any) (string, int64) {
	t.Helper()
	rec := h.doAuthedCookie(t, http.MethodPost, path, cookie, csrf, "", body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stage %s = %d body=%s", path, rec.Code, rec.Body.String())
	}
	var cr struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &cr)
	if cr.ID == "" || cr.Version < 1 {
		t.Fatalf("staged change request malformed: %+v body=%s", cr, rec.Body.String())
	}
	return cr.ID, cr.Version
}

func decideVaultKEKChange(t *testing.T, h *part2Harness, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return h.doBearer(t, http.MethodPost, path, vaultKEKSecondOperatorToken, "", body)
}

func TestVaultKEKHandlers_FourEyesRetire_AC059_02_03(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	// Registry listing reflects boot sync: previous decrypt-only, successor primary.
	keks := listVaultKEKs(t, h, ownerCookie)
	prev, ok := keks["kek_part2_v1"]
	if !ok || prev.State != "DECRYPT_ONLY_REWRAPPING" || prev.Dependents != 0 || !prev.Loaded {
		t.Fatalf("kek_part2_v1 listing = %+v", prev)
	}
	if cur := keks["kek_v2"]; cur.State != "ACTIVE_PRIMARY" || !cur.IsActive {
		t.Fatalf("kek_v2 listing = %+v", cur)
	}

	retirePath := "/admin/v1/vault/keks/kek_part2_v1/retire"
	crID, version := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, retirePath, map[string]any{})

	// AC-059-03: initiator self-approval is forbidden outright.
	recSelf := h.doAuthedCookie(t, http.MethodPost, retirePath, ownerCookie, boot.CSRFToken, "", map[string]any{
		"change_request_id": crID,
		"expected_version":  version,
	})
	if recSelf.Code != http.StatusForbidden || !strings.Contains(recSelf.Body.String(), "self_approval_forbidden") {
		t.Fatalf("self-approval = %d body=%s, want 403 self_approval_forbidden", recSelf.Code, recSelf.Body.String())
	}

	// Second operator executes the staged retirement.
	recDone := decideVaultKEKChange(t, h, retirePath, map[string]any{
		"change_request_id": crID,
		"expected_version":  version,
	})
	if recDone.Code != http.StatusOK {
		t.Fatalf("second-operator retire = %d body=%s", recDone.Code, recDone.Body.String())
	}
	var done struct {
		RetiredKeyID string `json:"retired_key_id"`
	}
	mustDecodeJSON(t, recDone.Body.Bytes(), &done)
	if done.RetiredKeyID != "kek_part2_v1" {
		t.Fatalf("retired_key_id = %q", done.RetiredKeyID)
	}

	keks = listVaultKEKs(t, h, ownerCookie)
	if keks["kek_part2_v1"].State != "RETIRED_SCRUBBED" {
		t.Fatalf("post-retire listing = %+v", keks["kek_part2_v1"])
	}

	// Re-retirement is irreversible (410).
	crID2, version2 := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, retirePath, map[string]any{})
	recAgain := decideVaultKEKChange(t, h, retirePath, map[string]any{
		"change_request_id": crID2,
		"expected_version":  version2,
	})
	if recAgain.Code != http.StatusGone || !strings.Contains(recAgain.Body.String(), "crypto_shredded_irreversible") {
		t.Fatalf("re-retire = %d body=%s, want 410 crypto_shredded_irreversible", recAgain.Code, recAgain.Body.String())
	}
}

func TestVaultKEKHandlers_RetireBlockedByDependents_AC059_01(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	ctx := context.Background()

	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "vault-dep-org", DisplayName: "Vault Dep Org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.vault.EnsureOrgDEK(ctx, org.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate the pre-rotation row FND-001/AC-059-01 describes: an org DEK
	// still wrapped under kek_part2_v1 while kek_v2 is active.
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_part2_v1' WHERE org_id = ?`, org.ID); err != nil {
		t.Fatal(err)
	}

	keks := listVaultKEKs(t, h, ownerCookie)
	if got := keks["kek_part2_v1"].Dependents; got != 1 {
		t.Fatalf("kek_part2_v1 dependents = %d, want 1 (listing %+v)", got, keks["kek_part2_v1"])
	}

	retirePath := "/admin/v1/vault/keks/kek_part2_v1/retire"
	crID, version := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, retirePath, map[string]any{})
	rec := decideVaultKEKChange(t, h, retirePath, map[string]any{
		"change_request_id": crID,
		"expected_version":  version,
	})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "kek_has_active_dependents") {
		t.Fatalf("retire with dependents = %d body=%s, want 409 kek_has_active_dependents", rec.Code, rec.Body.String())
	}

}

func TestVaultKEKHandlers_RewrapThenRetire_AC059_02(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	ctx := context.Background()

	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "vault-rewrap-org", DisplayName: "Vault Rewrap Org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.vault.EnsureOrgDEK(ctx, org.ID); err != nil {
		t.Fatal(err)
	}
	// Properly re-wrap the org DEK under kek_part2_v1 (crypto-valid
	// pre-rotation row; a bare kek_key_id UPDATE would fail AEAD on rewrap).
	var dekVersion int64
	var nonce, wrapped []byte
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT dek_version, nonce, wrapped_org_dek FROM org_encryption_keys WHERE org_id = ?`, org.ID).Scan(&dekVersion, &nonce, &wrapped); err != nil {
		t.Fatal(err)
	}
	dek, err := h.kek.UnwrapDEK(ctx, "kek_v2", org.ID, dekVersion, nonce, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	nonceOld, wrappedOld, err := h.kek.WrapDEK(ctx, "kek_part2_v1", org.ID, dekVersion, dek)
	clear(dek)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_part2_v1', nonce = ?, wrapped_org_dek = ? WHERE org_id = ?`, nonceOld, wrappedOld, org.ID); err != nil {
		t.Fatal(err)
	}

	rewrapPath := "/admin/v1/vault/keks/kek_v2/rewrap"
	crID, version := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, rewrapPath, map[string]any{
		"old_kek_id": "kek_part2_v1",
		"new_kek_id": "kek_v2",
	})
	rec := decideVaultKEKChange(t, h, rewrapPath, map[string]any{
		"old_kek_id":        "kek_part2_v1",
		"new_kek_id":        "kek_v2",
		"change_request_id": crID,
		"expected_version":  version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rewrap decide = %d body=%s", rec.Code, rec.Body.String())
	}
	var done struct {
		Rewrapped int64 `json:"rewrapped"`
	}
	mustDecodeJSON(t, rec.Body.Bytes(), &done)
	if done.Rewrapped < 1 {
		t.Fatalf("rewrapped = %d, want >= 1 body=%s", done.Rewrapped, rec.Body.String())
	}

	keks := listVaultKEKs(t, h, ownerCookie)
	if got := keks["kek_part2_v1"].Dependents; got != 0 {
		t.Fatalf("kek_part2_v1 dependents after rewrap = %d, want 0", got)
	}

	// AC-059-02 tail: a second reviewer now retires the drained KEK.
	retirePath := "/admin/v1/vault/keks/kek_part2_v1/retire"
	crID2, version2 := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, retirePath, map[string]any{})
	recRetire := decideVaultKEKChange(t, h, retirePath, map[string]any{
		"change_request_id": crID2,
		"expected_version":  version2,
	})
	if recRetire.Code != http.StatusOK {
		t.Fatalf("retire after rewrap = %d body=%s", recRetire.Code, recRetire.Body.String())
	}
	keks = listVaultKEKs(t, h, ownerCookie)
	if keks["kek_part2_v1"].State != "RETIRED_SCRUBBED" {
		t.Fatalf("post-rewrap-retire listing = %+v", keks["kek_part2_v1"])
	}
}

// SA High-1 regression: the single-operator legacy retire route is a
// permanent 410 Gone stub; one operator cannot retire through it.
func TestVaultKEKHandlers_LegacyRetireRouteGone(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	rec := h.doAuthedCookie(t, http.MethodPost, "/admin/v1/ops/keys/retire", ownerCookie, boot.CSRFToken, "", map[string]any{
		"key_id": "kek_part2_v1",
	})
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "legacy_endpoint_retired") {
		t.Fatalf("legacy retire = %d body=%s, want 410 legacy_endpoint_retired", rec.Code, rec.Body.String())
	}
	keks := listVaultKEKs(t, h, ownerCookie)
	if keks["kek_part2_v1"].State != "DECRYPT_ONLY_REWRAPPING" || !keks["kek_part2_v1"].Loaded {
		t.Fatalf("kek_part2_v1 after legacy attempt = %+v", keks["kek_part2_v1"])
	}
}

// SA Medium-2 regression: the approver cannot substitute old_kek_id; the
// staged payload (old_kek_id/new_kek_id) is parsed inside apply and any
// mismatch rejects without executing promotion/rewrap.
func TestVaultKEKHandlers_RewrapPayloadSubstitutionRejected(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	ctx := context.Background()

	key3 := make([]byte, 32)
	for i := range key3 {
		key3[i] = byte(i + 61)
	}
	if err := h.kek.RegisterKey("kek_v3", key3, false); err != nil {
		t.Fatal(err)
	}
	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "vault-subst-org", DisplayName: "Vault Subst Org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.vault.EnsureOrgDEK(ctx, org.ID); err != nil {
		t.Fatal(err)
	}
	var dekVersion int64
	var nonce, wrapped []byte
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT dek_version, nonce, wrapped_org_dek FROM org_encryption_keys WHERE org_id = ?`, org.ID).Scan(&dekVersion, &nonce, &wrapped); err != nil {
		t.Fatal(err)
	}
	dek, err := h.kek.UnwrapDEK(ctx, "kek_v2", org.ID, dekVersion, nonce, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	nonceOld, wrappedOld, err := h.kek.WrapDEK(ctx, "kek_part2_v1", org.ID, dekVersion, dek)
	clear(dek)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_part2_v1', nonce = ?, wrapped_org_dek = ? WHERE org_id = ?`, nonceOld, wrappedOld, org.ID); err != nil {
		t.Fatal(err)
	}

	rewrapPath := "/admin/v1/vault/keks/kek_v2/rewrap"
	crID, version := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, rewrapPath, map[string]any{
		"old_kek_id": "kek_part2_v1",
	})
	// Approver substitutes a different source KEK in the decide body.
	rec := decideVaultKEKChange(t, h, rewrapPath, map[string]any{
		"old_kek_id":        "kek_v3",
		"change_request_id": crID,
		"expected_version":  version,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("substituted rewrap decide = %d body=%s, want 400 payload mismatch", rec.Code, rec.Body.String())
	}
	keks := listVaultKEKs(t, h, ownerCookie)
	if got := keks["kek_part2_v1"].Dependents; got != 1 {
		t.Fatalf("kek_part2_v1 dependents after substitution attempt = %d, want 1 (no execution)", got)
	}
}

// SA Medium-4/5 regression: witness publication happens only after the
// registry commit and is idempotent; a same-request retry after a partial
// apply (transition committed, crash before publish/final audit) succeeds
// instead of stranding at 410.
func TestVaultKEKHandlers_RetireRetryAfterPartialApply(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	ctx := context.Background()

	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = 0x42
	}
	signer := tombstone.Signer{KeyID: "wit_v1", PrivateKey: ed25519.NewKeyFromSeed(seed)}
	journal := tombstone.NewMemoryJournal()
	verifier := &tombstone.Verifier{
		Journal:     journal,
		Anchor:      tombstone.NewMemoryAnchor(),
		InstanceID:  "inst_retry_test",
		GenesisKeys: map[string]ed25519.PublicKey{"wit_v1": signer.PrivateKey.Public().(ed25519.PublicKey)},
	}
	h.srv.witnessVerifier = verifier
	h.srv.witnessSigner = &signer

	retirePath := "/admin/v1/vault/keks/kek_part2_v1/retire"
	crID, version := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, retirePath, map[string]any{})

	// Simulate the partial apply: intent audit + registry commit landed,
	// then the process died before witness publication/final audit.
	if err := h.srv.appendOpsAudit(httptest.NewRequest(http.MethodPost, retirePath, nil), boot.OwnerPrincipalID, "ops.kek_retire_apply_started", "kek_part2_v1", map[string]any{
		"initiator_principal_id": boot.OwnerPrincipalID,
		"change_request_id":      crID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.vault.SyncLoadedKEKRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.vault.RetireMasterKEK(ctx, "kek_part2_v1"); err != nil {
		t.Fatal(err)
	}
	entries, err := journal.Entries(ctx)
	if err != nil || len(entries) != 0 {
		t.Fatalf("journal before retry = %v entries err=%v, want empty (no pre-commit entry)", len(entries), err)
	}

	// Same-request retry through the HTTP decide path succeeds (not 410).
	rec := decideVaultKEKChange(t, h, retirePath, map[string]any{
		"change_request_id": crID,
		"expected_version":  version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("retry decide = %d body=%s, want 200 same-request success", rec.Code, rec.Body.String())
	}
	countRetiredEntries := func() int {
		es, err := journal.Entries(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range es {
			if e.Kind == tombstone.KindMasterKEKRetired {
				n++
			}
		}
		return n
	}
	if n := countRetiredEntries(); n != 1 {
		t.Fatalf("MASTER_KEK_RETIRED entries = %d, want exactly 1", n)
	}
	// A further same-request execute stays idempotent (no duplicate entry).
	if _, err := h.srv.executeVaultKEKRetire(ctx, "kek_part2_v1", crID, nil); err != nil {
		t.Fatalf("idempotent re-execute: %v", err)
	}
	if n := countRetiredEntries(); n != 1 {
		t.Fatalf("MASTER_KEK_RETIRED entries after re-execute = %d, want 1", n)
	}
}

// wireVaultWitnessMemory installs an in-memory witness journal+signer on
// the harness server and returns the journal for assertions.
func wireVaultWitnessMemory(t *testing.T, h *part2Harness) *tombstone.MemoryJournal {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = 0x42
	}
	signer := tombstone.Signer{KeyID: "wit_v1", PrivateKey: ed25519.NewKeyFromSeed(seed)}
	journal := tombstone.NewMemoryJournal()
	h.srv.witnessVerifier = &tombstone.Verifier{
		Journal:     journal,
		Anchor:      tombstone.NewMemoryAnchor(),
		InstanceID:  "inst_witness_test",
		GenesisKeys: map[string]ed25519.PublicKey{"wit_v1": signer.PrivateKey.Public().(ed25519.PublicKey)},
	}
	h.srv.witnessSigner = &signer
	return journal
}

func countMasterKEKRetiredEntries(t *testing.T, journal *tombstone.MemoryJournal) int {
	t.Helper()
	entries, err := journal.Entries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.Kind == tombstone.KindMasterKEKRetired {
			n++
		}
	}
	return n
}

// CR Critical invariant (cac5ac2e review, fixed since): blocked retire =>
// zero journal entries; successful retire => exactly one; already-retired
// retry adds none. Exercises dependents-blocked, not-converged,
// already-retired, and success cases with verifier+signer wired.
func TestVaultKEKHandlers_WitnessPublishInvariants(t *testing.T) {
	h, boot, ownerCookie := setupVaultKEKHarness(t)
	ctx := context.Background()
	journal := wireVaultWitnessMemory(t, h)

	org, err := h.st.Tenancy().CreateOrganization(ctx, port.CreateOrgParams{Slug: "vault-wit-org", DisplayName: "Vault Wit Org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.vault.EnsureOrgDEK(ctx, org.ID); err != nil {
		t.Fatal(err)
	}
	var dekVersion int64
	var nonce, wrapped []byte
	if err := h.st.RawDB().QueryRowContext(ctx, `SELECT dek_version, nonce, wrapped_org_dek FROM org_encryption_keys WHERE org_id = ?`, org.ID).Scan(&dekVersion, &nonce, &wrapped); err != nil {
		t.Fatal(err)
	}
	dek, err := h.kek.UnwrapDEK(ctx, "kek_v2", org.ID, dekVersion, nonce, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	nonceOld, wrappedOld, err := h.kek.WrapDEK(ctx, "kek_part2_v1", org.ID, dekVersion, dek)
	clear(dek)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE org_encryption_keys SET kek_key_id = 'kek_part2_v1', nonce = ?, wrapped_org_dek = ? WHERE org_id = ?`, nonceOld, wrappedOld, org.ID); err != nil {
		t.Fatal(err)
	}

	retirePath := "/admin/v1/vault/keks/kek_part2_v1/retire"
	decide := func() *httptest.ResponseRecorder {
		crID, version := stageVaultKEKChange(t, h, ownerCookie, boot.CSRFToken, retirePath, map[string]any{})
		return decideVaultKEKChange(t, h, retirePath, map[string]any{
			"change_request_id": crID,
			"expected_version":  version,
		})
	}

	// Phase A: dependents-blocked => 409, zero journal entries.
	if rec := decide(); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "kek_has_active_dependents") {
		t.Fatalf("phase A = %d body=%s, want 409 kek_has_active_dependents", rec.Code, rec.Body.String())
	}
	if n := countMasterKEKRetiredEntries(t, journal); n != 0 {
		t.Fatalf("phase A journal entries = %d, want 0 (blocked retire publishes nothing)", n)
	}

	// Unblock dependents, then Phase B: not-converged => 409, zero entries.
	if _, err := h.vault.RewrapAllOrgDEKs(ctx, "kek_part2_v1", "kek_v2"); err != nil {
		t.Fatal(err)
	}
	now := h.fk.Now().UTC().UnixMilli()
	if _, err := h.st.RawDB().ExecContext(ctx, `
		INSERT INTO cluster_nodes (node_id, role, listen_addr, config_epoch, snapshot_age_ms, health, storage_engine, wal_bytes, loaded_kek_ids_json, last_heartbeat_ms, started_at_ms)
		VALUES ('dp-node-wit', 'data-plane', '127.0.0.1:0', 1, 0, 'ok', 'sqlite', 0, '["kek_part2_v1","kek_v2"]', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	if rec := decide(); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "kek_ring_skew_detected") || !strings.Contains(rec.Body.String(), "dp-node-wit") {
		t.Fatalf("phase B = %d body=%s, want 409 kek_ring_skew_detected naming dp-node-wit", rec.Code, rec.Body.String())
	}
	if n := countMasterKEKRetiredEntries(t, journal); n != 0 {
		t.Fatalf("phase B journal entries = %d, want 0 (unconverged retire publishes nothing)", n)
	}

	// Phase C: scrubbed heartbeat => success publishes exactly one entry.
	if _, err := h.st.RawDB().ExecContext(ctx, `UPDATE cluster_nodes SET loaded_kek_ids_json = '["kek_v2"]' WHERE node_id = 'dp-node-wit'`); err != nil {
		t.Fatal(err)
	}
	if rec := decide(); rec.Code != http.StatusOK {
		t.Fatalf("phase C = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if n := countMasterKEKRetiredEntries(t, journal); n != 1 {
		t.Fatalf("phase C journal entries = %d, want exactly 1", n)
	}

	// Phase D: fresh already-retired attempt => 410, still exactly one entry.
	if rec := decide(); rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "crypto_shredded_irreversible") {
		t.Fatalf("phase D = %d body=%s, want 410 crypto_shredded_irreversible", rec.Code, rec.Body.String())
	}
	if n := countMasterKEKRetiredEntries(t, journal); n != 1 {
		t.Fatalf("phase D journal entries = %d, want still 1 (no duplicate on retry)", n)
	}
}

// SA Medium-5 PG blocker regression: the audit-trail query must rebind
// placeholders for PostgreSQL ($1), matching every neighboring raw query.
// On PG the unrebound '?' form errored, breaking both already-retired
// outcomes (fresh 410 and same-request retry 200).
func TestVaultKEKHandlers_AuditQueryRebindsForPostgres(t *testing.T) {
	srv := &Server{dialect: port.DialectPostgres}
	got := srv.rebind(`SELECT metadata_json FROM audit_events WHERE target_id = ? AND event_type IN ('ops.kek_retired', 'ops.kek_retire_apply_started')`)
	if !strings.Contains(got, "$1") || strings.Contains(got, "?") {
		t.Fatalf("rebound query = %q, want $1 placeholders and no '?'", got)
	}
	sqliteSrv := &Server{dialect: port.DialectSQLite}
	if got := sqliteSrv.rebind(`SELECT metadata_json FROM audit_events WHERE target_id = ?`); !strings.Contains(got, "?") {
		t.Fatalf("sqlite rebind = %q, want '?' preserved", got)
	}
}
