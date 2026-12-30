// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ChatOpsProvider names a signed first-party NOTIFICATION_SINK
// connector (FEAT-115). Providers are deliberately distinct from the
// frozen preferences Channel enum: channel-matrix routing stays
// in_app/email/telegram/webhook (TP-IMP-0090), while ChatOps endpoints
// are per-template outbound integrations.
type ChatOpsProvider string

const (
	ChatOpsSlack      ChatOpsProvider = "slack"
	ChatOpsTeams      ChatOpsProvider = "teams"
	ChatOpsDiscord    ChatOpsProvider = "discord"
	ChatOpsPagerDuty  ChatOpsProvider = "pagerduty"
	ChatOpsOpsgenie   ChatOpsProvider = "opsgenie"
	ChatOpsJira       ChatOpsProvider = "jira"
	ChatOpsServiceNow ChatOpsProvider = "servicenow"
)

func (p ChatOpsProvider) Valid() bool {
	switch p {
	case ChatOpsSlack, ChatOpsTeams, ChatOpsDiscord, ChatOpsPagerDuty,
		ChatOpsOpsgenie, ChatOpsJira, ChatOpsServiceNow:
		return true
	}
	return false
}

// ValidHITL reports whether the provider carries interactive
// approval callbacks (FEAT-115, target provider enum).
func (p ChatOpsProvider) ValidHITL() bool {
	switch p {
	case ChatOpsSlack, ChatOpsTeams, ChatOpsDiscord:
		return true
	}
	return false
}

var (
	// ErrChatOpsNotConfigured fails closed when a sender lacks its
	// endpoint, key, or HTTP transport wiring.
	ErrChatOpsNotConfigured = errors.New("notification: chatops sender not configured")
	// ErrInvalidChatOps marks malformed ChatOps input.
	ErrInvalidChatOps = errors.New("notification: invalid chatops event")
)

const (
	maxChatOpsTitleRunes = 512
	maxChatOpsTextRunes  = 4096
)

// ChatOpsMetric is one labeled metric rendered on native cards.
type ChatOpsMetric struct {
	Name  string
	Value string
}

// ChatOpsEvent is the provider-neutral incident/approval payload.
// Approval fields are present only for SM-06/Four-Eyes HITL cards;
// BindingHash is the stored approval binding digest echoed so the
// callback can reject stale cards before the authoritative compare.
type ChatOpsEvent struct {
	OrgID             string
	Severity          Severity
	Title             string
	Text              string
	DeepLink          string
	CorrelationKey    string
	ApprovalRequestID string
	VirtualKeyID      string
	BindingHash       string
	RequesterLabel    string
	ToolLabel         string
	Metrics           []ChatOpsMetric
}

// callbackValue is the interactive button payload. It carries no
// secret material: the approval id, key id, binding digest, and the
// intended decision. Authority comes from signature verification
// plus the OIDC-linked principal, never from this echo alone.
type callbackValue struct {
	ApprovalRequestID string `json:"approval_request_id"`
	VirtualKeyID      string `json:"virtual_key_id,omitempty"`
	BindingHash       string `json:"binding_hash,omitempty"`
	Action            string `json:"action"`
}

func (ev ChatOpsEvent) hasHITL() bool {
	return strings.TrimSpace(ev.ApprovalRequestID) != ""
}

func validateChatOpsEvent(ev ChatOpsEvent) error {
	if !ev.Severity.Valid() {
		return fmt.Errorf("%w: severity must be INFO, WARNING, HIGH, or CRITICAL", ErrInvalidChatOps)
	}
	if strings.TrimSpace(ev.Title) == "" || len([]rune(ev.Title)) > maxChatOpsTitleRunes {
		return fmt.Errorf("%w: title required and <= %d runes", ErrInvalidChatOps, maxChatOpsTitleRunes)
	}
	if len([]rune(ev.Text)) > maxChatOpsTextRunes {
		return fmt.Errorf("%w: text <= %d runes", ErrInvalidChatOps, maxChatOpsTextRunes)
	}
	if len(ev.DeepLink) > 256 || !validDeepLinkPath(ev.DeepLink) {
		return fmt.Errorf("%w: deep_link_path must be a relative path starting with /", ErrInvalidChatOps)
	}
	if len(ev.CorrelationKey) > 128 {
		return fmt.Errorf("%w: correlation_key <= 128 chars", ErrInvalidChatOps)
	}
	return nil
}

