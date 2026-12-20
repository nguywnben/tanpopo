// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0062 / FEAT-011: curated setup-template registry and deterministic
// endpoint canonicalization (AC-011-01 groq normalization, AC-011-02
// dockerized Ollama template shape).
func TestTPIMP0062TemplateRegistry(t *testing.T) {
	templates := ListProviderTemplates()
	if len(templates) < 16 {
		t.Fatalf("expected >=16 curated templates, got %d", len(templates))
	}
	seen := make(map[string]struct{}, len(templates))
	for _, tmpl := range templates {
		if tmpl.Slug == "" || tmpl.AdapterSlug == "" || tmpl.EndpointURL == "" {
			t.Fatalf("template missing slug/adapter/endpoint: %+v", tmpl)
		}
		if _, dup := seen[tmpl.Slug]; dup {
			t.Fatalf("duplicate template slug %q", tmpl.Slug)
		}
		seen[tmpl.Slug] = struct{}{}
		canonical, changed, err := CanonicalizeEndpointURL(tmpl.EndpointURL)
		if err != nil {
			t.Fatalf("template %q endpoint %q not canonicalizable: %v", tmpl.Slug, tmpl.EndpointURL, err)
		}
		if changed {
			t.Fatalf("template %q endpoint %q must already be canonical, got %q", tmpl.Slug, tmpl.EndpointURL, canonical)
		}
		if tmpl.BillingMode != BillingModeCommercialAPI && tmpl.BillingMode != BillingModeSelfHostedInfra {
			t.Fatalf("template %q billing_mode %q invalid", tmpl.Slug, tmpl.BillingMode)
		}
	}
	ollama, ok := TemplateBySlug("ollama")
	if !ok {
		t.Fatal("ollama template missing")
	}
	if ollama.EndpointURL != "http://host.docker.internal:11434" {
		t.Fatalf("ollama template endpoint = %q, want docker-internal hint", ollama.EndpointURL)
	}
	if ollama.DataRegion != "ON_PREM" || !ollama.SelfHostedZeroCost || !ollama.RequiresPrivateIPConsent {
		t.Fatalf("ollama template must be ON_PREM self-hosted-zero-cost consent-required, got %+v", ollama)
	}
	if _, ok := TemplateBySlug("no-such-template"); ok {
		t.Fatal("unknown slug must miss")
	}
}

func TestTPIMP0062CanonicalizeEndpointURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantChg bool
		wantErr bool
	}{
		{in: "https://api.groq.com/openai/v1/", want: "https://api.groq.com/openai", wantChg: true},
		{in: "https://api.groq.com/openai", want: "https://api.groq.com/openai", wantChg: false},
		{in: "https://api.openai.com/v1", want: "https://api.openai.com", wantChg: true},
		{in: "HTTPS://API.OpenAI.COM/v1/", want: "https://api.openai.com", wantChg: true},
		{in: "http://host.docker.internal:11434", want: "http://host.docker.internal:11434", wantChg: false},
		{in: "http://[::1]:11434/v1/", want: "http://[::1]:11434", wantChg: true},
		{in: "https://[2001:db8::1]/v1", want: "https://[2001:db8::1]", wantChg: true},
		{in: "https://openrouter.ai/api/v1", want: "https://openrouter.ai/api", wantChg: true},
		{in: "", wantErr: true},
		{in: "not-a-url", wantErr: true},
		{in: "ftp://example.com/v1", wantErr: true},
		{in: "https://user:pass@example.com/v1", wantErr: true},
		{in: "https://example.com/v1?x=1", wantErr: true},
	}
	for _, tc := range cases {
		got, changed, err := CanonicalizeEndpointURL(tc.in)
		if tc.wantErr {
			if !errors.Is(err, port.ErrInvalidInput) {
				t.Fatalf("in %q: expected ErrInvalidInput, got %v (canonical=%q)", tc.in, err, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("in %q: unexpected error %v", tc.in, err)
		}
		if got != tc.want || changed != tc.wantChg {
			t.Fatalf("in %q: got (%q,%v) want (%q,%v)", tc.in, got, changed, tc.want, tc.wantChg)
		}
	}
}
