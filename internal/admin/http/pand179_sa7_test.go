// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/idempotency"
)

// PAND-179 SA-7: Idempotency-Key honored on the admin ide-keys
// plane. Same key + same payload never mints twice; replays omit
// secret_key; payload mismatch fails closed 422; malformed or
// duplicated headers fail 400; keyless behavior is unchanged.

func TestPand179IdeKeyIdempotencySequentialReplay(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "IdeIdem179 Org", "ide-idem-project")
	ctx := context.Background()
	idePath := "/admin/v1/users/me/ide-keys"
	tp0091SetIdePolicy(t, h, boot.OrgID, `{"ide_key_policy":{"enabled":true,"max_budget_ceiling_micros":1000000,"max_ttl_days":30,"allowed_models":["gpt-5"]}}`)
	tp0091InsertBudget(t, h, boot.OrgID, "PRINCIPAL", boot.OwnerPrincipalID, 500_000)
	tp0091InsertBudget(t, h, boot.OrgID, "PROJECT", boot.ProjectID, 2_000_000)

	post := func(idemKey string, body map[string]any) *httptest.ResponseRecorder {
		headers := map[string]string{
			"Origin":          "https://control.tanpopo.local",
			"X-CSRF-Token":    boot.CSRFToken,
			"Idempotency-Key": idemKey,
		}
		return h.doRaw(t, http.MethodPost, idePath, body, headers, []*http.Cookie{cookie})
	}
	body := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "agent_profile": "claude-code",
		"budget_ceiling_micros": 100_000, "allowed_models": []string{"gpt-5"}}

	first := post("idem-key-001", body)
	expectAdminStatus(t, first, 201, "")
	var created struct {
		ID        string `json:"id"`
		SecretKey string `json:"secret_key"`
	}
	mustDecodeJSON(t, first.Body.Bytes(), &created)
	if created.ID == "" || !strings.HasPrefix(created.SecretKey, "vk_tp_") {
		t.Fatalf("first mint unexpected: %+v body=%s", created, first.Body.String())
	}
	if got := first.Header().Get("Idempotency-Replayed"); got != "" {
		t.Fatalf("first mint must not be marked replay, got %q", got)
	}

	second := post("idem-key-001", body)
	expectAdminStatus(t, second, 201, "")
	if got := second.Header().Get("Idempotency-Replayed"); got != "true" {
		t.Fatalf("sequential retry must replay, header=%q body=%s", got, second.Body.String())
	}
	var replayed map[string]any
	if err := json.Unmarshal(second.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if replayed["id"] != created.ID {
		t.Fatalf("replay id=%v want %v", replayed["id"], created.ID)
	}
	if _, present := replayed["secret_key"]; present {
		t.Fatalf("replay must omit secret_key, body=%s", second.Body.String())
	}

	// Exactly one IDE key row was minted for the two calls.
	var keyCount int
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM virtual_keys WHERE org_id=? AND owner_principal_id=? AND name='ide-claude-code'`,
		boot.OrgID, boot.OwnerPrincipalID).Scan(&keyCount); err != nil {
		t.Fatal(err)
	}
	if keyCount != 1 {
		t.Fatalf("expected exactly 1 minted ide key, got %d", keyCount)
	}

	// Same key, different payload -> 422 payload_mismatch.
	other := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID, "budget_ceiling_micros": 222_000}
	if rec := post("idem-key-001", other); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "payload_mismatch") {
		t.Fatalf("payload mismatch must 422, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Different key, same payload -> a genuinely new mint with secret.
	third := post("idem-key-002", body)
	expectAdminStatus(t, third, 201, "")
	var thirdCreated struct {
		ID        string `json:"id"`
		SecretKey string `json:"secret_key"`
	}
	mustDecodeJSON(t, third.Body.Bytes(), &thirdCreated)
	if thirdCreated.ID == created.ID || !strings.HasPrefix(thirdCreated.SecretKey, "vk_tp_") {
		t.Fatalf("new idempotency key must mint fresh key, got %+v", thirdCreated)
	}
}

func TestPand179IdeKeyIdempotencyInvalidKeys(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "IdeIdemBad179 Org", "ide-idem-bad-project")
	tp0091SetIdePolicy(t, h, boot.OrgID, `{"ide_key_policy":{"enabled":true,"max_budget_ceiling_micros":1000000,"max_ttl_days":30}}`)
	tp0091InsertBudget(t, h, boot.OrgID, "PRINCIPAL", boot.OwnerPrincipalID, 500_000)
	idePath := "/admin/v1/users/me/ide-keys"
	body := map[string]any{"project_id": boot.ProjectID, "env_id": boot.EnvID}

	for _, bad := range []string{strings.Repeat("k", 129), "has space", "\tlead"} {
		headers := map[string]string{
			"Origin":          "https://control.tanpopo.local",
			"X-CSRF-Token":    boot.CSRFToken,
			"Idempotency-Key": bad,
		}
		rec := h.doRaw(t, http.MethodPost, idePath, body, headers, []*http.Cookie{cookie})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid key %q must 400, got %d body=%s", bad, rec.Code, rec.Body.String())
		}
	}

	// Duplicated header values are prohibited.
	req := httptest.NewRequest(http.MethodPost, "https://control.tanpopo.local"+idePath,
		strings.NewReader(fmt.Sprintf(`{"project_id":%q,"env_id":%q}`, boot.ProjectID, boot.EnvID)))
	req.RemoteAddr = "203.0.113.10:4242"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://control.tanpopo.local")
	req.Header.Set("X-CSRF-Token", boot.CSRFToken)
	req.Header.Add("Idempotency-Key", "dup-key-1")
	req.Header.Add("Idempotency-Key", "dup-key-2")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicated Idempotency-Key must 400, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPand179IdeKeyIdempotencyConcurrentRetriesMintOnce(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "IdeIdemConc179 Org", "ide-idem-conc-project")
	ctx := context.Background()
	tp0091SetIdePolicy(t, h, boot.OrgID, `{"ide_key_policy":{"enabled":true,"max_budget_ceiling_micros":1000000,"max_ttl_days":30,"allowed_models":["gpt-5"]}}`)
	tp0091InsertBudget(t, h, boot.OrgID, "PRINCIPAL", boot.OwnerPrincipalID, 500_000)
	tp0091InsertBudget(t, h, boot.OrgID, "PROJECT", boot.ProjectID, 2_000_000)
	idePath := "/admin/v1/users/me/ide-keys"
	rawBody := fmt.Sprintf(`{"project_id":%q,"env_id":%q,"agent_profile":"claude-code","budget_ceiling_micros":100000,"allowed_models":["gpt-5"]}`, boot.ProjectID, boot.EnvID)

	const goroutines = 4
	results := make([]*httptest.ResponseRecorder, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			headers := map[string]string{
				"Origin":          "https://control.tanpopo.local",
				"X-CSRF-Token":    boot.CSRFToken,
				"Idempotency-Key": "conc-key-001",
			}
			results[idx] = h.doRaw(t, http.MethodPost, idePath, []byte(rawBody), headers, []*http.Cookie{cookie})
		}(i)
	}
	wg.Wait()

	secrets, ids := 0, map[string]int{}
	for i, rec := range results {
		if rec == nil {
			t.Fatalf("goroutine %d produced no response", i)
		}
		if rec.Code != 201 {
			t.Fatalf("goroutine %d got %d body=%s", i, rec.Code, rec.Body.String())
		}
		var parsed struct {
			ID        string `json:"id"`
			SecretKey string `json:"secret_key"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("goroutine %d decode: %v body=%s", i, err, rec.Body.String())
		}
		ids[parsed.ID]++
		if parsed.SecretKey != "" {
			secrets++
		}
	}
	if len(ids) != 1 {
		t.Fatalf("concurrent retries must converge on one key, got %v", ids)
	}
	if secrets != 1 {
		t.Fatalf("exactly one concurrent caller may receive secret_key, got %d", secrets)
	}
	var keyCount int
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM virtual_keys WHERE org_id=? AND owner_principal_id=? AND name='ide-claude-code'`,
		boot.OrgID, boot.OwnerPrincipalID).Scan(&keyCount); err != nil {
		t.Fatal(err)
	}
	if keyCount != 1 {
		t.Fatalf("expected exactly 1 minted ide key under concurrency, got %d", keyCount)
	}
}

// SA low remediation 1: a 201 flight without a minted key ID must
// never replay the leader's recorded body (which carries
// secret_key). The follower fails closed 409 instead.
func TestPand179IdeKeyFollowerNeverCopiesRecorded201Body(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "IdeFlight179 Org", "ideflight-project")
	tp0091SetIdePolicy(t, h, boot.OrgID, `{"ide_key_policy":{"enabled":true,"max_budget_ceiling_micros":1000000,"max_ttl_days":30}}`)
	tp0091InsertBudget(t, h, boot.OrgID, "PRINCIPAL", boot.OwnerPrincipalID, 500_000)
	idePath := "/admin/v1/users/me/ide-keys"
	rawBody := fmt.Sprintf(`{"project_id":%q,"env_id":%q,"budget_ceiling_micros":100000}`, boot.ProjectID, boot.EnvID)
	digest := idempotency.ComputePayloadSHA256(http.MethodPost, idePath, []byte(rawBody))

	done := make(chan struct{})
	close(done)
	h.srv.ideIdemMu.Lock()
	if h.srv.ideIdemFlights == nil {
		h.srv.ideIdemFlights = make(map[string]*ideIdemFlight)
	}
	h.srv.ideIdemFlights[ideIdemScope(boot.OrgID, boot.OwnerPrincipalID, boot.ProjectID, "flight-key-001")] = &ideIdemFlight{
		digest: digest, done: done, status: http.StatusCreated, keyID: "",
		body: []byte(`{"id":"vk_leaked","secret_key":"vk_tp_LEAKEDSECRET"}`),
	}
	h.srv.ideIdemMu.Unlock()

	req := httptest.NewRequest(http.MethodPost, "https://control.tanpopo.local"+idePath, strings.NewReader(rawBody))
	req.RemoteAddr = "203.0.113.10:4242"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://control.tanpopo.local")
	req.Header.Set("X-CSRF-Token", boot.CSRFToken)
	req.Header.Set("Idempotency-Key", "flight-key-001")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "idempotency_in_flight") {
		t.Fatalf("keyless 201 flight must fail closed 409, got %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "LEAKEDSECRET") {
		t.Fatalf("follower must never receive the leader recorded secret: %s", rec.Body.String())
	}
}

// SA low remediation 2: authorization precedes replay — a
// principal who lost vkey:create gets 403, not a replay.
func TestPand179IdeKeyReplayRequiresAuthorization(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "IdeReplayAuthz179 Org", "idereplayauthz-project")
	ctx := context.Background()
	tp0091SetIdePolicy(t, h, boot.OrgID, `{"ide_key_policy":{"enabled":true,"max_budget_ceiling_micros":1000000,"max_ttl_days":30}}`)
	tp0091InsertBudget(t, h, boot.OrgID, "PRINCIPAL", boot.OwnerPrincipalID, 500_000)
	idePath := "/admin/v1/users/me/ide-keys"
	post := func() *httptest.ResponseRecorder {
		return h.doRaw(t, http.MethodPost, idePath, map[string]any{
			"project_id": boot.ProjectID, "env_id": boot.EnvID, "budget_ceiling_micros": 100_000,
		}, map[string]string{
			"Origin": "https://control.tanpopo.local", "X-CSRF-Token": boot.CSRFToken, "Idempotency-Key": "authz-key-001",
		}, []*http.Cookie{cookie})
	}
	expectAdminStatus(t, post(), 201, "")
	// Replay works while authorized.
	expectAdminStatus(t, post(), 201, "")
	// Downgrade every binding to a role without vkey:create:
	// replay must now 403 at authorize, before any lookup.
	if _, err := h.st.RawDB().ExecContext(ctx,
		`UPDATE role_bindings SET role_name='FINOPS_VIEWER' WHERE principal_id=?`, boot.OwnerPrincipalID); err != nil {
		t.Fatal(err)
	}
	rec := post()
	if rec.Code != http.StatusForbidden {
		t.Fatalf("replay without vkey:create must 403, got %d body=%s", rec.Code, rec.Body.String())
	}
}