// DeterministicDedupKey derives the stable paging correlation key
// (AC-115-01): identical (org, correlation) inputs always yield the
// same dedup_key so trigger and auto-resolve pair up, while distinct
// orgs never collide.
func DeterministicDedupKey(orgID, correlationKey string) string {
	sum := sha256.Sum256([]byte(orgID + "\x00" + correlationKey))
	return "tp-" + hex.EncodeToString(sum[:])[:32]
}

func dedupKey(ev ChatOpsEvent) string {
	if ev.CorrelationKey != "" {
		return DeterministicDedupKey(ev.OrgID, ev.CorrelationKey)
	}
	return DeterministicDedupKey(ev.OrgID, ev.Title)
}

func marshalChatOps(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: encode payload: %v", ErrInvalidChatOps, err)
	}
	return raw, nil
}

func severityColor(sev Severity) int {
	switch sev {
	case SeverityCritical:
		return 0xB3261E
	case SeverityHigh:
		return 0xE8710A
	case SeverityWarning:
		return 0xB54708
	default:
		return 0x1F6FEB
	}
}

func severityEmoji(sev Severity) string {
	switch sev {
	case SeverityCritical:
		return ":rotating_light:"
	case SeverityHigh:
		return ":warning:"
	case SeverityWarning:
		return ":bell:"
	default:
		return ":information_source:"
	}
}

// SlackBlockKitMessage renders a Block Kit card. HITL events carry
// Approve/Deny buttons whose values echo the binding digest; every
// card carries the --admin-listen Console deep link so approvals
// remain possible with zero public inbound ports (BR-115-03).
func SlackBlockKitMessage(ev ChatOpsEvent) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	header := map[string]any{
		"type": "header",
		"text": map[string]any{
			"type": "plain_text",
			"text": truncateRunes(severityEmoji(ev.Severity)+" "+ev.Title, 150),
		},
	}
	blocks := []any{header}
	fields := []any{}
	if ev.ToolLabel != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": "*Tool:*\n" + ev.ToolLabel})
	}
	if ev.RequesterLabel != "" {
		fields = append(fields, map[string]any{"type": "mrkdwn", "text": "*Requester:*\n" + ev.RequesterLabel})
	}
	for _, m := range ev.Metrics {
		fields = append(fields, map[string]any{
			"type": "mrkdwn",
			"text": "*" + m.Name + ":*\n" + m.Value,
		})
	}
	if len(fields) > 0 {
		blocks = append(blocks, map[string]any{"type": "section", "fields": fields})
	}
	if ev.Text != "" {
		blocks = append(blocks, map[string]any{
			"type": "section",
			"text": map[string]any{"type": "mrkdwn", "text": ev.Text},
		})
	}
	actions := []any{}
	if ev.DeepLink != "" {
		actions = append(actions, map[string]any{
			"type": "button",
			"text": map[string]any{"type": "plain_text", "text": "Open in Console"},
			"url":  ev.DeepLink,
		})
	}
	if ev.hasHITL() {
		for _, decision := range []string{"APPROVE", "DENY"} {
			value, _ := json.Marshal(callbackValue{
				ApprovalRequestID: ev.ApprovalRequestID,
				VirtualKeyID:      ev.VirtualKeyID,
				BindingHash:       ev.BindingHash,
				Action:            decision,
			})
			label := "Approve"
			style := "primary"
			if decision == "DENY" {
				label = "Deny"
				style = "danger"
			}
			button := map[string]any{
				"type":  "button",
				"text":  map[string]any{"type": "plain_text", "text": label},
				"value": string(value),
				"style": style,
			}
			if decision == "APPROVE" {
				button["action_id"] = "tp_hitl_approve"
			} else {
				button["action_id"] = "tp_hitl_deny"
			}
			actions = append(actions, button)
		}
	}
	if len(actions) > 0 {
		blocks = append(blocks, map[string]any{"type": "actions", "elements": actions})
	}
	return marshalChatOps(map[string]any{"blocks": blocks})
}

