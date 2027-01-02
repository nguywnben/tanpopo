// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package warehouse

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// SA M3: dial-time CIDR membership applies to every dialed IP.
func TestTP0076DialCIDRControlHook(t *testing.T) {
	t.Parallel()
	hook := dialCIDRControlHook([]string{"10.42.0.0/16"})
	if hook == nil {
		t.Fatal("expected hook for non-empty CIDRs")
	}
	if err := hook("tcp", "10.42.1.15:4318", nil); err != nil {
		t.Fatalf("in-CIDR dial denied: %v", err)
	}
	if err := hook("tcp", "10.99.0.5:4318", nil); !errors.Is(err, otel.ErrSSRFCIDRDisallowed) {
		t.Fatalf("out-of-CIDR dial err=%v want ssrf_cidr_disallowed", err)
	}
	if err := hook("tcp", "8.8.8.8:4318", nil); !errors.Is(err, otel.ErrSSRFCIDRDisallowed) {
		t.Fatalf("public out-of-CIDR dial err=%v want ssrf_cidr_disallowed", err)
	}
	if dialCIDRControlHook(nil) != nil {
		t.Fatal("empty CIDRs must yield nil hook")
	}
}
