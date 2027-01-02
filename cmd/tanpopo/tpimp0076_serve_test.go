// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package main

import (
	"reflect"
	"testing"

	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// TP-IMP-0076 FEAT-050/PG-008: --otlp-allowed-cidrs flag exists and its
// value wins over TANPOPO_OTLP_ALLOWED_CIDRS in the pipeline config.
func TestTP0076OTLPAllowedCIDRsFlagPrecedence(t *testing.T) {
	t.Setenv("TANPOPO_OTLP_ALLOWED_CIDRS", "10.42.0.0/16")
	cmd := newServeCommand(i18n.Locale("en"))
	if cmd.Flags().Lookup("otlp-allowed-cidrs") == nil {
		t.Fatal("serve command missing --otlp-allowed-cidrs flag")
	}

	// Env only (flag not changed): env list flows into the pipeline config.
	cfg, _ := buildTelemetryPipelineConfig(serveRuntimeConfig{}, "test", nil, nil, nil)
	if want := []string{"10.42.0.0/16"}; !reflect.DeepEqual(cfg.OTLPAllowedCIDRs, want) {
		t.Fatalf("env cidrs = %v want %v", cfg.OTLPAllowedCIDRs, want)
	}
	// Flag set: flag wins over env.
	cfg, _ = buildTelemetryPipelineConfig(serveRuntimeConfig{
		OTLPAllowedCIDRs:    "10.99.0.0/16, 192.168.0.0/16",
		HasOTLPAllowedCIDRs: true,
	}, "test", nil, nil, nil)
	if want := []string{"10.99.0.0/16", "192.168.0.0/16"}; !reflect.DeepEqual(cfg.OTLPAllowedCIDRs, want) {
		t.Fatalf("flag cidrs = %v want %v", cfg.OTLPAllowedCIDRs, want)
	}
	// Flag explicitly empty: explicit empty wins over env (operator opt-out).
	cfg, _ = buildTelemetryPipelineConfig(serveRuntimeConfig{
		OTLPAllowedCIDRs:    "",
		HasOTLPAllowedCIDRs: true,
	}, "test", nil, nil, nil)
	if len(cfg.OTLPAllowedCIDRs) != 0 {
		t.Fatalf("explicit-empty flag cidrs = %v want empty", cfg.OTLPAllowedCIDRs)
	}
}