// SlackBlockKitDecidedMessage renders the in-place card update after
// a verified decision (BR-115-03): buttons are gone, the decider is
// attributed by linked principal label, duplicates cannot click.
func SlackBlockKitDecidedMessage(ev ChatOpsEvent, decision, approverLabel string) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	verdict := "Approved"
	if decision != "APPROVE" {
		verdict = "Denied"
	}
	text := "*" + verdict + "* by " + approverLabel
	if ev.RequesterLabel != "" {
		text += " (requested by " + ev.RequesterLabel + ")"
	}
	return marshalChatOps(map[string]any{
		"blocks": []any{
			map[string]any{
				"type": "header",
				"text": map[string]any{
					"type": "plain_text",
					"text": truncateRunes(ev.Title, 150),
				},
			},
			map[string]any{
				"type": "section",
				"text": map[string]any{"type": "mrkdwn", "text": text},
			},
		},
	})
}

// TeamsAdaptiveCard renders an Adaptive Cards v1.5 payload. HITL
// decisions ride Action.Submit data (echoed back to the webhook);
// the deep link uses Action.OpenUrl for the zero-inbound fallback.
func TeamsAdaptiveCard(ev ChatOpsEvent) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	body := []any{
		map[string]any{
			"type":   "TextBlock",
			"text":   severityEmoji(ev.Severity) + " " + ev.Title,
			"weight": "Bolder",
			"size":   "Medium",
			"wrap":   true,
		},
	}
	if ev.Text != "" {
		body = append(body, map[string]any{
			"type": "TextBlock", "text": ev.Text, "wrap": true,
		})
	}
	facts := []any{}
	if ev.ToolLabel != "" {
		facts = append(facts, map[string]any{"title": "Tool", "value": ev.ToolLabel})
	}
	if ev.RequesterLabel != "" {
		facts = append(facts, map[string]any{"title": "Requester", "value": ev.RequesterLabel})
	}
	for _, m := range ev.Metrics {
		facts = append(facts, map[string]any{"title": m.Name, "value": m.Value})
	}
	if len(facts) > 0 {
		body = append(body, map[string]any{"type": "FactSet", "facts": facts})
	}
	actions := []any{}
	if ev.DeepLink != "" {
		actions = append(actions, map[string]any{
			"type": "Action.OpenUrl", "title": "Open in Console", "url": ev.DeepLink,
		})
	}
	if ev.hasHITL() {
		for _, decision := range []string{"APPROVE", "DENY"} {
			label := "Approve"
			if decision == "DENY" {
				label = "Deny"
			}
			actions = append(actions, map[string]any{
				"type":  "Action.Submit",
				"title": label,
				"data": map[string]any{
					"approval_request_id": ev.ApprovalRequestID,
					"virtual_key_id":      ev.VirtualKeyID,
					"binding_hash":        ev.BindingHash,
					"action":              decision,
				},
			})
		}
	}
	return marshalChatOps(map[string]any{
		"type":    "AdaptiveCard",
		"version": "1.5",
		"body":    body,
		"actions": actions,
	})
}

// DiscordMessage renders a chat-input webhook payload with one
// embed and (for HITL events) a button row. Discord custom_id is
// capped at 100 chars, so it carries approval id + action + the
// first 32 hex chars of the binding digest (truncated-but-bound;
// the callback compares the prefix against the stored digest).
// IDs that cannot fit fail closed instead of truncating silently.
func DiscordMessage(ev ChatOpsEvent) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	fields := []any{}
	for _, m := range ev.Metrics {
		fields = append(fields, map[string]any{
			"name": m.Name, "value": truncateRunes(m.Value, 1024), "inline": true,
		})
	}
	embed := map[string]any{
		"title":       truncateRunes(ev.Title, 256),
		"description": truncateRunes(ev.Text, 4096),
		"color":       severityColor(ev.Severity),
	}
	if len(fields) > 0 {
		embed["fields"] = fields
	}
	if ev.DeepLink != "" {
		embed["url"] = ev.DeepLink
	}
	payload := map[string]any{"embeds": []any{embed}}
	if ev.hasHITL() {
		buttons := []any{}
		for _, decision := range []struct{ id, label, style string }{
			{"approve", "Approve", "success"},
			{"deny", "Deny", "danger"},
		} {
			hashPart := ev.BindingHash
			if len(hashPart) > 32 {
				hashPart = hashPart[:32]
			}
			customID := "tp_hitl:" + decision.id + ":" + ev.ApprovalRequestID + ":" + hashPart
			if ev.BindingHash == "" {
				customID = "tp_hitl:" + decision.id + ":" + ev.ApprovalRequestID
			}
			if len(customID) > 100 {
				return nil, fmt.Errorf("%w: discord custom_id exceeds 100 chars for approval %q", ErrInvalidChatOps, ev.ApprovalRequestID)
			}
			buttons = append(buttons, map[string]any{
				"type":      2,
				"style":     decision.style,
				"label":     decision.label,
				"custom_id": customID,
			})
		}
		payload["components"] = []any{
			map[string]any{"type": 1, "components": buttons},
		}
	}
	return marshalChatOps(payload)
}

