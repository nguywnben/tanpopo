// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

type fixedResolver struct{ ips []netip.Addr }

func (f fixedResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f.ips, nil
}

func TestTemplateCatalogCoversFamilies(t *testing.T) {
	catalog := DefaultIntegrationTemplates()
	if len(catalog) < 18 {
		t.Fatalf("catalog must bundle 18+ presets, got %d", len(catalog))
	}
	seen := map[string]bool{}
	families := map[string]bool{}
	for _, tmpl := range catalog {
		if seen[tmpl.ID] {
			t.Fatalf("duplicate template id %q", tmpl.ID)
		}
		seen[tmpl.ID] = true
		families[string(tmpl.Family)] = true
		if tmpl.Endpoint == "" || len(tmpl.SecretSlots) == 0 {
			t.Fatalf("template %q missing endpoint/secret slots", tmpl.ID)
		}
	}
	for _, fam := range []string{"email", "chatops", "observability", "siem", "warehouse"} {
		if !families[fam] {
			t.Fatalf("missing template family %q", fam)
		}
	}
	for _, id := range []string{"phoenix-local", "splunk-hec", "pagerduty-events-us", "langfuse-eu", "datadog-us", "snowflake"} {
		if _, ok := TemplateByID(id); !ok {
			t.Fatalf("expected template %q in catalog", id)
		}
	}
}

func TestTemplateCIDRConsentAndIMDSBlock(t *testing.T) {
	ctx := context.Background()
	phoenix, _ := TemplateByID("phoenix-local")
	resolver := fixedResolver{ips: []netip.Addr{netip.MustParseAddr("172.17.0.2")}}
	// Without consent CIDRs the private collector must be rejected...
	if err := ValidateTemplateEndpoint(ctx, phoenix, "", true, nil, resolver); err == nil {
		t.Fatalf("private endpoint without CIDR consent must fail")
	}
	// ...and with the guided /32 consent it passes (AC-116-02).
	if err := ValidateTemplateEndpoint(ctx, phoenix, "http://172.17.0.2:6006", true, []string{"172.17.0.2/32"}, resolver); err != nil {
		t.Fatalf("consented /32 must pass: %v", err)
	}
	if got := ConsentCIDRForEndpoint("http://172.17.0.2:6006/v1/traces"); got != "172.17.0.2/32" {
		t.Fatalf("consent CIDR = %q, want 172.17.0.2/32", got)
	}
	// IMDS stays blocked even with private egress + consent.
	imds := fixedResolver{ips: []netip.Addr{netip.MustParseAddr("169.254.169.254")}}
	if err := ValidateTemplateEndpoint(ctx, phoenix, "http://169.254.169.254/latest/meta-data", true, []string{"169.254.169.254/32"}, imds); err == nil {
		t.Fatalf("IMDS must stay unconditionally blocked")
	}
	var _ egress.HostResolver = resolver
}

func TestTemplateProbeClassifiesWithoutEchoingSecret(t *testing.T) {
	ctx := context.Background()
	tmpl, _ := TemplateByID("datadog-us")
	probe := func(ctx context.Context, secret string) (int, error) { return 401, nil }
	out := ProbeTemplate(ctx, tmpl, "", "sk-live-secret-value", nil, nil, probe)
	if out.OK || out.Category != "auth_failed" {
		t.Fatalf("401 probe must classify auth_failed: %+v", out)
	}
	if strings.Contains(out.Detail, "sk-live-secret-value") {
		t.Fatalf("probe detail leaks secret: %q", out.Detail)
	}
	okProbe := func(ctx context.Context, secret string) (int, error) { return 200, nil }
	out = ProbeTemplate(ctx, tmpl, "", "sk-live-secret-value", nil, nil, okProbe)
	if !out.OK || out.Category != "ok" {
		t.Fatalf("200 probe must succeed: %+v", out)
	}
	errProbe := func(ctx context.Context, secret string) (int, error) {
		return 0, errors.New("dial tcp: connection refused")
	}
	out = ProbeTemplate(ctx, tmpl, "", "sk-live-secret-value", nil, nil, errProbe)
	if out.OK || out.Category != "transport" {
		t.Fatalf("transport probe mismatch: %+v", out)
	}
	// Nil probe fails closed (no half-broken rows, BR-116-03).
	out = ProbeTemplate(ctx, tmpl, "", "sk-live-secret-value", nil, nil, nil)
	if out.OK {
		t.Fatalf("nil probe must fail closed")
	}
	// SA/CR remediation: private target without CIDR consent must
	// never be probed (secret would leak to an unconsented host).
	phoenix, _ := TemplateByID("phoenix-local")
	probed := false
	guardProbe := func(ctx context.Context, secret string) (int, error) { probed = true; return 200, nil }
	resolver := fixedResolver{ips: []netip.Addr{netip.MustParseAddr("172.17.0.2")}}
	out = ProbeTemplate(ctx, phoenix, "", "sk-live-secret-value", nil, resolver, guardProbe)
	if out.OK || out.Category != "ssrf_blocked" || probed {
		t.Fatalf("unconsented private probe must fail closed before probing: %+v probed=%v", out, probed)
	}
	out = ProbeTemplate(ctx, phoenix, "", "sk-live-secret-value", []string{"172.17.0.2/32"}, resolver, guardProbe)
	if !out.OK || !probed {
		t.Fatalf("consented /32 probe must run: %+v probed=%v", out, probed)
	}
	// DNS name resolving private without consent is blocked too.
	out = ProbeTemplate(ctx, phoenix, "http://collector.internal:6006", "sk-live-secret-value", nil, resolver, guardProbe)
	if out.OK || out.Category != "ssrf_blocked" {
		t.Fatalf("DNS-private probe must fail closed: %+v", out)
	}
}

func TestTemplateSecretFreeExportAndAuthSynthesis(t *testing.T) {
	langfuse, _ := TemplateByID("langfuse-eu")
	yamlOut := SecretFreeExport(langfuse, "")
	if strings.Contains(yamlOut, "secret") && strings.Contains(yamlOut, "value:") {
		t.Fatalf("export must use slot refs only:\n%s", yamlOut)
	}
	if !strings.Contains(yamlOut, "vault://") {
		t.Fatalf("export must reference vault slots:\n%s", yamlOut)
	}
	hcl := SecretFreeTerraform(langfuse)
	if !strings.Contains(hcl, "vault://") {
		t.Fatalf("terraform export must use slot refs:\n%s", hcl)
	}
	headerName, headerValue, err := SynthesizeAuthHeader(langfuse, map[string]string{
		"langfuse_public_key": "pk_test", "langfuse_secret_key": "sk_test",
	})
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if headerName != "Authorization" || !strings.HasPrefix(headerValue, "Basic ") {
		t.Fatalf("langfuse basic auth mismatch: %s %s", headerName, headerValue)
	}
	hec, _ := TemplateByID("splunk-hec")
	name, value, err := SynthesizeAuthHeader(hec, map[string]string{"splunk_hec_token": "tok123"})
	if err != nil || name != "Authorization" || value != "Splunk tok123" {
		t.Fatalf("splunk auth mismatch: %s %q %v", name, value, err)
	}
	if _, _, err := SynthesizeAuthHeader(hec, map[string]string{}); err == nil {
		t.Fatalf("missing slot material must error")
	}
}
