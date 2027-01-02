// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 (FEAT-050, PG-008): guarded OpenTelemetry collector presets.
//
// A preset is an operator-facing, validated exporter destination. Every
// preset and every admin-API-supplied exporter config passes through
// ValidateCollectorEndpoint, which enforces the repository SSRF floor via
// internal/security/egress: metadata/link-local destinations (including
// 169.254.169.254) are blocked unconditionally, private/loopback
// destinations require allow_private_ip=true, and when an allowed-CIDR list
// is configured the resolved endpoint IP must fall inside it. Denials fail
// closed with ErrSSRFCIDRDisallowed (canonical code ssrf_cidr_disallowed).
package otel

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/egress"
)

// ErrSSRFCIDRDisallowed is returned when a collector endpoint's resolved IP
// is not covered by the operator-configured TANPOPO_OTLP_ALLOWED_CIDRS list
// (or when private egress was not explicitly allowed). It maps to the
// canonical 422 ssrf_cidr_disallowed admin error.
var ErrSSRFCIDRDisallowed = errors.New("ssrf_cidr_disallowed")

// CollectorProtocol identifies the OTLP wire protocol of a preset.
type CollectorProtocol string

const (
	// CollectorProtocolHTTP is OTLP/HTTP (default port 4318).
	CollectorProtocolHTTP CollectorProtocol = "otlp-http"
	// CollectorProtocolGRPC is OTLP/gRPC (default port 4317).
	CollectorProtocolGRPC CollectorProtocol = "otlp-grpc"
)

// CollectorPreset is a named, guarded exporter destination template.
type CollectorPreset struct {
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Protocol       CollectorProtocol `json:"protocol"`
	Endpoint       string            `json:"endpoint"`
	AllowPrivateIP bool              `json:"allow_private_ip"`
	AllowedCIDRs   []string          `json:"allowed_cidrs"`
}

// DefaultCollectorPresets returns the shipped guarded collector presets.
// Loopback/private presets always pair allow_private_ip with an explicit
// CIDR allowlist; the public preset requires DNS-reachable public HTTPS.
func DefaultCollectorPresets() []CollectorPreset {
	return []CollectorPreset{
		{
			Name:           "otlp-http-loopback",
			Description:    "Local OTLP/HTTP collector on loopback (development)",
			Protocol:       CollectorProtocolHTTP,
			Endpoint:       "http://127.0.0.1:4318",
			AllowPrivateIP: true,
			AllowedCIDRs:   []string{"127.0.0.0/8", "::1/128"},
		},
		{
			Name:           "otlp-grpc-private-cidr",
			Description:    "OTLP/gRPC collector inside the configured private CIDR (example 10.42.0.0/16)",
			Protocol:       CollectorProtocolGRPC,
			Endpoint:       "https://10.42.1.15:4317",
			AllowPrivateIP: true,
			AllowedCIDRs:   []string{"10.42.0.0/16"},
		},
		{
			Name:           "otlp-http-public",
			Description:    "Public OTLP/HTTP collector over HTTPS (DNS name, no private IPs)",
			Protocol:       CollectorProtocolHTTP,
			Endpoint:       "https://otel-collector.example.com:4318",
			AllowPrivateIP: false,
			AllowedCIDRs:   nil,
		},
	}
}

// PresetByName returns the named shipped preset, if any.
func PresetByName(name string) (CollectorPreset, bool) {
	for _, p := range DefaultCollectorPresets() {
		if p.Name == name {
			return p, true
		}
	}
	return CollectorPreset{}, false
}

// ParseAllowedCIDRs parses and validates a comma-separated CIDR list (the
// TANPOPO_OTLP_ALLOWED_CIDRS / --otlp-allowed-cidrs surface). Entries are
// trimmed, de-duplicated in first-seen order, and must be valid CIDRs or
// single-host IPs (normalized to /32 or /128).
func ParseAllowedCIDRs(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		norm, err := normalizeCIDR(part)
		if err != nil {
			return nil, fmt.Errorf("telemetry: invalid OTLP allowed CIDR %q: %w", part, err)
		}
		if !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}
	return out, nil
}

func normalizeCIDR(raw string) (string, error) {
	if pfx, err := netip.ParsePrefix(raw); err == nil {
		// SA M3: /0 (allow-everything) is rejected, matching the egress
		// dialer policy compiler semantics.
		if pfx.Bits() == 0 {
			return "", fmt.Errorf("CIDR %q allows all addresses", raw)
		}
		return pfx.Masked().String(), nil
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "", err
	}
	addr = addr.Unmap()
	bits := 128
	if addr.Is4() {
		bits = 32
	}
	return netip.PrefixFrom(addr, bits).String(), nil
}