// PagerDutyAction is the Events API v2 lifecycle verb.
type PagerDutyAction string

const (
	PagerDutyTrigger PagerDutyAction = "trigger"
	PagerDutyResolve PagerDutyAction = "resolve"
)

// PagerDutyEvent renders an Events v2 payload (routing_key is added
// by the sender; it is never part of the event body). Trigger and
// resolve for one incident share dedup_key (AC-115-01).
func PagerDutyEvent(action PagerDutyAction, ev ChatOpsEvent) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	if action != PagerDutyTrigger && action != PagerDutyResolve {
		return nil, fmt.Errorf("%w: action must be trigger or resolve", ErrInvalidChatOps)
	}
	severity := "info"
	switch ev.Severity {
	case SeverityCritical:
		severity = "critical"
	case SeverityHigh:
		severity = "error"
	case SeverityWarning:
		severity = "warning"
	}
	details := map[string]any{
		"correlation_key": ev.CorrelationKey,
		"deep_link":       ev.DeepLink,
	}
	if ev.ApprovalRequestID != "" {
		details["approval_request_id"] = ev.ApprovalRequestID
	}
	return marshalChatOps(map[string]any{
		"event_action": string(action),
		"dedup_key":    dedupKey(ev),
		"payload": map[string]any{
			"summary":        ev.Title,
			"severity":       severity,
			"source":         "tanpopo",
			"custom_details": details,
		},
	})
}

// OpsgenieAlert renders an Opsgenie create-alert payload. The alias
// is the deterministic dedup key, so repeat firings update the same
// alert instead of paging twice.
func OpsgenieAlert(ev ChatOpsEvent) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	priority := "P4"
	switch ev.Severity {
	case SeverityCritical:
		priority = "P1"
	case SeverityHigh:
		priority = "P2"
	case SeverityWarning:
		priority = "P3"
	}
	return marshalChatOps(map[string]any{
		"message":  ev.Title,
		"alias":    dedupKey(ev),
		"priority": priority,
		"body":     ev.Text,
	})
}

// JiraIssue renders a Jira create-issue payload. Callers supply the
// project key; the idempotency key header value is DedupKey below.
func JiraIssue(ev ChatOpsEvent, projectKey string) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	if strings.TrimSpace(projectKey) == "" || len(projectKey) > 16 {
		return nil, fmt.Errorf("%w: jira project key required and <= 16 chars", ErrInvalidChatOps)
	}
	description := ev.Text
	if ev.DeepLink != "" {
		description += "\n\nConsole: " + ev.DeepLink
	}
	return marshalChatOps(map[string]any{
		"fields": map[string]any{
			"project":     map[string]any{"key": projectKey},
			"summary":     truncateRunes(ev.Title, 255),
			"issuetype":   map[string]any{"name": "Task"},
			"description": description,
			"labels":      []string{"tanpopo", strings.ToLower(string(ev.Severity))},
		},
	})
}

// ServiceNowIncident renders a ServiceNow incident creation payload
// keyed by correlation_id for idempotent updates.
func ServiceNowIncident(ev ChatOpsEvent) ([]byte, error) {
	if err := validateChatOpsEvent(ev); err != nil {
		return nil, err
	}
	urgency, impact := "3", "3"
	switch ev.Severity {
	case SeverityCritical:
		urgency, impact = "1", "1"
	case SeverityHigh:
		urgency, impact = "2", "2"
	case SeverityWarning:
		urgency, impact = "3", "3"
	}
	return marshalChatOps(map[string]any{
		"short_description": truncateRunes(ev.Title, 160),
		"description":       ev.Text,
		"urgency":           urgency,
		"impact":            impact,
		"correlation_id":    dedupKey(ev),
	})
}

// ChatOpsBuildOptions carries provider-specific build inputs that
// are not part of the provider-neutral event.
type ChatOpsBuildOptions struct {
	PagerDutyAction PagerDutyAction // trigger/resolve for pagerduty
	JiraProjectKey  string          // required for jira
}

