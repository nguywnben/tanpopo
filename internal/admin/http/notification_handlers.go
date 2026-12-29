// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/iam/rbac"
	"github.com/nguywnben/tanpopo/internal/notification"
	"github.com/nguywnben/tanpopo/internal/security/broker"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/telemetry/privacy"
	"github.com/nguywnben/tanpopo/internal/webhook"
)

// Notification center, preferences, webhook delivery inspector,
// DLQ replay, test ping, and dual-secret rotation handlers
// (TP-IMP-0090, FEAT-112..114, LC-19, BRULE-048). Domain rules live
// in internal/notification and internal/webhook; these handlers own
// session auth, org/project scoping, RBAC gates, and audit appends.

func (s *Server) notificationStore() *notification.Store {
	return notification.NewStore(s.db, s.dialect)
}

// notificationVisibleTo applies the per-row required_permission RBAC
// gate (AC-112-01: zero leakage to unauthorized principals). Rows
// with an empty required_permission are org-visible.
func (s *Server) notificationVisibleTo(sc *authSessionContext, orgID string) func(notification.InboxItem) bool {
	return func(item notification.InboxItem) bool {
		if strings.TrimSpace(item.RequiredPermission) == "" {
			return true
		}
		projectID := ""
		if item.ProjectID != nil {
			projectID = *item.ProjectID
		}
		return rbac.Authorize(sc.Actor, rbac.Action(item.RequiredPermission),
			rbac.TargetScope{OrgID: orgID, ProjectID: projectID}) == nil
	}
}

type notificationInboxListResponse struct {
	Data        []notification.InboxItem `json:"data"`
	NextCursor  *string                  `json:"next_cursor"`
	HasMore     bool                     `json:"has_more"`
	UnreadCount int64                    `json:"unread_count"`
}

func (s *Server) handleListNotificationInbox(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSessionSelf, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID != "" && !s.requireActiveOrgAndProject(w, r, orgID, projectID) {
		return
	}
	filterHash := sha256HexString("notification_inbox|" + projectID)
	limit, cur, ok := parsePageParams(w, r, s.cursorSecret, "notifications_inbox", orgID, filterHash)
	if !ok {
		return
	}
	visible := s.notificationVisibleTo(sc, orgID)
	store := s.notificationStore()
	var items []notification.InboxItem
	var unread int64
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		var listErr error
		if cur != nil {
			items, listErr = store.ListInboxAfter(r.Context(), q, orgID, projectID, cur.CreatedMs, cur.LastID, limit+1, visible)
		} else {
			items, listErr = store.ListInbox(r.Context(), q, orgID, projectID, limit+1, visible)
		}
		if listErr != nil {
			return listErr
		}
		unread, _ = store.UnreadCount(r.Context(), q, orgID, projectID, visible)
		return nil
	})
	if err != nil {
		mcpInternal(w, r, "failed listing notification inbox")
		return
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	resp := notificationInboxListResponse{Data: items, HasMore: hasMore, UnreadCount: unread}
	if items == nil {
		resp.Data = []notification.InboxItem{}
	}
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		cursor, err := encodePaginationCursor(s.cursorSecret, "notifications_inbox", orgID, filterHash, last.LastSeenAtMs, last.ID)
		if err != nil {
			mcpInternal(w, r, "failed encoding pagination cursor")
			return
		}
		resp.NextCursor = &cursor
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSessionSelf, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	principalID := sc.Actor.PrincipalID
	var prefs notification.Preferences
	var found bool
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		var err error
		prefs, found, err = s.notificationStore().GetPreferences(r.Context(), q, orgID, principalID)
		return err
	})
	if err != nil {
		mcpInternal(w, r, "failed loading notification preferences")
		return
	}
	if !found {
		prefs = notification.DefaultPreferences(orgID, principalID)
	}
	writeJSON(w, http.StatusOK, prefs)
}

type notificationPreferencesRequest struct {
	ChannelsMatrix  map[notification.Channel]map[notification.Severity]bool `json:"channels_matrix"`
	QuietHoursStart *string                                                 `json:"quiet_hours_start"`
	QuietHoursEnd   *string                                                 `json:"quiet_hours_end"`
	TimezoneIANA    string                                                  `json:"timezone_iana"`
	DigestCadence   notification.DigestCadence                              `json:"digest_cadence"`
}