// ValidateCollectorEndpoint enforces the SSRF floor for a collector
// endpoint: unconditional metadata/link-local blocking, private-IP gating,
// and — when allowedCIDRs is non-empty — membership of every resolvable
// endpoint IP in the allowlist. IP-literal hosts are checked directly;
// DNS names are resolved once through resolver (nil resolver skips DNS and
// only literal checks apply, matching egress.ValidateStaticEndpointURL).
func ValidateCollectorEndpoint(ctx context.Context, endpoint string, allowPrivateIP bool, allowedCIDRs []string, resolver egress.HostResolver) error {
	if ctx == nil {
		ctx = context.Background()
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return fmt.Errorf("%w: invalid collector endpoint %q", ErrSSRFCIDRDisallowed, endpoint)
	}
	if err := egress.ValidateStaticEndpointURL(ctx, endpoint, allowPrivateIP, resolver, nil); err != nil {
		return fmt.Errorf("%w: %v", ErrSSRFCIDRDisallowed, err)
	}
	cidrs, cerr := compileCIDRs(allowedCIDRs)
	if cerr != nil {
		return cerr
	}
	if len(cidrs) == 0 {
		return nil
	}
	ips, ierr := resolveEndpointIPs(ctx, parsed.Hostname(), resolver)
	if ierr != nil {
		return fmt.Errorf("%w: %v", ErrSSRFCIDRDisallowed, ierr)
	}
	for _, ip := range ips {
		if err := egress.ClassifyStaticEndpointIP(ip, allowPrivateIP); err != nil {
			return fmt.Errorf("%w: %v", ErrSSRFCIDRDisallowed, err)
		}
		if !ipInAnyPrefix(ip, cidrs) {
			return fmt.Errorf("%w: collector IP %s is outside TANPOPO_OTLP_ALLOWED_CIDRS", ErrSSRFCIDRDisallowed, ip)
		}
	}
	return nil
}

func compileCIDRs(raws []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(raws))
	for _, raw := range raws {
		norm, err := normalizeCIDR(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid allowed CIDR %q", ErrSSRFCIDRDisallowed, raw)
		}
		pfx, _ := netip.ParsePrefix(norm)
		out = append(out, pfx)
	}
	return out, nil
}

func ipInAnyPrefix(ip netip.Addr, pfxs []netip.Prefix) bool {
	un := ip.Unmap()
	for _, p := range pfxs {
		if p.Contains(un) || p.Contains(ip) {
			return true
		}
	}
	return false
}

func resolveEndpointIPs(ctx context.Context, host string, resolver egress.HostResolver) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	if resolver == nil {
		return nil, nil
	}
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.Unmap())
	}
	return out, nil
}

// ProbeResult reports a blind (no-payload, no-credential) collector probe.
type ProbeResult struct {
	Endpoint  string `json:"endpoint"`
	Reachable bool   `json:"reachable"`
	Detail    string `json:"detail"`
}

// ProbeCollector performs an SSRF-guarded blind TCP probe of a collector
// endpoint: the destination is validated exactly like exporter egress, then
// dialed through egress.SSRFGuardDialer. No payload bytes or credentials are
// sent. A validation failure is reported as unreachable with the denial
// detail; no partial-success semantics.
func ProbeCollector(ctx context.Context, endpoint string, allowPrivateIP bool, allowedCIDRs []string, resolver egress.HostResolver, timeout time.Duration) ProbeResult {
	if ctx == nil {
		ctx = context.Background()
	}
	res := ProbeResult{Endpoint: endpoint}
	if err := ValidateCollectorEndpoint(ctx, endpoint, allowPrivateIP, allowedCIDRs, resolver); err != nil {
		res.Detail = err.Error()
		return res
	}
	parsed, _ := url.Parse(strings.TrimSpace(endpoint))
	host := parsed.Hostname()
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dialer, derr := egress.NewDialer(egress.DialerConfig{
		Policy: egress.Policy{
			AllowedHosts:   []string{host + ":" + port},
			AllowPrivateIP: allowPrivateIP,
			AllowedCIDRs:   append([]string(nil), allowedCIDRs...),
			RequireTLS:     false,
		},
		DialTimeout: timeout,
		Resolver:    resolver,
	})
	if derr != nil {
		res.Detail = derr.Error()
		return res
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := dialer.DialContext(dctx, "tcp", host+":"+port)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	_ = conn.Close()
	res.Reachable = true
	res.Detail = "tcp connect succeeded (blind probe, no payload sent)"
	return res
}

// PresetEnvLines renders the documented env/flag surface for a preset
// (PG-008 parity surface consumed by the console CodeBlock binding).
func PresetEnvLines(p CollectorPreset) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", p.Name)
	fmt.Fprintf(&b, "TANPOPO_OTLP_ENDPOINT=%s\n", p.Endpoint)
	if p.AllowPrivateIP {
		b.WriteString("TANPOPO_OTLP_ALLOW_PRIVATE_IP=true\n")
	}
	if len(p.AllowedCIDRs) > 0 {
		fmt.Fprintf(&b, "TANPOPO_OTLP_ALLOWED_CIDRS=%s\n", strings.Join(p.AllowedCIDRs, ","))
	}
	if p.Protocol == CollectorProtocolGRPC {
		fmt.Fprintf(&b, "# protocol: %s (port %s)\n", p.Protocol, portOr(p.Endpoint, "4317"))
	}
	return b.String()
}

func portOr(endpoint, fallback string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Port() == "" {
		return fallback
	}
	if n, err := strconv.Atoi(u.Port()); err == nil && n > 0 {
		return u.Port()
	}
	return fallback
}
