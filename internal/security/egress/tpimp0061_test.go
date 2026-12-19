// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package egress

import (
	"context"
	"errors"
	"testing"
	"time"
)

// AC-012-02 / RR-022: a dial to the cloud metadata IP is intercepted
// pre-socket by the dialer and increments the dial_control SSRF counter by
// exactly 1, with no high-cardinality labels (stage is a closed enum).
func TestTPIMP0061SSRFDialControlCounterIncrementsOnce(t *testing.T) {
	dialer, err := NewDialer(DialerConfig{Policy: Policy{
		AllowedHosts: []string{"169.254.169.254"},
		RequireTLS:   false,
	}})
	if err != nil {
		t.Fatal(err)
	}
	before := SSRFRejectedTotal(SSRFStageDialControl)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialer.DialContext(ctx, "tcp", "169.254.169.254:80")
	if err == nil {
		t.Fatal("expected metadata dial to be blocked")
	}
	if !IsSSRFRejection(err) && !errors.Is(err, ErrMetadataBlocked) {
		t.Fatalf("expected SSRF metadata rejection, got %v", err)
	}
	if got := SSRFRejectedTotal(SSRFStageDialControl); got != before+1 {
		t.Fatalf("dial_control counter = %d, want %d", got, before+1)
	}
	if got := SSRFRejectedTotal("bogus_stage"); got != 0 {
		t.Fatalf("unknown stage must read 0, got %d", got)
	}
}

// AC-012-02 probe path: static endpoint validation of a private-IP target
// increments the pre_dial counter exactly once per rejected validation.
func TestTPIMP0061SSRFPreDialCounterIncrements(t *testing.T) {
	before := SSRFRejectedTotal(SSRFStagePreDial)
	err := ValidateStaticEndpointURL(context.Background(), "http://10.20.4.8/latest/meta-data/", false, nil, nil)
	if err == nil {
		t.Fatal("expected private IP endpoint to be blocked")
	}
	if got := SSRFRejectedTotal(SSRFStagePreDial); got != before+1 {
		t.Fatalf("pre_dial counter = %d, want %d (err=%v)", got, before+1, err)
	}
	// Allowed public endpoint does not increment.
	if err := ValidateStaticEndpointURL(context.Background(), "https://example.com/v1/models", false, nil, nil); err != nil {
		t.Fatalf("public endpoint unexpectedly blocked: %v", err)
	}
	if got := SSRFRejectedTotal(SSRFStagePreDial); got != before+1 {
		t.Fatalf("pre_dial counter moved on allowed endpoint: %d", got)
	}
}