// BuildChatOpsPayload renders the native payload for one provider.
func BuildChatOpsPayload(provider ChatOpsProvider, ev ChatOpsEvent, opts ChatOpsBuildOptions) ([]byte, error) {
	switch provider {
	case ChatOpsSlack:
		return SlackBlockKitMessage(ev)
	case ChatOpsTeams:
		return TeamsAdaptiveCard(ev)
	case ChatOpsDiscord:
		return DiscordMessage(ev)
	case ChatOpsPagerDuty:
		action := opts.PagerDutyAction
		if action == "" {
			action = PagerDutyTrigger
		}
		return PagerDutyEvent(action, ev)
	case ChatOpsOpsgenie:
		return OpsgenieAlert(ev)
	case ChatOpsJira:
		return JiraIssue(ev, opts.JiraProjectKey)
	case ChatOpsServiceNow:
		return ServiceNowIncident(ev)
	}
	return nil, fmt.Errorf("%w: unknown chatops provider %q", ErrInvalidChatOps, provider)
}

// EndpointFunc resolves a secret-bearing endpoint (webhook URL,
// routing key target) plus its zeroizer. Values are never logged.
type EndpointFunc func(ctx context.Context) (string, func(), error)

// ChatOpsSender delivers rendered ChatOps payloads over an injected
// SSRF-guarded transport. Unwired senders fail closed.
type ChatOpsSender struct {
	Provider     ChatOpsProvider
	EndpointFunc EndpointFunc
	KeyFunc      EndpointFunc // optional auth header value (PD routing key, Opsgenie API key)
	HTTP         HTTPDoer
}

// Send renders and posts one event. Non-2xx responses are errors;
// the secret endpoint/key never appear in error strings.
func (s ChatOpsSender) Send(ctx context.Context, ev ChatOpsEvent, opts ChatOpsBuildOptions) error {
	if !s.Provider.Valid() || s.EndpointFunc == nil || s.HTTP == nil {
		return ErrChatOpsNotConfigured
	}
	payload, err := BuildChatOpsPayload(s.Provider, ev, opts)
	if err != nil {
		return err
	}
	endpoint, zero1, err := s.EndpointFunc(ctx)
	if err != nil {
		return fmt.Errorf("notification: chatops endpoint unavailable: %w", err)
	}
	if zero1 == nil {
		zero1 = func() {}
	}
	defer zero1()
	if strings.TrimSpace(endpoint) == "" {
		return ErrChatOpsNotConfigured
	}
	var key string
	var zero2 func() = func() {}
	if s.KeyFunc != nil {
		key, zero2, err = s.KeyFunc(ctx)
		if err != nil {
			return fmt.Errorf("notification: chatops credential unavailable: %w", err)
		}
		if zero2 == nil {
			zero2 = func() {}
		}
	}
	defer func() {
		zero2()
		clearString(&key)
		clearString(&endpoint)
	}()
	body := payload
	if s.Provider == ChatOpsPagerDuty {
		body, err = injectPagerDutyRoutingKey(payload, key)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return sanitizeEndpointError("notification: chatops build request failed", err, endpoint, key)
	}
	req.Header.Set("Content-Type", "application/json")
	switch s.Provider {
	case ChatOpsPagerDuty:
		// Routing key rides the body per Events v2; no header needed.
	case ChatOpsOpsgenie:
		req.Header.Set("Authorization", "GenieKey "+key)
	case ChatOpsJira, ChatOpsServiceNow:
		if key != "" {
			req.Header.Set("Authorization", key)
		}
	}
	req.Header.Set("X-Tanpopo-Dedup-Key", dedupKey(ev))
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return sanitizeEndpointError("notification: chatops transport failure", err, endpoint, key)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notification: chatops %s returned status %d", s.Provider, resp.StatusCode)
	}
	return nil
}

func injectPagerDutyRoutingKey(payload []byte, routingKey string) ([]byte, error) {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return nil, fmt.Errorf("%w: pager-duty payload re-encode: %v", ErrInvalidChatOps, err)
	}
	obj["routing_key"] = routingKey
	return marshalChatOps(obj)
}

// sanitizeEndpointError renders a transport failure without ever
// formatting the secret endpoint or credential (same discipline as
// sanitizeTransportError in telegram.go).
func sanitizeEndpointError(prefix string, err error, secrets ...string) error {
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	return errors.New(prefix + ": " + msg)
}
