// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func testChatOpsEvent() ChatOpsEvent {
	return ChatOpsEvent{
		Severity:          SeverityHigh,
		Title:             "Circuit breaker opened",
		Text:              "provider payments degraded",
		DeepLink:          "/admin/overview",
		CorrelationKey:    "cb:payments:open",
		ApprovalRequestID: "apr_0123456789abcdef0123456789",
		VirtualKeyID:      "vk_0123456789abcdef0123456789ab",
		BindingHash:       strings.Repeat("a", 64),
		RequesterLabel:    "requester@example.com",
		ToolLabel:         "prod_db__execute_migration",
	}
}

type recordingDoer struct {
	status int
	body   string
	last   *http.Request
	raw    []byte
}

func (r *recordingDoer) Do(req *http.Request) (*http.Response, error) {
	r.last = req
	if req.Body != nil {
		r.raw, _ = io.ReadAll(req.Body)
	}
	status := r.status
	if status == 0 {
		status = 200
	}
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(r.body)),
	}, nil
}

func TestDeterministicDedupKeyStableAndScoped(t *testing.T) {
	a := DeterministicDedupKey("org_1", "cb:payments:open")
	b := DeterministicDedupKey("org_1", "cb:payments:open")
	c := DeterministicDedupKey("org_2", "cb:payments:open")
	if a == "" || a != b {
		t.Fatalf("dedup key not stable: %q %q", a, b)
	}
	if a == c {
		t.Fatalf("dedup key must differ across orgs: %q", a)
	}
	if len(a) > 64 {
		t.Fatalf("dedup key too long: %d", len(a))
	}
}

