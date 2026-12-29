// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSupportedEventTypesCatalog(t *testing.T) {
	types := SupportedEventTypes()
	if len(types) < 30 {
		t.Fatalf("catalog has %d types; want >= 30", len(types))
	}
	for _, legacy := range []string{"budget.threshold", "mcp.approval.pending", "extension.quarantined", "kill_switch.triggered"} {
		if !IsSupportedEventType(legacy) {
			t.Fatalf("legacy event %q missing from catalog", legacy)
		}
	}
	if IsSupportedEventType("not.a.real.event") {
		t.Fatal("unknown event must not be supported")
	}
}

func TestSignDualHeaderAndVerify(t *testing.T) {
	body := []byte(`{"ok":true}`)
	header := SignDualHeader([]byte("primary"), []byte("secondary"), 1_800_000_000, body)
	if !strings.HasPrefix(header, "t=1800000000,v1=") || !strings.Contains(header, ",v2=") {
		t.Fatalf("header = %q; want t=,v1=,v2= dual format", header)
	}
	if !VerifySignatureHeader(header, []byte("primary"), 1_800_000_000, body) {
		t.Fatal("v1 signature must verify with primary secret")
	}
	if !VerifySignatureHeader(header, []byte("secondary"), 1_800_000_000, body) {
		t.Fatal("v2 signature must verify with secondary secret")
	}
	if VerifySignatureHeader(header, []byte("wrong"), 1_800_000_000, body) {
		t.Fatal("wrong secret must not verify")
	}
	single := SignDualHeader([]byte("primary"), nil, 1_800_000_000, body)
	if strings.Contains(single, "v2=") {
		t.Fatalf("single-secret header must omit v2: %q", single)
	}
}

