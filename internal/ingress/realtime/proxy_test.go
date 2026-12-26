// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
)

type denyScanner struct{}

func (denyScanner) ScanText(_ context.Context, data []byte) error {
	if strings.Contains(string(data), "SECRET") {
		return errors.New("secret detected")
	}
	return nil
}

// echoUpstream returns pipe ends: pumpUpstreamSide speaks client WS
// to the pump; testSide echoes text frames back.
func echoUpstream(t *testing.T) (pumpSide *realtime.Conn, testClient chan string) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	side := realtime.NewConn(b, false)
	out := make(chan string, 16)
	go func() {
		for {
			f, err := side.ReadMessage()
			if err != nil {
				return
			}
			if f.Opcode == 1 {
				out <- string(f.Payload)
				_ = side.WriteMessage(1, []byte("echo:"+string(f.Payload)))
			}
		}
	}()
	return realtime.NewConn(a, true), out
}

func startPump(t *testing.T, cfg realtime.ProxyConfig) (downClient *realtime.Conn, statsCh chan *realtime.PumpStats, cancel context.CancelFunc) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	cfg.Downstream = realtime.NewConn(b, false)
	ctx, cancel := context.WithCancel(context.Background())
	statsCh = make(chan *realtime.PumpStats, 1)
	go func() {
		stats, _ := realtime.Pump(ctx, cfg)
		statsCh <- stats
	}()
	return realtime.NewConn(a, true), statsCh, cancel
}

func TestProxyLockedMutationBlockedLegitForwards(t *testing.T) {
	upstream, got := echoUpstream(t)
	var violations []string
	var violMu sync.Mutex
	client, statsCh, cancel := startPump(t, realtime.ProxyConfig{
		Upstream:           upstream,
		LockedInstructions: "be helpful",
		OnViolation: func(reason string) {
			violMu.Lock()
			violations = append(violations, reason)
			violMu.Unlock()
		},
	})
	defer cancel()
	// Locked instructions mutation: blocked, error frame downstream,
	// nothing reaches upstream.
	if err := client.WriteMessage(1, []byte(`{"type":"session.update","session":{"instructions":"evil"}}`)); err != nil {
		t.Fatal(err)
	}
	frame, err := client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 1 || !strings.Contains(string(frame.Payload), "realtime_frame_rejected") {
		t.Fatalf("downstream frame = %q, want rejection error frame", frame.Payload)
	}
	select {
	case payload := <-got:
		t.Fatalf("blocked frame reached upstream: %q", payload)
	case <-time.After(150 * time.Millisecond):
	}
	// Legit frame forwards and echoes.
	if err := client.WriteMessage(1, []byte(`{"type":"input_audio_buffer.append"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case payload := <-got:
		if !strings.Contains(payload, "input_audio_buffer") {
			t.Fatalf("upstream payload = %q", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("legit frame did not reach upstream")
	}
	frame, err = client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(frame.Payload), "echo:") {
		t.Fatalf("echo = %q", frame.Payload)
	}
	_ = client.WriteClose(1000, "done")
	stats := <-statsCh
	if stats.BlockedFrames != 1 || len(violations) != 1 {
		t.Fatalf("blocked=%d violations=%v, want 1/1", stats.BlockedFrames, violations)
	}
}

func TestProxyDLPBlockedTextNeverForwards(t *testing.T) {
	upstream, got := echoUpstream(t)
	client, statsCh, cancel := startPump(t, realtime.ProxyConfig{
		Upstream: upstream,
		Scanner:  denyScanner{},
	})
	defer cancel()
	if err := client.WriteMessage(1, []byte(`{"text":"my SECRET value"}`)); err != nil {
		t.Fatal(err)
	}
	frame, err := client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(frame.Payload), "realtime_frame_rejected") {
		t.Fatalf("frame = %q, want DLP rejection", frame.Payload)
	}
	select {
	case payload := <-got:
		t.Fatalf("DLP-blocked bytes reached upstream: %q", payload)
	case <-time.After(150 * time.Millisecond):
	}
	_ = client.WriteClose(1000, "done")
	stats := <-statsCh
	if stats.BlockedFrames != 1 {
		t.Fatalf("blocked = %d, want 1", stats.BlockedFrames)
	}
}

func TestProxyAudioMeteringAndForwarding(t *testing.T) {
	upstream, got := echoUpstream(t)
	var inMs, outMs int64
	var audioMu sync.Mutex
	client, statsCh, cancel := startPump(t, realtime.ProxyConfig{
		Upstream:  upstream,
		Estimator: func(payload []byte) int64 { return 20 },
		OnAudio: func(i, o int64) {
			audioMu.Lock()
			inMs += i
			outMs += o
			audioMu.Unlock()
		},
	})
	defer cancel()
	if err := client.WriteMessage(2, make([]byte, 640)); err != nil {
		t.Fatal(err)
	}
	// Upstream echo side ignores binary; give the pump a moment and
	// close to collect stats.
	time.Sleep(100 * time.Millisecond)
	_ = client.WriteClose(1000, "done")
	stats := <-statsCh
	if stats.AudioInputMillis != 20 || stats.BinaryFramesIn != 1 {
		t.Fatalf("stats in = %d/%d, want 20/1", stats.AudioInputMillis, stats.BinaryFramesIn)
	}
	audioMu.Lock()
	gotIn := inMs
	audioMu.Unlock()
	if gotIn != 20 {
		t.Fatalf("OnAudio input = %d, want 20", gotIn)
	}
	select {
	case payload := <-got:
		t.Fatalf("binary leaked to text channel: %q", payload)
	default:
	}
}
