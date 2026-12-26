// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
)

type fakeAuthRT struct{ scope realtime.Scope }

func (a fakeAuthRT) Authenticate(_ http.ResponseWriter, _ *http.Request, _ string) (realtime.Scope, func(), bool) {
	return a.scope, func() {}, true
}

type echoDialer struct{}

func (echoDialer) DialUpstream(_ context.Context, _ realtime.Scope, _ *realtime.SessionRecord) (*realtime.Conn, error) {
	a, b := net.Pipe()
	side := realtime.NewConn(b, false)
	go func() {
		for {
			f, err := side.ReadMessage()
			if err != nil {
				return
			}
			switch f.Opcode {
			case 1:
				_ = side.WriteMessage(1, []byte("up:"+string(f.Payload)))
			case 2:
				_ = side.WriteMessage(2, f.Payload)
			case 8:
				_ = side.WriteMessage(8, f.Payload)
				return
			}
		}
	}()
	return realtime.NewConn(a, true), nil
}

func newHandlerEnv(t *testing.T, policy realtime.PolicyRequirements) (*rtEnv, *httptest.Server) {
	t.Helper()
	e := newRTEnv(t, governedCaps, policy)
	h, err := realtime.NewHandler(realtime.Handler{
		Svc: e.svc, Auth: fakeAuthRT{scope: e.scope},
		Dialer:    echoDialer{},
		Estimator: func([]byte) int64 { return 20 },
	})
	if err != nil {
		t.Fatal(err)
	}
	e.handler = h
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/realtime/sessions", h.CreateSession)
	mux.HandleFunc("GET /v1/realtime", h.Upgrade)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return e, ts
}

