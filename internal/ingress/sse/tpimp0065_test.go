// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package sse_test

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/nguywnben/tanpopo/internal/ingress/sse"
)

type tpimp0065BlockingReader struct {
	chunks   [][]byte
	err      error
	idx      int
	release  <-chan struct{}
	closeCh  chan struct{}
	closeOne sync.Once
}

func newTPIMP0065BlockingReader(chunks [][]byte, err error, release <-chan struct{}) *tpimp0065BlockingReader {
	return &tpimp0065BlockingReader{chunks: chunks, err: err, release: release, closeCh: make(chan struct{})}
}

func (r *tpimp0065BlockingReader) ensureCloseCh() chan struct{} {
	return r.closeCh
}

func (r *tpimp0065BlockingReader) Read(p []byte) (int, error) {
	if r.idx < len(r.chunks) {
		n := copy(p, r.chunks[r.idx])
		r.idx++
		return n, nil
	}
	if r.release != nil {
		release := r.release
		r.release = nil
		select {
		case <-release:
		case <-r.ensureCloseCh():
			return 0, io.ErrClosedPipe
		}
	}
	if r.err != nil {
		return 0, r.err
	}
	return 0, io.EOF
}

func (r *tpimp0065BlockingReader) Close() error {
	r.closeOne.Do(func() { close(r.ensureCloseCh()) })
	return nil
}

const tpimp0065Chunk1 = "data: {\"id\":\"c1\",\"model\":\"acme-upstream\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"
const tpimp0065FinalChunk = "data: {\"id\":\"c1\",\"model\":\"acme-upstream\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n"

// AC-007-02: a long pause between chunks emits >= 2 `: keepalive` comments and
// the clean terminal trailer reports the settled accuracy.
func TestTPIMP0065PumpKeepaliveDuringPause(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	release := make(chan struct{})
	upstream := newTPIMP0065BlockingReader([][]byte{[]byte(tpimp0065Chunk1), []byte(tpimp0065FinalChunk)}, nil, release)
	go func() {
		time.Sleep(120 * time.Millisecond)
		close(release)
	}()
	rec := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := sse.Pump(ctx, sse.PumpConfig{
		RequestID:           "req_keepalive",
		Upstream:            upstream,
		Runtime:             testDeclarativeOpenAIRuntime(t),
		Writer:              rec,
		HeartbeatInterval:   10 * time.Millisecond,
		RequireDoneSentinel: true,
	})
	if err != nil {
		t.Fatalf("pump: %v", err)
	}
	if !res.SawDone {
		t.Fatalf("expected clean DONE, result=%+v", res)
	}
	body := rec.Body.String()
	if got := strings.Count(body, ": keepalive\n\n"); got < 2 {
		t.Fatalf("expected >= 2 : keepalive comments during pause, got %d body=%q", got, body)
	}
	if !strings.Contains(body, "data: [DONE]\n\n") {
		t.Fatalf("expected terminal [DONE], body=%q", body)
	}
	if trailer := rec.Result().Trailer.Get("X-Tanpopo-Usage-Accuracy"); trailer != "EXACT" {
		t.Fatalf("expected EXACT usage trailer on clean settled stream (AC-007-02), got %q", trailer)
	}
}

// AC-007-01: upstream reset after content flushed emits exactly one SSE error
// event, never [DONE], and the trailer reports ESTIMATED.
func TestTPIMP0065PumpMidStreamResetTrailerEstimated(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	upstream := newTPIMP0065BlockingReader([][]byte{[]byte(tpimp0065Chunk1)}, errors.New("connection reset by peer"), nil)
	rec := httptest.NewRecorder()
	res, err := sse.Pump(context.Background(), sse.PumpConfig{
		RequestID:           "req_reset",
		Upstream:            upstream,
		Runtime:             testDeclarativeOpenAIRuntime(t),
		Writer:              rec,
		HeartbeatInterval:   -1,
		RequireDoneSentinel: true,
	})
	if !errors.Is(err, sse.ErrMidStreamAbort) {
		t.Fatalf("expected ErrMidStreamAbort, got err=%v res=%+v", err, res)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: error\ndata: ") || !strings.Contains(body, "\"code\":\"mid_stream_abort\"") {
		t.Fatalf("expected single SSE error event, body=%q", body)
	}
	if strings.Contains(body, "[DONE]") {
		t.Fatalf("mid-stream abort must never emit [DONE], body=%q", body)
	}
	if trailer := rec.Result().Trailer.Get("X-Tanpopo-Usage-Accuracy"); trailer != "ESTIMATED" {
		t.Fatalf("expected ESTIMATED trailer after reset, got %q", trailer)
	}
}

// AC-007-03: server-side policy cancellation (client still connected) emits a
// policy-terminated SSE error frame without [DONE].
func TestTPIMP0065PumpPolicyTerminationEmitsErrorFrame(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })

	release := make(chan struct{})
	defer close(release)
	upstream := newTPIMP0065BlockingReader([][]byte{[]byte(tpimp0065Chunk1)}, nil, release)
	ctx, cancel := context.WithCancel(context.Background())
	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	go func() {
		_, err := sse.Pump(ctx, sse.PumpConfig{
			RequestID:           "req_policy",
			Upstream:            upstream,
			Runtime:             testDeclarativeOpenAIRuntime(t),
			Writer:              rec,
			HeartbeatInterval:   -1,
			RequireDoneSentinel: true,
			ClientCtx:           context.Background(),
		})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, sse.ErrMidStreamAbort) {
			t.Fatalf("expected ErrMidStreamAbort on policy termination, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pump did not return after policy cancellation")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: error\ndata: ") || !strings.Contains(body, "stream terminated by policy") {
		t.Fatalf("expected policy-terminated SSE error frame, body=%q", body)
	}
	if strings.Contains(body, "[DONE]") {
		t.Fatalf("policy termination must never emit [DONE], body=%q", body)
	}
	if trailer := rec.Result().Trailer.Get("X-Tanpopo-Usage-Accuracy"); trailer != "ESTIMATED" {
		t.Fatalf("expected ESTIMATED trailer on policy termination, got %q", trailer)
	}
}