// AC-114-02: DEAD_LETTERED -> REPLAYED -> DELIVERED_ACKED preserving
// the identical original event_id, and replay is idempotent.
func TestReplayDeadLetterPreservesEventIDAndIsIdempotent(t *testing.T) {
	db := openWebhookDB(t)
	insertSubscription(t, db, "https://hooks.example.test/path", false, `[]`)
	if _, err := db.Exec(`INSERT INTO webhook_deliveries
		(id,org_id,subscription_id,event_id,event_type,payload_json,attempt_count,status,next_attempt_at_ms,created_at_ms)
		VALUES ('whk_dead','org_test','whk_test','evt_original','budget.threshold','{}',8,'DEAD_LETTER',1,1)`); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{DB: db, Unseal: func(context.Context, string, string) ([]byte, func(), error) {
		return []byte("k"), func() {}, nil
	}, Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	status, err := d.ReplayDelivery(context.Background(), "org_test", "whk_test", "whk_dead")
	if err != nil || status != StatusReplayed {
		t.Fatalf("replay = %q, %v; want REPLAYED", status, err)
	}
	var gotStatus, gotEvent string
	var attempts int
	if err := db.QueryRow(`SELECT status,event_id,attempt_count FROM webhook_deliveries WHERE id='whk_dead'`).Scan(&gotStatus, &gotEvent, &attempts); err != nil {
		t.Fatal(err)
	}
	if gotStatus != StatusReplayed || gotEvent != "evt_original" || attempts != 0 {
		t.Fatalf("after replay: status=%s event_id=%s attempts=%d; want REPLAYED/evt_original/0", gotStatus, gotEvent, attempts)
	}
	// Idempotent second replay: state unchanged, no error.
	status, err = d.ReplayDelivery(context.Background(), "org_test", "whk_test", "whk_dead")
	if err != nil || status != StatusReplayed {
		t.Fatalf("second replay = %q, %v; want REPLAYED unchanged", status, err)
	}
	if _, err := d.ReplayDelivery(context.Background(), "org_test", "whk_test", "whk_missing"); !errors.Is(err, ErrDeliveryNotFound) {
		t.Fatalf("missing replay error = %v; want ErrDeliveryNotFound", err)
	}
}

func TestReplayDisabledSubscriptionFailsClosed(t *testing.T) {
	db := openWebhookDB(t)
	insertSubscription(t, db, "https://hooks.example.test/path", false, `[]`)
	if _, err := db.Exec(`INSERT INTO webhook_deliveries
		(id,org_id,subscription_id,event_id,event_type,payload_json,attempt_count,status,next_attempt_at_ms,created_at_ms)
		VALUES ('whk_dead','org_test','whk_test','evt_x','budget.threshold','{}',8,'DEAD_LETTER',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE webhook_subscriptions SET enabled=0 WHERE id='whk_test'`); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{DB: db, Unseal: func(context.Context, string, string) ([]byte, func(), error) {
		return []byte("k"), func() {}, nil
	}, Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ReplayDelivery(context.Background(), "org_test", "whk_test", "whk_dead"); !errors.Is(err, ErrSubscriptionDisabled) {
		t.Fatalf("disabled replay error = %v; want ErrSubscriptionDisabled", err)
	}
}

// AC-114-02: replays redeliver through the worker to DELIVERED with
// the original event_id and a redacted response snippet.
func TestReplayRedeliversEndToEnd(t *testing.T) {
	db := openWebhookDB(t)
	var mu sync.Mutex
	var gotSignature, gotTimestamp string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody = append([]byte(nil), body...)
		gotSignature = r.Header.Get("X-Tanpopo-Signature-256")
		gotTimestamp = r.Header.Get("X-Tanpopo-Timestamp")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"received"}`))
	}))
	defer srv.Close()
	target := strings.Replace(srv.URL, "127.0.0.1", "hooks.test", 1)
	insertSubscription(t, db, target, true, `["127.0.0.0/8"]`)
	if _, err := db.Exec(`INSERT INTO webhook_deliveries
		(id,org_id,subscription_id,event_id,event_type,payload_json,attempt_count,status,next_attempt_at_ms,created_at_ms)
		VALUES ('whk_dead','org_test','whk_test','evt_original','budget.threshold','{"threshold":80}',8,'DEAD_LETTER',1,1)`); err != nil {
		t.Fatal(err)
	}
	secret := []byte("replay-signing-key")
	d, err := New(Config{
		DB: db,
		Unseal: func(_ context.Context, _, credentialID string) ([]byte, func(), error) {
			if credentialID == "sec_target" {
				return []byte(target), func() {}, nil
			}
			return append([]byte(nil), secret...), func() {}, nil
		},
		Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}),
		Limits: Limits{Workers: 1, PollInterval: 2 * time.Millisecond, RequestTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ReplayDelivery(context.Background(), "org_test", "whk_test", "whk_dead"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitDelivery(t, db, statusDelivered)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var eventID, snippet string
	if err := db.QueryRow(`SELECT event_id, COALESCE(response_snippet_redacted,'') FROM webhook_deliveries WHERE id='whk_dead'`).Scan(&eventID, &snippet); err != nil {
		t.Fatal(err)
	}
	if eventID != "evt_original" {
		t.Fatalf("redelivered event_id = %q; want original evt_original", eventID)
	}
	if !strings.Contains(snippet, "received") {
		t.Fatalf("snippet = %q; want redacted receiver response", snippet)
	}
	mu.Lock()
	defer mu.Unlock()
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(gotTimestamp + "."))
	_, _ = mac.Write(gotBody)
	want := "t=" + gotTimestamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
	if gotSignature != want {
		t.Fatalf("signature = %q; want %q", gotSignature, want)
	}
}

// AC-114-01/02: dual-secret dispatch signs v1 and v2 during rotation;
// test ping is rate-limited per subscription.
func TestDualSecretDispatchAndTestPingRateLimit(t *testing.T) {
	db := openWebhookDB(t)
	var mu sync.Mutex
	var gotSignature, gotTimestamp string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBody = append([]byte(nil), body...)
		gotSignature = r.Header.Get("X-Tanpopo-Signature-256")
		gotTimestamp = r.Header.Get("X-Tanpopo-Timestamp")
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	target := strings.Replace(srv.URL, "127.0.0.1", "hooks.test", 1)
	insertSubscription(t, db, target, true, `["127.0.0.0/8"]`)
	if _, err := db.Exec(`INSERT INTO secret_credentials(id,org_id,owner_project_id,bound_audience) VALUES('sec_secondary','org_test',NULL,?)`, target); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE webhook_subscriptions SET secondary_signing_credential_id='sec_secondary' WHERE id='whk_test'`); err != nil {
		t.Fatal(err)
	}
	primary := []byte("primary-key")
	secondary := []byte("secondary-key")
	fixed := time.Unix(1_800_000_000, 0).UTC()
	d, err := New(Config{
		DB: db,
		Unseal: func(_ context.Context, _, credentialID string) ([]byte, func(), error) {
			switch credentialID {
			case "sec_target":
				return []byte(target), func() {}, nil
			case "sec_secondary":
				return append([]byte(nil), secondary...), func() {}, nil
			default:
				return append([]byte(nil), primary...), func() {}, nil
			}
		},
		Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}),
		Now:    func() time.Time { return fixed },
		Limits: Limits{Workers: 1, PollInterval: 2 * time.Millisecond, RequestTimeout: time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Enqueue(context.Background(), Event{
		ID: "evt_dual", OrgID: "org_test", Type: "budget.threshold",
		Payload: json.RawMessage(`{"threshold":80}`),
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitDelivery(t, db, statusDelivered)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	signature, timestamp, body := gotSignature, gotTimestamp, append([]byte(nil), gotBody...)
	mu.Unlock()
	if !strings.Contains(signature, ",v2=") {
		t.Fatalf("dual signature missing v2: %q", signature)
	}
	if !VerifySignatureHeader(signature, primary, fixed.Unix(), body) {
		t.Fatal("v1 must verify with primary secret")
	}
	if !VerifySignatureHeader(signature, secondary, fixed.Unix(), body) {
		t.Fatal("v2 must verify with secondary secret")
	}
	if timestamp != strconv.FormatInt(fixed.Unix(), 10) {
		t.Fatalf("timestamp header = %q", timestamp)
	}
	// Test ping: first succeeds, immediate second is rate-limited.
	if _, err := d.EnqueueTestPing(context.Background(), "org_test", "whk_test"); err != nil {
		t.Fatalf("first test ping: %v", err)
	}
	if _, err := d.EnqueueTestPing(context.Background(), "org_test", "whk_test"); !errors.Is(err, ErrTestPingRateLimited) {
		t.Fatalf("second test ping error = %v; want ErrTestPingRateLimited", err)
	}
	// After the cooldown the ping is allowed again.
	old := fixed.Add(-time.Hour).UnixMilli()
	if _, err := db.Exec(`UPDATE webhook_deliveries SET created_at_ms=? WHERE event_type=?`, old, TestPingEventType); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EnqueueTestPing(context.Background(), "org_test", "whk_test"); err != nil {
		t.Fatalf("test ping after cooldown: %v", err)
	}
}