func (s *Server) handlePutNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSessionSelf, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	var req notificationPreferencesRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	prefs := notification.Preferences{
		OrgID: orgID, PrincipalID: sc.Actor.PrincipalID,
		ChannelsMatrix:  req.ChannelsMatrix,
		QuietHoursStart: req.QuietHoursStart, QuietHoursEnd: req.QuietHoursEnd,
		TimezoneIANA: req.TimezoneIANA, DigestCadence: req.DigestCadence,
	}
	// Fail fast on the BRULE-048 floor before opening a transaction.
	if err := notification.ValidatePreferences(prefs); err != nil {
		s.writeNotificationPreferencesError(w, r, err)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		mcpInternal(w, r, "failed starting preferences update")
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		mcpInternal(w, r, "failed setting organization scope")
		return
	}
	stored, err := s.notificationStore().PutPreferencesTx(ctx, tx, prefs)
	if err != nil {
		s.writeNotificationPreferencesError(w, r, err)
		return
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, sc.Actor.PrincipalID, "notification.preferences_updated", "notification_preferences", sc.Actor.PrincipalID, map[string]any{
		"digest_cadence": string(stored.DigestCadence),
	}); err != nil {
		mcpInternal(w, r, "failed recording preferences audit event")
		return
	}
	if err := tx.Commit(); err != nil {
		mcpInternal(w, r, "failed committing notification preferences")
		return
	}
	writeJSON(w, http.StatusOK, stored)
}

func (s *Server) writeNotificationPreferencesError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, notification.ErrCriticalQuietHoldForbidden):
		writeErrorEnvelope(w, r, notification.HTTPStatusCriticalQuietHoldForbidden,
			notification.ErrorCodeCriticalQuietHoldForbidden, "invalid_request_error",
			"CRITICAL security notifications cannot be held or muted by quiet-hours or channel preferences", false, nil)
	case errors.Is(err, notification.ErrInvalidNotification):
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "notification preferences are invalid", false, nil)
	default:
		mcpInternal(w, r, "failed storing notification preferences")
	}
}

type notificationStateRequest struct {
	State          notification.InboxState `json:"state"`
	SnoozedUntilMs int64                   `json:"snoozed_until_ms"`
}

func (s *Server) handleUpdateNotificationInboxState(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	notificationID := strings.TrimSpace(r.PathValue("notificationId"))
	if notificationID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "notification not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSessionSelf, rbac.TargetScope{OrgID: orgID}) {
		return
	}
	var req notificationStateRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	if !req.State.Valid() {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "state must be READ, ACKNOWLEDGED, or SNOOZED", false, nil)
		return
	}
	// Row-level gate: the caller must hold the item's
	// required_permission in its project scope to mutate it.
	var item notification.InboxItem
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		var err error
		item, err = s.notificationStore().GetInboxItem(r.Context(), q, orgID, notificationID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, notification.ErrNotificationNotFound) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "notification not found", false, nil)
		return
	}
	if err != nil {
		mcpInternal(w, r, "failed loading notification")
		return
	}
	if !s.notificationVisibleTo(sc, orgID)(item) {
		writeErrorEnvelope(w, r, http.StatusForbidden, "permission_error", "permission_error", "notification is outside the caller's permission scope", false, nil)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		mcpInternal(w, r, "failed starting notification update")
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		mcpInternal(w, r, "failed setting organization scope")
		return
	}
	updated, err := s.notificationStore().UpdateStateTx(ctx, tx, orgID, notificationID, req.State, req.SnoozedUntilMs)
	if err != nil {
		switch {
		case errors.Is(err, notification.ErrCriticalQuietHoldForbidden):
			writeErrorEnvelope(w, r, notification.HTTPStatusCriticalQuietHoldForbidden,
				notification.ErrorCodeCriticalQuietHoldForbidden, "invalid_request_error",
				"CRITICAL security notifications cannot be snoozed or muted", false, nil)
		case errors.Is(err, notification.ErrInvalidTransition):
			writeErrorEnvelope(w, r, http.StatusConflict, "invalid_state_transition", "api_error", "notification state transition is not allowed from its current state", false, nil)
		case errors.Is(err, notification.ErrInvalidNotification):
			writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "invalid notification state update", false, nil)
		case errors.Is(err, notification.ErrNotificationNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "notification not found", false, nil)
		default:
			mcpInternal(w, r, "failed updating notification state")
		}
		return
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, sc.Actor.PrincipalID, "notification.state_changed", "notifications_inbox", notificationID, map[string]any{
		"state": string(req.State),
	}); err != nil {
		mcpInternal(w, r, "failed recording notification audit event")
		return
	}
	if err := tx.Commit(); err != nil {
		mcpInternal(w, r, "failed committing notification update")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

type webhookDeliveryResource struct {
	ID                      string  `json:"id"`
	SubscriptionID          string  `json:"subscription_id"`
	EventID                 string  `json:"event_id"`
	EventType               string  `json:"event_type"`
	Status                  string  `json:"status"`
	AttemptCount            int64   `json:"attempt_count"`
	LastHTTPStatus          *int64  `json:"last_http_status"`
	LastError               *string `json:"last_error"`
	ResponseSnippetRedacted *string `json:"response_snippet_redacted"`
	NextAttemptAtMs         int64   `json:"next_attempt_at_ms"`
	CreatedAtMs             int64   `json:"created_at_ms"`
	DeliveredAtMs           *int64  `json:"delivered_at_ms"`
	TerminalAtMs            *int64  `json:"terminal_at_ms"`
}

func (s *Server) loadWebhookSubscriptionOr404(w http.ResponseWriter, r *http.Request, orgID, subscriptionID string) (webhookResource, bool) {
	sub, _, _, err := s.loadWebhookForMutation(r.Context(), orgID, subscriptionID)
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook subscription not found", false, nil)
		return sub, false
	}
	if err != nil {
		mcpInternal(w, r, "failed loading webhook subscription")
		return sub, false
	}
	return sub, true
}

