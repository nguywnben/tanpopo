// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// TP-IMP-0090 sibling tests (PAND-128 ruling
// 01a2bf67-6ced-71cf-a2c8-55c62ab04256 item 5): notification
// preferences CRITICAL floor (BRULE-048, DEV-0090-B), RBAC-filtered
// inbox, CRITICAL snooze refusal, channels projection
// (DEV-0090-A), webhook delivery inspector, idempotent DLQ replay,
// rate-limited test ping, dual-secret rotation, and the widened
// event catalog allowlist (ruling item 8).

func tp0090InsertInbox(t *testing.T, h *part2Harness, orgID, projectID, id, domainEventID, severity, permission string) {
	t.Helper()
	_, err := h.st.RawDB().Exec(`
		INSERT INTO notifications_inbox
			(id, org_id, project_id, domain_event_id, correlation_key, severity,
			 category, required_permission, i18n_title_key, i18n_body_key,
			 redacted_params_jcs, deep_link_path, occurrence_count, state,
			 snoozed_until_ms, first_seen_at_ms, last_seen_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, 'budget', ?, 'budget.title', 'budget.body', '{}', '/finops/budgets', 3, 'UNREAD', NULL, 1700000000000, 1700000000000)`,
		id, orgID, projectID, domainEventID, "corr-"+id, severity, permission)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTPIMP0090PreferencesInboxAndChannels(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "Notif0090 Org", "notif0090-project")

	expectAdminStatus(t, h.doPublic(t, "GET", "/admin/v1/notifications/inbox", nil), 401, "")
	expectAdminStatus(t, h.doPublic(t, "GET", "/admin/v1/notifications/preferences", nil), 401, "")

	// BRULE-048 floor: disabling CRITICAL on any channel is a 422
	// with the canonical code (DEV-0090-B).
	badPrefs := map[string]any{
		"channels_matrix":   map[string]any{"email": map[string]any{"CRITICAL": false}},
		"quiet_hours_start": "22:00", "quiet_hours_end": "07:00",
		"timezone_iana": "UTC", "digest_cadence": "DAILY",
	}
	expectAdminStatus(t, h.doAuthedCookie(t, "PUT", "/admin/v1/notifications/preferences", cookie, boot.CSRFToken, "", badPrefs),
		422, "critical_alert_quiet_hold_forbidden")

	goodPrefs := map[string]any{
		"channels_matrix":   map[string]any{"email": map[string]any{"CRITICAL": true, "WARNING": false}},
		"quiet_hours_start": "22:00", "quiet_hours_end": "07:00",
		"timezone_iana": "Europe/Berlin", "digest_cadence": "DAILY",
	}
	saved := h.doAuthedCookie(t, "PUT", "/admin/v1/notifications/preferences", cookie, boot.CSRFToken, "", goodPrefs)
	expectAdminStatus(t, saved, 200, "")
	assertPayloadMatchesSchema(t, loadAdminOpenAPISpec(t), "NotificationPreferencesResource", saved.Body.Bytes())

	loaded := h.doAuthedCookie(t, "GET", "/admin/v1/notifications/preferences", cookie, "", "", nil)
	expectAdminStatus(t, loaded, 200, "")
	var prefs notificationPreferencesResourceForTest
	mustDecodeJSON(t, loaded.Body.Bytes(), &prefs)
	if prefs.TimezoneIANA != "Europe/Berlin" || prefs.DigestCadence != "DAILY" || prefs.QuietHoursStart == nil || *prefs.QuietHoursStart != "22:00" {
		t.Fatalf("stored preferences mismatch: %+v", prefs)
	}

	tp0090InsertInbox(t, h, boot.OrgID, boot.ProjectID, "ntf_0090_warn", "evt-warn-0090", "WARNING", "budget:write")
	tp0090InsertInbox(t, h, boot.OrgID, boot.ProjectID, "ntf_0090_crit", "evt-crit-0090", "CRITICAL", "")
	tp0090InsertInbox(t, h, boot.OrgID, boot.ProjectID, "ntf_0090_secret", "evt-secret-0090", "HIGH", "secret:write")

	inbox := h.doAuthedCookie(t, "GET", "/admin/v1/notifications/inbox", cookie, "", "", nil)
	expectAdminStatus(t, inbox, 200, "")
	var page notificationInboxListResponse
	mustDecodeJSON(t, inbox.Body.Bytes(), &page)
	if len(page.Data) != 3 || page.UnreadCount != 3 {
		t.Fatalf("inbox = %d items unread=%d; want 3/3. Body %s", len(page.Data), page.UnreadCount, inbox.Body)
	}
	rawItem, err := json.Marshal(page.Data[0])
	if err != nil {
		t.Fatal(err)
	}
	assertPayloadMatchesSchema(t, loadAdminOpenAPISpec(t), "NotificationInboxItem", rawItem)

	// Zero leakage (AC-112-01): a FINOPS_VIEWER principal receives
	// only rows whose required_permission it holds (budget:read is
	// held, budget:write and secret:write are not; the empty-
	// permission CRITICAL row is org-visible).
	h.registerBearerToken(rbac.RoleFinOpsViewer, &rbac.Actor{
		PrincipalID: boot.OwnerPrincipalID, SessionOrgID: &boot.OrgID, CredentialPlane: rbac.CredentialPlaneAdminService,
		Bindings: []rbac.RoleBinding{{OrgID: &boot.OrgID, ScopeType: rbac.ScopeOrg, ScopeID: boot.OrgID, RoleName: rbac.RoleFinOpsViewer}},
	})
	viewerInbox := h.doBearer(t, "GET", "/admin/v1/notifications/inbox", rbac.RoleFinOpsViewer, "", nil)
	expectAdminStatus(t, viewerInbox, 200, "")
	var viewerPage notificationInboxListResponse
	mustDecodeJSON(t, viewerInbox.Body.Bytes(), &viewerPage)
	for _, item := range viewerPage.Data {
		if item.ID == "ntf_0090_secret" || item.ID == "ntf_0090_warn" {
			t.Fatalf("FINOPS_VIEWER leaked out-of-permission inbox row: %+v", item)
		}
	}
	if len(viewerPage.Data) != 1 || viewerPage.Data[0].ID != "ntf_0090_crit" {
		t.Fatalf("viewer inbox = %+v; want only the org-visible CRITICAL row", viewerPage.Data)
	}

	// CRITICAL snooze is a mute attempt: canonical 422.
	expectAdminStatus(t, h.doAuthedCookie(t, "PATCH", "/admin/v1/notifications/inbox/ntf_0090_crit", cookie, boot.CSRFToken, "",
		map[string]any{"state": "SNOOZED", "snoozed_until_ms": 9999999999999}),
		422, "critical_alert_quiet_hold_forbidden")

	// WARNING snooze then read transitions are legal; READ->UNREAD
	// is not a legal transition (409).
	expectAdminStatus(t, h.doAuthedCookie(t, "PATCH", "/admin/v1/notifications/inbox/ntf_0090_warn", cookie, boot.CSRFToken, "",
		map[string]any{"state": "SNOOZED", "snoozed_until_ms": 9999999999999}), 200, "")
	expectAdminStatus(t, h.doAuthedCookie(t, "PATCH", "/admin/v1/notifications/inbox/ntf_0090_warn", cookie, boot.CSRFToken, "",
		map[string]any{"state": "READ"}), 200, "")
	expectAdminStatus(t, h.doAuthedCookie(t, "PATCH", "/admin/v1/notifications/inbox/ntf_0090_warn", cookie, boot.CSRFToken, "",
		map[string]any{"state": "UNREAD"}), 409, "")

	expectAdminStatus(t, h.doAuthedCookie(t, "PATCH", "/admin/v1/notifications/inbox/ntf_missing", cookie, boot.CSRFToken, "",
		map[string]any{"state": "READ"}), 404, "resource_not_found")

	// DEV-0090-A: channels projection never returns secret material.
	channels := h.doAuthedCookie(t, "GET", "/admin/v1/notification-channels", cookie, "", "", nil)
	expectAdminStatus(t, channels, 200, "")
	var channelsResp struct {
		Channels []notificationChannelResource `json:"channels"`
	}
	mustDecodeJSON(t, channels.Body.Bytes(), &channelsResp)
	if len(channelsResp.Channels) != 4 {
		t.Fatalf("channels = %+v; want 4", channelsResp.Channels)
	}
	for _, ch := range channelsResp.Channels {
		if ch.CredentialRef != nil {
			t.Fatalf("channel %s credential_ref must be null in projection, got %s", ch.Channel, *ch.CredentialRef)
		}
	}
}