func TestHandlerCreateDirectDenied422Canonical(t *testing.T) {
	// AC-127-03 over HTTP: canonical code + unsatisfied controls.
	_, ts := newHandlerEnv(t, realtime.PolicyRequirements{
		AllowDirectEphemeralBroker:  true,
		RequireInlineFrameDLP:       true,
		RequireMidSessionRevocation: true,
	})
	deniedResp, err := func() (*http.Response, error) {
		req, rerr := http.NewRequest(http.MethodPost, ts.URL+"/v1/realtime/sessions",
			strings.NewReader(`{"mode":"DIRECT_EPHEMERAL_BROKER","model":"rt-model","max_session_duration_ms":1800000}`))
		if rerr != nil {
			return nil, rerr
		}
		req.Header.Set("Content-Type", "application/json")
		return (&http.Client{Transport: netguard.NewHTTPTransport()}).Do(req)
	}()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = deniedResp.Body.Close() }()
	body, _ := io.ReadAll(deniedResp.Body)
	if deniedResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d body=%s", deniedResp.StatusCode, body)
	}
	var decoded struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Unsatisfied []struct {
			Control string `json:"control"`
		} `json:"unsatisfied_controls"`
		Recommended string `json:"recommended_mode"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Error.Code != "realtime_direct_mode_capability_mismatch" {
		t.Fatalf("code = %q body=%s", decoded.Error.Code, body)
	}
	if decoded.Recommended != realtime.ModeGoverned || len(decoded.Unsatisfied) == 0 {
		t.Fatalf("body = %s", body)
	}
	found := false
	for _, u := range decoded.Unsatisfied {
		if u.Control == "inline_frame_dlp_unenforceable_in_direct_mode" {
			found = true
		}
	}
	if !found {
		t.Fatalf("controls missing inline DLP: %s", body)
	}
}

func wsClientConnect(t *testing.T, tsURL, path string) *realtime.Conn {
	t.Helper()
	host := strings.TrimPrefix(tsURL, "http://")
	conn, err := (&net.Dialer{Control: netguard.Control}).Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", path, host)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusLine, "101") {
		t.Fatalf("upgrade status = %q", statusLine)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
		if strings.Contains(line, "Sec-WebSocket-Accept") &&
			!strings.Contains(line, "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=") {
			t.Fatalf("accept header = %q", line)
		}
	}
	return realtime.NewConnWithReader(conn, true, br)
}

func TestHandlerGovernedUpgradeEchoAndSettle(t *testing.T) {
	e, ts := newHandlerEnv(t, realtime.PolicyRequirements{})
	resp, err := func() (*http.Response, error) {
		req, rerr := http.NewRequest(http.MethodPost, ts.URL+"/v1/realtime/sessions",
			strings.NewReader(`{"mode":"GOVERNED_BIDI_PROXY","model":"rt-model","max_session_duration_ms":1800000}`))
		if rerr != nil {
			return nil, rerr
		}
		req.Header.Set("Content-Type", "application/json")
		return (&http.Client{Transport: netguard.NewHTTPTransport()}).Do(req)
	}()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	var created struct {
		ID           string `json:"id"`
		ConnectToken string `json:"connect_token"`
		EscrowID     string `json:"escrow_id"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	path := "/v1/realtime?session_id=" + created.ID +
		"&connect_token=" + created.ConnectToken + "&model=rt-model"
	client := wsClientConnect(t, ts.URL, path)
	if err := client.WriteMessage(1, []byte(`{"type":"session.update","session":{"voice":"alloy"}}`)); err != nil {
		t.Fatal(err)
	}
	frame, err := client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(frame.Payload), "up:") {
		t.Fatalf("echo = %q", frame.Payload)
	}
	if err := client.WriteMessage(2, make([]byte, 640)); err != nil {
		t.Fatal(err)
	}
	// Audio echo returns; give the pump a beat to meter, then close.
	frame, err = client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 2 {
		t.Fatalf("audio echo opcode = %d", frame.Opcode)
	}
	_ = client.WriteClose(1000, "done")
	// Handler settles after pump exit; poll for terminal state.
	deadline := time.Now().Add(5 * time.Second)
	var sess *realtime.SessionRecord
	for time.Now().Before(deadline) {
		sess, err = e.svc.Get(context.Background(), e.scope, created.ID)
		if err == nil && sess.State == realtime.StateCompleted {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if sess == nil || sess.State != realtime.StateCompleted {
		t.Fatalf("final session = %+v err=%v", sess, err)
	}
	if sess.AudioInputMillis == 0 {
		t.Fatalf("audio millis not metered: %+v", sess)
	}
	esc, err := e.ledger.GetBudgetEscrow(context.Background(), e.scope.OrgID, created.EscrowID)
	if err != nil {
		t.Fatal(err)
	}
	if esc.State != ledger.EscrowStateSettledActual {
		t.Fatalf("escrow = %s, want SETTLED_ACTUAL", esc.State)
	}
}

func TestHandlerUpgradeWrongToken401(t *testing.T) {
	e, ts := newHandlerEnv(t, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	host := strings.TrimPrefix(ts.URL, "http://")
	path := "/v1/realtime?session_id=" + c.Session.ID + "&connect_token=wrong"
	conn, err := (&net.Dialer{Control: netguard.Control}).Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nConnection: close\r\n\r\n", path, host)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusLine, "401") {
		t.Fatalf("status = %q, want 401 for bad connect token", statusLine)
	}
	_ = e
}

// TestHandlerNilDialerDoesNotBurnToken is the PR #95 Critical
// regression: with no upstream dialer wired, the upgrade must fail
// closed (503) BEFORE consuming the single-use connect token, so
// the same token remains redeemable.
func TestHandlerNilDialerDoesNotBurnToken(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	h, err := realtime.NewHandler(realtime.Handler{
		Svc: e.svc, Auth: fakeAuthRT{scope: e.scope},
		// Dialer intentionally nil (DEV-0082-A posture).
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/realtime", h.Upgrade)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	host := strings.TrimPrefix(ts.URL, "http://")
	conn, err := (&net.Dialer{Control: netguard.Control}).Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	path := "/v1/realtime?session_id=" + c.Session.ID +
		"&connect_token=" + c.ConnectToken + "&model=rt-model"
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", path, host)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	statusLine, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusLine, "503") {
		t.Fatalf("status = %q, want 503 transport-unwired", statusLine)
	}
	// Token must still redeem at the service layer.
	if _, err := e.svc.Redeem(context.Background(), e.scope, c.Session.ID, c.ConnectToken); err != nil {
		t.Fatalf("token burned by nil-dialer 503: %v", err)
	}
}

type failingDialer struct{}

func (failingDialer) DialUpstream(_ context.Context, _ realtime.Scope, _ *realtime.SessionRecord) (*realtime.Conn, error) {
	return nil, realtime.ErrUpstreamUnwired
}

// TestHandlerDialFailureDoesNotBurnToken pins the SA binding item 1
// ordering: the upstream leg is dialed BEFORE the single-use token
// is consumed, so a dial failure leaves the token redeemable and
// the session in CONNECT_TOKEN_ISSUED.
func TestHandlerDialFailureDoesNotBurnToken(t *testing.T) {
	e := newRTEnv(t, governedCaps, realtime.PolicyRequirements{})
	c := e.createGoverned(t)
	h, err := realtime.NewHandler(realtime.Handler{
		Svc: e.svc, Auth: fakeAuthRT{scope: e.scope}, Dialer: failingDialer{},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/realtime", h.Upgrade)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	host := strings.TrimPrefix(ts.URL, "http://")
	conn, err := (&net.Dialer{Control: netguard.Control}).Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	path := "/v1/realtime?session_id=" + c.Session.ID +
		"&connect_token=" + c.ConnectToken + "&model=rt-model"
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", path, host)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	statusLine, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statusLine, "503") {
		t.Fatalf("status = %q, want 503", statusLine)
	}
	sess, err := e.svc.Get(context.Background(), e.scope, c.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sess.State != realtime.StateConnectTokenIssued {
		t.Fatalf("state = %s, want CONNECT_TOKEN_ISSUED (token unburned)", sess.State)
	}
	if _, err := e.svc.Redeem(context.Background(), e.scope, c.Session.ID, c.ConnectToken); err != nil {
		t.Fatalf("token burned by dial failure: %v", err)
	}
}

// TestHandlerMaxSessionDurationTerminates pins SA binding item 3:
// the host enforces max_session_end_ms via the pump deadline and
// terminates (settling incurred usage) instead of streaming past
// the horizon.
func TestHandlerMaxSessionDurationTerminates(t *testing.T) {
	e, ts := newHandlerEnv(t, realtime.PolicyRequirements{})
	ctx := context.Background()
	c, err := e.svc.Create(ctx, e.scope, realtime.CreateRequest{
		Mode: realtime.ModeGoverned, Model: "rt-model",
		ConnectTokenTTLMs: 10_000, MaxSessionDurationMs: 11_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/realtime?session_id=" + c.Session.ID +
		"&connect_token=" + c.ConnectToken + "&model=rt-model"
	client := wsClientConnect(t, ts.URL, path)
	// Stay connected past the 11s horizon without closing.
	deadline := time.Now().Add(30 * time.Second)
	var sess *realtime.SessionRecord
	for time.Now().Before(deadline) {
		sess, err = e.svc.Get(ctx, e.scope, c.Session.ID)
		if err == nil && sess.State == realtime.StateTerminatedPolicy {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if sess == nil || sess.State != realtime.StateTerminatedPolicy {
		t.Fatalf("session = %+v err=%v, want TERMINATED_POLICY at horizon", sess, err)
	}
	_ = client
}