func webhookSubscriptionScope(sub webhookResource) rbac.TargetScope {
	projectID := ""
	if sub.ProjectID != nil {
		projectID = *sub.ProjectID
	}
	return rbac.TargetScope{OrgID: sub.OrgID, ProjectID: projectID}
}

func parseDeliveryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return 50, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 200 {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_pagination_limit", "invalid_request_error", "limit must be between 1 and 200", false, nil)
		return 0, false
	}
	return limit, true
}

func (s *Server) handleListWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	subscriptionID := strings.TrimSpace(r.PathValue("subscriptionId"))
	if subscriptionID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook subscription not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	sub, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, subscriptionID)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWebhookRead, webhookSubscriptionScope(sub)) {
		return
	}
	limit, ok := parseDeliveryLimit(w, r)
	if !ok {
		return
	}
	items := []webhookDeliveryResource{}
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		rows, err := q.QueryContext(r.Context(), s.rebind(`
			SELECT id, subscription_id, event_id, event_type, status, attempt_count,
				last_http_status, last_error, response_snippet_redacted, next_attempt_at_ms,
				created_at_ms, delivered_at_ms, terminal_at_ms
			FROM webhook_deliveries
			WHERE org_id = ? AND subscription_id = ?
			ORDER BY created_at_ms DESC, id DESC LIMIT ?`), orgID, subscriptionID, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item webhookDeliveryResource
			var lastStatus sql.NullInt64
			var lastError, snippet sql.NullString
			var delivered, terminal sql.NullInt64
			if err := rows.Scan(&item.ID, &item.SubscriptionID, &item.EventID, &item.EventType,
				&item.Status, &item.AttemptCount, &lastStatus, &lastError, &snippet,
				&item.NextAttemptAtMs, &item.CreatedAtMs, &delivered, &terminal); err != nil {
				return err
			}
			if lastStatus.Valid {
				item.LastHTTPStatus = &lastStatus.Int64
			}
			item.LastError = sqlNullStrPtr(lastError)
			item.ResponseSnippetRedacted = sqlNullStrPtr(snippet)
			item.DeliveredAtMs = sqlNullInt64Ptr(delivered)
			item.TerminalAtMs = sqlNullInt64Ptr(terminal)
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		mcpInternal(w, r, "failed listing webhook deliveries")
		return
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": items, "has_more": hasMore, "next_cursor": nil,
	})
}

func sqlNullInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func (s *Server) handleReplayWebhookDelivery(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	subscriptionID := strings.TrimSpace(r.PathValue("subscriptionId"))
	deliveryID := strings.TrimSpace(r.PathValue("deliveryId"))
	if subscriptionID == "" || deliveryID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook delivery not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	sub, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, subscriptionID)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWebhookWrite, webhookSubscriptionScope(sub)) {
		return
	}
	scopeProj := ""
	if sub.ProjectID != nil {
		scopeProj = *sub.ProjectID
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, scopeProj) {
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		mcpInternal(w, r, "failed starting delivery replay")
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		mcpInternal(w, r, "failed setting organization scope")
		return
	}
	status, err := webhook.ReplayDeliveryTx(ctx, tx, s.dialect == port.DialectPostgres, orgID, subscriptionID, deliveryID, s.nowMs())
	if err != nil {
		switch {
		case errors.Is(err, webhook.ErrDeliveryNotFound), errors.Is(err, webhook.ErrSubscriptionNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook delivery not found", false, nil)
		case errors.Is(err, webhook.ErrSubscriptionDisabled):
			writeErrorEnvelope(w, r, http.StatusConflict, "webhook_subscription_disabled", "api_error", "subscription is disabled; replay is not available", false, nil)
		default:
			mcpInternal(w, r, "failed replaying webhook delivery")
		}
		return
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, sc.Actor.PrincipalID, "webhook.delivery_replayed", "webhook_delivery", deliveryID, map[string]any{
		"subscription_id": subscriptionID,
		"status":          status,
	}); err != nil {
		mcpInternal(w, r, "failed recording replay audit event")
		return
	}
	if err := tx.Commit(); err != nil {
		mcpInternal(w, r, "failed committing delivery replay")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": deliveryID, "subscription_id": subscriptionID, "status": status,
	})
}

func (s *Server) handleTestWebhookPing(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	subscriptionID := strings.TrimSpace(r.PathValue("subscriptionId"))
	if subscriptionID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook subscription not found", false, nil)
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	sub, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, subscriptionID)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionWebhookWrite, webhookSubscriptionScope(sub)) {
		return
	}
	scopeProj := ""
	if sub.ProjectID != nil {
		scopeProj = *sub.ProjectID
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, scopeProj) {
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		mcpInternal(w, r, "failed starting test ping")
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		mcpInternal(w, r, "failed setting organization scope")
		return
	}
	deliveryID, err := webhook.EnqueueTestPingTx(ctx, tx, s.dialect == port.DialectPostgres,
		privacy.NewDefaultRedactor(), 256*1024, orgID, subscriptionID, s.nowMs())
	if err != nil {
		switch {
		case errors.Is(err, webhook.ErrSubscriptionNotFound):
			writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook subscription not found", false, nil)
		case errors.Is(err, webhook.ErrSubscriptionDisabled):
			writeErrorEnvelope(w, r, http.StatusConflict, "webhook_subscription_disabled", "api_error", "subscription is disabled; test ping is not available", false, nil)
		case errors.Is(err, webhook.ErrTestPingRateLimited):
			writeErrorEnvelope(w, r, http.StatusTooManyRequests, "webhook_test_ping_rate_limited", "rate_limit_error", "test ping cooldown is still active for this subscription", false, nil)
		default:
			mcpInternal(w, r, "failed recording test ping")
		}
		return
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, sc.Actor.PrincipalID, "webhook.test_ping_enqueued", "webhook_delivery", deliveryID, map[string]any{
		"subscription_id": subscriptionID,
	}); err != nil {
		mcpInternal(w, r, "failed recording test ping audit event")
		return
	}
	if err := tx.Commit(); err != nil {
		mcpInternal(w, r, "failed committing test ping")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"delivery_id": deliveryID, "subscription_id": subscriptionID, "event_type": webhook.TestPingEventType,
	})
}

type webhookRotateRequest struct {
	SigningCredentialID string `json:"signing_credential_id"`
}

// loadWebhookForSigningMutation authorizes a signing-secret mutation
// under the same dual-permission rule as subscription creation
// (webhook:write + budget:write in the subscription scope, SCR-12).
func (s *Server) loadWebhookForSigningMutation(w http.ResponseWriter, r *http.Request) (*authSessionContext, string, webhookResource, bool) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return nil, "", webhookResource{}, false
	}
	subscriptionID := strings.TrimSpace(r.PathValue("subscriptionId"))
	if subscriptionID == "" {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "webhook subscription not found", false, nil)
		return nil, "", webhookResource{}, false
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return nil, "", webhookResource{}, false
	}
	sub, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, subscriptionID)
	if !ok {
		return nil, "", webhookResource{}, false
	}
	target := webhookSubscriptionScope(sub)
	if !s.authorize(w, r, sc, rbac.ActionWebhookWrite, target) || !s.authorize(w, r, sc, rbac.ActionBudgetWrite, target) {
		return nil, "", webhookResource{}, false
	}
	scopeProj := ""
	if sub.ProjectID != nil {
		scopeProj = *sub.ProjectID
	}
	if !s.requireActiveOrgAndProject(w, r, orgID, scopeProj) {
		return nil, "", webhookResource{}, false
	}
	return sc, orgID, sub, true
}