type notificationPreferencesResourceForTest struct {
	OrgID           string  `json:"org_id"`
	PrincipalID     string  `json:"principal_id"`
	QuietHoursStart *string `json:"quiet_hours_start"`
	QuietHoursEnd   *string `json:"quiet_hours_end"`
	TimezoneIANA    string  `json:"timezone_iana"`
	DigestCadence   string  `json:"digest_cadence"`
}

var _ = netip.MustParseAddr

func TestTPIMP0090WebhookDeliveriesReplayPingRotate(t *testing.T) {
	h := newPart2TestHarness(t, 20)
	boot, cookie := h.bootstrapOwner(t, "Webhook0090 Org", "webhook0090-project")
	ctx := t.Context()
	h.srv.hostResolver = &countingResolver{fn: func(host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}}
	seal := func(kind string, audience *string) string {
		t.Helper()
		secret, err := h.vault.SealSecret(ctx, vault.SealSecretParams{
			OrgID: boot.OrgID, OwnerProjectID: &boot.ProjectID, SecretKind: kind, BoundAudience: audience,
			Name: "0090 fixture", Plaintext: []byte("0090-signing-fixture"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return secret.ID
	}
	aud := "https://hooks.example.test"
	primaryID := seal(vault.SecretKindWebhookHMAC, &aud)
	secondaryID := seal(vault.SecretKindWebhookHMAC, &aud)

	create := func(events []string) (int, webhookResource) {
		body := map[string]any{
			"target_url": "https://hooks.example.test/receiver", "project_id": boot.ProjectID,
			"events": events, "signing_credential_id": primaryID,
		}
		resp := h.doAuthedCookie(t, "POST", "/admin/v1/webhooks", cookie, boot.CSRFToken, "", body)
		var resource webhookResource
		if resp.Code == 201 {
			mustDecodeJSON(t, resp.Body.Bytes(), &resource)
			assertPayloadMatchesSchema(t, loadAdminOpenAPISpec(t), "WebhookSubscriptionResource", resp.Body.Bytes())
		}
		return resp.Code, resource
	}

	// Ruling item 8: legacy event accepted, non-legacy catalog event
	// accepted, unknown type and duplicates rejected fail-closed.
	code, sub := create([]string{"budget.threshold", "mcp.approval.pending"})
	if code != 201 {
		t.Fatalf("legacy events create = %d; want 201", code)
	}
	if code, _ := create([]string{"notification.created"}); code != 201 {
		t.Fatalf("catalog event create = %d; want 201", code)
	}
	if code, _ := create([]string{"bogus.event"}); code != 400 {
		t.Fatalf("unknown event create = %d; want 400", code)
	}
	if code, _ := create([]string{"budget.threshold", "budget.threshold"}); code != 400 {
		t.Fatalf("duplicate events create = %d; want 400", code)
	}

	// Seed a dead-lettered delivery and exercise the inspector.
	if _, err := h.st.RawDB().Exec(`
		INSERT INTO webhook_deliveries
			(id, org_id, subscription_id, event_id, event_type, payload_json,
			 attempt_count, status, next_attempt_at_ms, last_error, created_at_ms)
		VALUES ('del_dead_0090', ?, ?, 'evt_0090_original', 'budget.threshold', '{}', 8, 'DEAD_LETTER', 1, 'upstream returned non-success status', 1700000000000)`,
		boot.OrgID, sub.ID); err != nil {
		t.Fatal(err)
	}
	deliveriesPath := "/admin/v1/webhooks/" + sub.ID + "/deliveries"
	listed := h.doAuthedCookie(t, "GET", deliveriesPath, cookie, "", "", nil)
	expectAdminStatus(t, listed, 200, "")
	var deliveryPage struct {
		Data []webhookDeliveryResource `json:"data"`
	}
	mustDecodeJSON(t, listed.Body.Bytes(), &deliveryPage)
	if len(deliveryPage.Data) != 1 || deliveryPage.Data[0].Status != "DEAD_LETTER" || deliveryPage.Data[0].EventID != "evt_0090_original" {
		t.Fatalf("deliveries = %+v; want one DEAD_LETTER evt_0090_original", deliveryPage.Data)
	}

	// Idempotent replay preserves event identity (LC-19).
	replayPath := deliveriesPath + "/del_dead_0090/replay"
	replayed := h.doAuthedCookie(t, "POST", replayPath, cookie, boot.CSRFToken, "", nil)
	expectAdminStatus(t, replayed, 200, "")
	var replayedBody struct {
		Status string `json:"status"`
	}
	mustDecodeJSON(t, replayed.Body.Bytes(), &replayedBody)
	if replayedBody.Status != "REPLAYED" {
		t.Fatalf("replay status = %q; want REPLAYED", replayedBody.Status)
	}
	var dbStatus, dbEvent string
	var dbAttempts int
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT status, event_id, attempt_count FROM webhook_deliveries WHERE org_id=? AND id='del_dead_0090'`, boot.OrgID).Scan(&dbStatus, &dbEvent, &dbAttempts); err != nil ||
		dbStatus != "REPLAYED" || dbEvent != "evt_0090_original" || dbAttempts != 0 {
		t.Fatalf("after replay: %s %s attempts=%d err=%v", dbStatus, dbEvent, dbAttempts, err)
	}
	replayedAgain := h.doAuthedCookie(t, "POST", replayPath, cookie, boot.CSRFToken, "", nil)
	expectAdminStatus(t, replayedAgain, 200, "")
	expectAdminStatus(t, h.doAuthedCookie(t, "POST", deliveriesPath+"/del_missing/replay", cookie, boot.CSRFToken, "", nil),
		404, "resource_not_found")

	// Rate-limited test ping (AC-114-02).
	expectAdminStatus(t, h.doAuthedCookie(t, "POST", "/admin/v1/webhooks/"+sub.ID+"/test-ping", cookie, boot.CSRFToken, "", nil), 202, "")
	expectAdminStatus(t, h.doAuthedCookie(t, "POST", "/admin/v1/webhooks/"+sub.ID+"/test-ping", cookie, boot.CSRFToken, "", nil),
		429, "webhook_test_ping_rate_limited")

	// Dual-secret rotation: stage secondary (v2), then promote.
	rotatePath := "/admin/v1/webhooks/" + sub.ID + "/signing-secret/rotate"
	staged := h.doAuthedCookie(t, "POST", rotatePath, cookie, boot.CSRFToken, FormatETag(1),
		map[string]any{"signing_credential_id": secondaryID})
	expectAdminStatus(t, staged, 200, "")
	if staged.Header().Get("ETag") != FormatETag(2) {
		t.Fatalf("rotate ETag = %q; want %q", staged.Header().Get("ETag"), FormatETag(2))
	}
	var primaryNow, secondaryNow string
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT signing_secret_credential_id, COALESCE(secondary_signing_credential_id,'') FROM webhook_subscriptions WHERE org_id=? AND id=?`, boot.OrgID, sub.ID).Scan(&primaryNow, &secondaryNow); err != nil ||
		primaryNow != primaryID || secondaryNow != secondaryID {
		t.Fatalf("after rotate: primary=%q secondary=%q err=%v", primaryNow, secondaryNow, err)
	}
	// Stale If-Match fails closed.
	expectAdminStatus(t, h.doAuthedCookie(t, "POST", rotatePath, cookie, boot.CSRFToken, FormatETag(1),
		map[string]any{"signing_credential_id": secondaryID}), 409, "")
	promotePath := "/admin/v1/webhooks/" + sub.ID + "/signing-secret/promote"
	promoted := h.doAuthedCookie(t, "POST", promotePath, cookie, boot.CSRFToken, FormatETag(2), nil)
	expectAdminStatus(t, promoted, 200, "")
	if err := h.st.RawDB().QueryRowContext(ctx,
		`SELECT signing_secret_credential_id, COALESCE(secondary_signing_credential_id,'') FROM webhook_subscriptions WHERE org_id=? AND id=?`, boot.OrgID, sub.ID).Scan(&primaryNow, &secondaryNow); err != nil ||
		primaryNow != secondaryID || secondaryNow != "" {
		t.Fatalf("after promote: primary=%q secondary=%q err=%v", primaryNow, secondaryNow, err)
	}
	expectAdminStatus(t, h.doAuthedCookie(t, "POST", promotePath, cookie, boot.CSRFToken, FormatETag(3), nil),
		409, "webhook_signing_rotation_not_pending")
}
