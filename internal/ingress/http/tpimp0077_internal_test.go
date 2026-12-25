// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/guardrail"
)

// TP-IMP-0077 ruling item 1 (live streaming): a secret split across
// SSE frames is intercepted by the holdback transform before the
// client sees the completing frame.
func TestTPIMP0077StreamGuardSplitSecret(t *testing.T) {
	srv := &Server{}
	st := srv.newStreamGuardState(context.Background())
	if _, err := st.transform([]byte("data: {\"content\":\"AKIA")); err != nil {
		t.Fatalf("first partial frame must be held clean, got %v", err)
	}
	_, err := st.transform([]byte("IOSFODNN7EXAMPLE\"}\n\n"))
	if err == nil {
		t.Fatal("split secret across frames must block")
	}
	var be *guardrail.BlockError
	if !errors.As(err, &be) || be.Code != guardrail.CodeSecretDetected {
		t.Fatalf("expected secret BlockError, got %v", err)
	}
}

// TP-IMP-0077 ruling item 2c (live streaming rehydration): a token
// split across frames rehydrates only once complete; flush emits
// the original value and no token bytes leak.
func TestTPIMP0077StreamGuardSplitTokenRehydrate(t *testing.T) {
	scanner := &guardrail.Scanner{}
	tok := guardrail.NewTokenizer(scanner)
	defer tok.Close()
	token := tok.Tokenize("user@example.com")
	if token == "" || !strings.HasPrefix(token, "<EMAIL_") {
		t.Fatalf("unexpected token %q", token)
	}
	srv := &Server{}
	st := srv.newStreamGuardState(withGuardrailTokenizer(context.Background(), tok))
	if st.rehy == nil {
		t.Fatal("tokenizer ctx must activate rehydrator")
	}
	half := len(token) / 2
	out1, err := st.transform([]byte("data: {\"content\":\"" + token[:half]))
	if err != nil {
		t.Fatalf("partial token frame: %v", err)
	}
	out2, err := st.transform([]byte(token[half:] + "\"}\n\n"))
	if err != nil {
		t.Fatalf("completing token frame: %v", err)
	}
	out3, err := st.flush()
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	joined := string(out1) + string(out2) + string(out3)
	if !strings.Contains(joined, "user@example.com") {
		t.Fatalf("rehydrated output must contain original value, got %q", joined)
	}
	if strings.Contains(joined, token) {
		t.Fatalf("token must not leak to client, got %q", joined)
	}
}