func (s *Server) handleRotateWebhookSigningSecret(w http.ResponseWriter, r *http.Request) {
	sc, orgID, sub, ok := s.loadWebhookForSigningMutation(w, r)
	if !ok {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	var req webhookRotateRequest
	if !s.decodeJSONAndCheckOrgSpoofing(w, r, sc, &req) {
		return
	}
	req.SigningCredentialID = strings.TrimSpace(req.SigningCredentialID)
	if req.SigningCredentialID == "" {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "invalid_request", "invalid_request_error", "signing_credential_id is required", false, nil)
		return
	}
	if sub.Version != expectedVer {
		writeOptimisticConflict(w, r, sub.Version, sub)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		mcpInternal(w, r, "failed starting signing secret rotation")
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		mcpInternal(w, r, "failed setting organization scope")
		return
	}
	// The staged rotation credential must be a WEBHOOK_HMAC vault
	// secret in the subscription owner scope whose bound audience
	// matches the subscription target origin (same rule as create).
	scopeProj := ""
	if sub.ProjectID != nil {
		scopeProj = *sub.ProjectID
	}
	credQuery := `SELECT bound_audience FROM secret_credentials WHERE org_id=? AND id=? AND secret_kind=?`
	credArgs := []any{orgID, req.SigningCredentialID, vault.SecretKindWebhookHMAC}
	if scopeProj == "" {
		credQuery += ` AND owner_project_id IS NULL`
	} else {
		credQuery += ` AND owner_project_id = ?`
		credArgs = append(credArgs, scopeProj)
	}
	var audience *string
	err = tx.QueryRowContext(ctx, s.rebind(credQuery), credArgs...).Scan(&audience)
	if errors.Is(err, sql.ErrNoRows) {
		writeErrorEnvelope(w, r, http.StatusNotFound, "resource_not_found", "not_found_error", "signing credential unavailable in this scope", false, nil)
		return
	}
	if err != nil {
		mcpInternal(w, r, "failed checking signing credential")
		return
	}
	originURL, parseErr := url.Parse(sub.TargetOrigin)
	if parseErr != nil || originURL.Host == "" {
		mcpInternal(w, r, "failed resolving subscription target origin")
		return
	}
	if matches, _ := broker.AudienceMatches(originURL, audience); !matches {
		writeErrorEnvelope(w, r, http.StatusBadRequest, "credential_audience_mismatch", "invalid_request_error", "signing credential is not bound to this target", false, nil)
		return
	}
	now := s.nowMs()
	resUpd, err := tx.ExecContext(ctx, s.rebind(`
		UPDATE webhook_subscriptions
		SET secondary_signing_credential_id = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		req.SigningCredentialID, now, orgID, sub.ID, expectedVer)
	if err != nil {
		mcpInternal(w, r, "failed staging signing secret rotation")
		return
	}
	if affected, _ := resUpd.RowsAffected(); affected == 0 {
		_ = tx.Rollback()
		fresh, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, sub.ID)
		if !ok {
			return
		}
		writeOptimisticConflict(w, r, fresh.Version, fresh)
		return
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, sc.Actor.PrincipalID, "webhook.signing_secret_rotated", "webhook_subscription", sub.ID, map[string]any{
		"signing_credential_id": req.SigningCredentialID,
	}); err != nil {
		mcpInternal(w, r, "failed recording rotation audit event")
		return
	}
	if err := tx.Commit(); err != nil {
		mcpInternal(w, r, "failed committing signing secret rotation")
		return
	}
	updated, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, sub.ID)
	if !ok {
		return
	}
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handlePromoteWebhookSigningSecret(w http.ResponseWriter, r *http.Request) {
	sc, orgID, sub, ok := s.loadWebhookForSigningMutation(w, r)
	if !ok {
		return
	}
	expectedVer, ok := requireIfMatch(w, r)
	if !ok {
		return
	}
	if sub.Version != expectedVer {
		writeOptimisticConflict(w, r, sub.Version, sub)
		return
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		mcpInternal(w, r, "failed starting signing secret promotion")
		return
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		mcpInternal(w, r, "failed setting organization scope")
		return
	}
	var pending sql.NullString
	err = tx.QueryRowContext(ctx, s.rebind(
		`SELECT secondary_signing_credential_id FROM webhook_subscriptions WHERE org_id = ? AND id = ?`),
		orgID, sub.ID).Scan(&pending)
	if err != nil {
		mcpInternal(w, r, "failed loading pending rotation secret")
		return
	}
	if !pending.Valid || strings.TrimSpace(pending.String) == "" {
		writeErrorEnvelope(w, r, http.StatusConflict, "webhook_signing_rotation_not_pending", "api_error", "no staged secondary signing secret is pending promotion", false, nil)
		return
	}
	now := s.nowMs()
	resUpd, err := tx.ExecContext(ctx, s.rebind(`
		UPDATE webhook_subscriptions
		SET signing_secret_credential_id = secondary_signing_credential_id,
			secondary_signing_credential_id = NULL,
			version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ? AND secondary_signing_credential_id IS NOT NULL`),
		now, orgID, sub.ID, expectedVer)
	if err != nil {
		mcpInternal(w, r, "failed promoting signing secret")
		return
	}
	if affected, _ := resUpd.RowsAffected(); affected == 0 {
		_ = tx.Rollback()
		fresh, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, sub.ID)
		if !ok {
			return
		}
		writeOptimisticConflict(w, r, fresh.Version, fresh)
		return
	}
	if err := s.appendMCPAuditTx(r, tx, orgID, sc.Actor.PrincipalID, "webhook.signing_secret_promoted", "webhook_subscription", sub.ID, map[string]any{
		"signing_credential_id": pending.String,
	}); err != nil {
		mcpInternal(w, r, "failed recording promotion audit event")
		return
	}
	if err := tx.Commit(); err != nil {
		mcpInternal(w, r, "failed committing signing secret promotion")
		return
	}
	updated, ok := s.loadWebhookSubscriptionOr404(w, r, orgID, sub.ID)
	if !ok {
		return
	}
	w.Header().Set("ETag", FormatETag(updated.Version))
	writeJSON(w, http.StatusOK, updated)
}

type notificationChannelResource struct {
	Channel       notification.Channel `json:"channel"`
	Configured    bool                 `json:"configured"`
	CredentialRef *string              `json:"credential_ref"`
}

// handleListNotificationChannels projects channel configurability
// from caller preferences and webhook subscriptions. No channel
// secret material exists in the frozen schema for email/telegram
// (no smtp/telegram config table among the 129), so credential_ref
// is always null here: tokens are vault-sealed and resolved only by
// the sink layer through injected token functions (DEV-0090-A).
func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	orgID, ok := s.resolveTargetOrgID(w, r, sc)
	if !ok {
		return
	}
	if !s.authorize(w, r, sc, rbac.ActionSessionSelf, rbac.TargetScope{OrgID: orgID, IsCollectionList: true}) {
		return
	}
	var prefs notification.Preferences
	var subscriptions int
	err := s.withOrgReadTx(r.Context(), orgID, func(q adminDBQuerier) error {
		var found bool
		var err error
		prefs, found, err = s.notificationStore().GetPreferences(r.Context(), q, orgID, sc.Actor.PrincipalID)
		if err != nil {
			return err
		}
		if !found {
			prefs = notification.DefaultPreferences(orgID, sc.Actor.PrincipalID)
		}
		return q.QueryRowContext(r.Context(), s.rebind(
			`SELECT COUNT(*) FROM webhook_subscriptions WHERE org_id = ?`), orgID).Scan(&subscriptions)
	})
	if err != nil {
		mcpInternal(w, r, "failed loading notification channels")
		return
	}
	configured := func(channel notification.Channel) bool {
		if prefs.ChannelsMatrix == nil {
			return false
		}
		for _, enabled := range prefs.ChannelsMatrix[channel] {
			if enabled {
				return true
			}
		}
		return false
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"channels": []notificationChannelResource{
			{Channel: notification.ChannelInApp, Configured: true},
			{Channel: notification.ChannelEmail, Configured: configured(notification.ChannelEmail)},
			{Channel: notification.ChannelTelegram, Configured: configured(notification.ChannelTelegram)},
			{Channel: notification.ChannelWebhook, Configured: subscriptions > 0},
		},
		"webhook_subscription_count": subscriptions,
	})
}