func TestSlackBlockKitButtonsCarryBinding(t *testing.T) {
	raw, err := SlackBlockKitMessage(testChatOpsEvent())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var msg struct {
		Blocks []struct {
			Type     string `json:"type"`
			Elements []struct {
				Type  string `json:"type"`
				Value string `json:"value"`
				URL   string `json:"url"`
			} `json:"elements"`
			Text *struct {
				Text string `json:"text"`
			} `json:"text"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	foundApprove, foundDeepLink := false, false
	for _, block := range msg.Blocks {
		for _, el := range block.Elements {
			if el.Value != "" {
				var v map[string]string
				if err := json.Unmarshal([]byte(el.Value), &v); err == nil {
					if v["action"] == "APPROVE" && v["approval_request_id"] != "" && v["binding_hash"] == strings.Repeat("a", 64) {
						foundApprove = true
					}
				}
			}
			if el.URL == "/admin/overview" {
				foundDeepLink = true
			}
		}
	}
	if !foundApprove {
		t.Fatalf("approve button with binding missing: %s", raw)
	}
	if !foundDeepLink {
		t.Fatalf("console deep link missing: %s", raw)
	}
}

func TestSlackDecidedMessageHasNoButtons(t *testing.T) {
	raw, err := SlackBlockKitDecidedMessage(testChatOpsEvent(), "APPROVE", "reviewer@example.com")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	s := string(raw)
	if strings.Contains(s, "\"type\":\"button\"") {
		t.Fatalf("decided message must not carry buttons: %s", s)
	}
	if !strings.Contains(s, "reviewer@example.com") {
		t.Fatalf("decided message must attribute approver: %s", s)
	}
}

func TestTeamsAdaptiveCardCarriesSubmitData(t *testing.T) {
	raw, err := TeamsAdaptiveCard(testChatOpsEvent())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var card struct {
		Type    string `json:"type"`
		Body    []any  `json:"body"`
		Actions []struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
			URL  string         `json:"url"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
	if card.Type != "AdaptiveCard" || len(card.Body) == 0 {
		t.Fatalf("not an adaptive card: %s", raw)
	}
	foundSubmit := false
	for _, a := range card.Actions {
		if a.Type == "Action.Submit" && a.Data["approval_request_id"] != nil {
			foundSubmit = true
		}
	}
	if !foundSubmit {
		t.Fatalf("submit action missing: %s", raw)
	}
}

func TestDiscordEmbedAndPagerDutyDedupLifecycle(t *testing.T) {
	ev := testChatOpsEvent()
	raw, err := DiscordMessage(ev)
	if err != nil {
		t.Fatalf("discord: %v", err)
	}
	var disc struct {
		Embeds []struct {
			Title string `json:"title"`
		} `json:"embeds"`
		Components []struct {
			Components []struct {
				CustomID string `json:"custom_id"`
			} `json:"components"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &disc); err != nil {
		t.Fatalf("discord unmarshal: %v", err)
	}
	if len(disc.Embeds) != 1 || disc.Embeds[0].Title != ev.Title {
		t.Fatalf("discord embed mismatch: %s", raw)
	}
	hasButton := false
	for _, row := range disc.Components {
		for _, c := range row.Components {
			if strings.Contains(c.CustomID, ev.ApprovalRequestID) {
				hasButton = true
			}
		}
	}
	if !hasButton {
		t.Fatalf("discord button must carry approval id: %s", raw)
	}

	trigger, err := PagerDutyEvent(PagerDutyTrigger, ev)
	if err != nil {
		t.Fatalf("pd trigger: %v", err)
	}
	resolve, err := PagerDutyEvent(PagerDutyResolve, ev)
	if err != nil {
		t.Fatalf("pd resolve: %v", err)
	}
	extract := func(b []byte) (string, string) {
		var payload struct {
			EventAction string `json:"event_action"`
			DedupKey    string `json:"dedup_key"`
		}
		if err := json.Unmarshal(b, &payload); err != nil {
			t.Fatalf("pd unmarshal: %v", err)
		}
		return payload.EventAction, payload.DedupKey
	}
	ta, tk := extract(trigger)
	ra, rk := extract(resolve)
	if ta != "trigger" || ra != "resolve" || tk == "" || tk != rk {
		t.Fatalf("pd lifecycle mismatch: trigger=%s/%s resolve=%s/%s", ta, tk, ra, rk)
	}
}

func TestOpsgenieJiraServiceNowPayloads(t *testing.T) {
	ev := testChatOpsEvent()
	og, err := OpsgenieAlert(ev)
	if err != nil {
		t.Fatalf("opsgenie: %v", err)
	}
	var ogm struct {
		Message string `json:"message"`
		Alias   string `json:"alias"`
	}
	if err := json.Unmarshal(og, &ogm); err != nil || ogm.Alias == "" || ogm.Message == "" {
		t.Fatalf("opsgenie mismatch: %s %v", og, err)
	}
	jira, err := JiraIssue(ev, "SEC")
	if err != nil {
		t.Fatalf("jira: %v", err)
	}
	if !strings.Contains(string(jira), `"key":"SEC"`) {
		t.Fatalf("jira project missing: %s", jira)
	}
	sn, err := ServiceNowIncident(ev)
	if err != nil {
		t.Fatalf("servicenow: %v", err)
	}
	var snm struct {
		CorrelationID string `json:"correlation_id"`
	}
	if err := json.Unmarshal(sn, &snm); err != nil || snm.CorrelationID == "" {
		t.Fatalf("servicenow correlation missing: %s %v", sn, err)
	}
}

func TestChatOpsSenderUsesEndpointFuncAndFailsClosed(t *testing.T) {
	ev := testChatOpsEvent()
	rec := &recordingDoer{status: 200}
	unwired := ChatOpsSender{Provider: ChatOpsSlack}
	if err := unwired.Send(context.Background(), ev, ChatOpsBuildOptions{}); !errors.Is(err, ErrChatOpsNotConfigured) {
		t.Fatalf("unwired sender must fail closed, got %v", err)
	}
	sender := ChatOpsSender{
		Provider: ChatOpsSlack,
		HTTP:     rec,
		EndpointFunc: func(ctx context.Context) (string, func(), error) {
			return "https://hooks.example.test/secret-path", func() {}, nil
		},
	}
	if err := sender.Send(context.Background(), ev, ChatOpsBuildOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if rec.last == nil || !strings.Contains(string(rec.raw), "Block Kit") && !strings.Contains(string(rec.raw), "blocks") {
		t.Fatalf("sender did not post slack payload: %v", rec.last)
	}
	// Non-2xx must surface without leaking the secret endpoint.
	rec2 := &recordingDoer{status: 500}
	sender.HTTP = rec2
	err := sender.Send(context.Background(), ev, ChatOpsBuildOptions{})
	if err == nil {
		t.Fatalf("500 must error")
	}
	if strings.Contains(err.Error(), "secret-path") {
		t.Fatalf("error leaks endpoint secret: %v", err)
	}
}

func TestDiscordCustomIDOverflowFailsClosed(t *testing.T) {
	ev := testChatOpsEvent()
	ev.ApprovalRequestID = strings.Repeat("x", 80)
	if _, err := DiscordMessage(ev); err == nil {
		t.Fatalf("oversize approval id must error instead of truncating silently")
	}
}

func TestChatOpsBuildersRejectInvalidInput(t *testing.T) {
	ev := testChatOpsEvent()
	ev.Severity = "BOGUS"
	if _, err := SlackBlockKitMessage(ev); err == nil {
		t.Fatalf("invalid severity must be rejected")
	}
	ev2 := testChatOpsEvent()
	ev2.Title = strings.Repeat("x", 5000)
	if _, err := SlackBlockKitMessage(ev2); err == nil {
		t.Fatalf("oversize title must be rejected")
	}
	if _, err := BuildChatOpsPayload(ChatOpsProvider("carrier-pigeon"), testChatOpsEvent(), ChatOpsBuildOptions{}); err == nil {
		t.Fatalf("unknown provider must be rejected")
	}
}
