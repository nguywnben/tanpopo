// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0076 FEAT-052: warehouse HTTP sink connectors.
//
// Stdlib-only transports (no new dependencies):
//   - ClickHouse: HTTP POST of JSONEachRow lines to the operator endpoint.
//   - Splunk:     HTTP Event Collector JSON events with the operator token
//     injected by the host (never present in Record payloads).
//   - S3/Iceberg: SigV4-signed HTTPS PUT of a JSONL part object to the
//     operator endpoint (Iceberg table commit is downstream of the part
//     write; the part payload is metadata-only JSONL).
//
// Every production sink is constructed through egress.NewGuardedHTTPClient
// with an explicit SSRF policy and validated with the same endpoint guard
// as the OTLP exporter (otel.ValidateCollectorEndpoint with the std
// resolver): metadata/link-local destinations are blocked unconditionally,
// private destinations require allow_private_ip, and CIDR membership is
// enforced at validation time (resolved IPs) and again at dial time for
// every address via the egress ControlHook (SA M3).
package warehouse

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/egress"
	"github.com/nguywnben/tanpopo/internal/telemetry/otel"
)

// SinkKind identifies a warehouse sink wire format.
type SinkKind string

const (
	SinkClickHouse SinkKind = "clickhouse"
	SinkSplunkHEC  SinkKind = "splunk"
	SinkS3Iceberg  SinkKind = "s3-iceberg"
)

// SinkConfig configures an HTTPSink. Credentials are host-injected:
// SplunkToken (HEC) and the S3 SigV4 fields must come from environment /
// secret resolution in serve wiring, never from Record data.
type SinkConfig struct {
	Kind           SinkKind
	Endpoint       string
	AllowPrivateIP bool
	AllowedCIDRs   []string
	Timeout        time.Duration
	// HTTPClient, when set, replaces the guarded client (tests).
	HTTPClient *http.Client
	// SplunkToken is the HEC token (host-injected).
	SplunkToken string
	// S3 SigV4 credentials (host-injected, optional: unsigned PUT when empty).
	S3AccessKey string
	S3SecretKey string
	S3Region    string
	// S3KeyPrefix prefixes part object keys for s3-iceberg sinks.
	S3KeyPrefix string
	// NowMs supplies timestamps for SigV4 and test determinism.
	NowMs func() int64
}

// HTTPSink is a guarded HTTP warehouse sink.
type HTTPSink struct {
	cfg    SinkConfig
	client *http.Client
	seq    atomic.Int64
}

// NewHTTPSink validates the endpoint through the SSRF guard and builds a
// guarded client. Validation failure is fail-closed (422-class config).
func NewHTTPSink(ctx context.Context, cfg SinkConfig) (*HTTPSink, error) {
	switch cfg.Kind {
	case SinkClickHouse, SinkSplunkHEC, SinkS3Iceberg:
	default:
		return nil, fmt.Errorf("%w: unknown sink kind %q", ErrInvalidWarehouseConfig, cfg.Kind)
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("%w: sink endpoint required", ErrInvalidWarehouseConfig)
	}
	if cfg.Kind == SinkSplunkHEC && strings.TrimSpace(cfg.SplunkToken) == "" && cfg.HTTPClient == nil {
		return nil, fmt.Errorf("%w: splunk sink requires a host-injected HEC token", ErrInvalidWarehouseConfig)
	}
	// SA L3: credentialed transports never downgrade. S3 requires SigV4
	// keys; any configured credential requires an HTTPS endpoint.
	credentialed := strings.TrimSpace(cfg.SplunkToken) != "" || (strings.TrimSpace(cfg.S3AccessKey) != "" && strings.TrimSpace(cfg.S3SecretKey) != "")
	if cfg.Kind == SinkS3Iceberg && !credentialed && cfg.HTTPClient == nil {
		return nil, fmt.Errorf("%w: s3-iceberg sink requires host-injected SigV4 keys", ErrInvalidWarehouseConfig)
	}
	if credentialed && cfg.HTTPClient == nil && !strings.HasPrefix(strings.ToLower(cfg.Endpoint), "https://") {
		return nil, fmt.Errorf("%w: credentialed warehouse sink requires an https endpoint", ErrInvalidWarehouseConfig)
	}
	// SA M3: resolve DNS names at construction (std resolver) so hostname
	// sinks get the same CIDR membership validation as IP literals.
	resolver := egress.NewStdHostResolver()
	if err := otel.ValidateCollectorEndpoint(ctx, cfg.Endpoint, cfg.AllowPrivateIP, cfg.AllowedCIDRs, resolver); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidWarehouseConfig, err)
	}
	client := cfg.HTTPClient
	if client == nil {
		host := hostOf(cfg.Endpoint)
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		// SA M3: dial-time CIDR membership for ALL addresses (incl.
		// public IPs behind DNS names) via the egress ControlHook.
		controlHook := dialCIDRControlHook(cfg.AllowedCIDRs)
		guarded, err := egress.NewGuardedHTTPClient(egress.ClientConfig{
			Policy: egress.Policy{
				AllowedHosts:   []string{host},
				AllowPrivateIP: cfg.AllowPrivateIP,
				AllowedCIDRs:   append([]string(nil), cfg.AllowedCIDRs...),
				RequireTLS:     strings.HasPrefix(strings.ToLower(cfg.Endpoint), "https://"),
			},
			Timeout:     timeout,
			Resolver:    resolver,
			ControlHook: controlHook,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: construct guarded warehouse client: %v", ErrInvalidWarehouseConfig, err)
		}
		client = guarded
	}
	return &HTTPSink{cfg: cfg, client: client}, nil
}

// dialCIDRControlHook enforces allowed-CIDR membership at dial time for
// every resolved address (SA M3). The egress dialer invokes Control with
// the numeric IP:port being connected; membership in the normalized
// allowlist is required for private AND public addresses alike.
func dialCIDRControlHook(allowedCIDRs []string) func(network, address string, c syscall.RawConn) error {
	if len(allowedCIDRs) == 0 {
		return nil
	}
	normalized, err := otel.ParseAllowedCIDRs(strings.Join(allowedCIDRs, ","))
	if err != nil {
		// Construction already validated CIDRs; surface as deny-all hook.
		return func(network, address string, c syscall.RawConn) error {
			return fmt.Errorf("%w: invalid allowed CIDRs: %v", ErrInvalidWarehouseConfig, err)
		}
	}
	prefixes := make([]netip.Prefix, 0, len(normalized))
	for _, n := range normalized {
		if pfx, perr := netip.ParsePrefix(n); perr == nil {
			prefixes = append(prefixes, pfx)
		}
	}
	return func(network, address string, c syscall.RawConn) error {
		host, _, serr := net.SplitHostPort(address)
		if serr != nil {
			return fmt.Errorf("%w: dial address %q is not numeric", ErrInvalidWarehouseConfig, address)
		}
		ip, perr := netip.ParseAddr(host)
		if perr != nil {
			return fmt.Errorf("%w: dial address %q is not an IP", ErrInvalidWarehouseConfig, address)
		}
		ip = ip.Unmap()
		for _, pfx := range prefixes {
			if pfx.Contains(ip) {
				return nil
			}
		}
		return fmt.Errorf("%w: dial IP %s outside allowed CIDRs", otel.ErrSSRFCIDRDisallowed, ip)
	}
}

func hostOf(endpoint string) string {
	// endpoint already validated as URL with host.
	u := endpoint
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.Index(u, "/"); i >= 0 {
		u = u[:i]
	}
	return u
}

func (s *HTTPSink) nowMs() int64 {
	if s.cfg.NowMs != nil {
		return s.cfg.NowMs()
	}
	return time.Now().UTC().UnixMilli()
}

// Send encodes and posts one batch. Any transport/HTTP failure returns an
// error (the dispatcher drops the batch; producers never block).
func (s *HTTPSink) Send(ctx context.Context, batch []Record) error {
	if len(batch) == 0 {
		return nil
	}
	switch s.cfg.Kind {
	case SinkClickHouse:
		return s.sendClickHouse(ctx, batch)
	case SinkSplunkHEC:
		return s.sendSplunk(ctx, batch)
	case SinkS3Iceberg:
		return s.sendS3(ctx, batch)
	default:
		return fmt.Errorf("%w: unknown sink kind %q", ErrInvalidWarehouseConfig, s.cfg.Kind)
	}
}

func encodeJSONLines(batch []Record) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range batch {
		if err := enc.Encode(r); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (s *HTTPSink) sendClickHouse(ctx context.Context, batch []Record) error {
	body, err := encodeJSONLines(batch)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return s.do(req)
}

type splunkEvent struct {
	Time  int64  `json:"time"`
	Event Record `json:"event"`
}

func (s *HTTPSink) sendSplunk(ctx context.Context, batch []Record) error {
	events := make([]splunkEvent, len(batch))
	for i, r := range batch {
		events[i] = splunkEvent{Time: r.CreatedAtMs / 1000, Event: r}
	}
	body, err := json.Marshal(events)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.SplunkToken != "" {
		req.Header.Set("Authorization", "Splunk "+s.cfg.SplunkToken)
	}
	return s.do(req)
}

func (s *HTTPSink) sendS3(ctx context.Context, batch []Record) error {
	body, err := encodeJSONLines(batch)
	if err != nil {
		return err
	}
	prefix := strings.Trim(s.cfg.S3KeyPrefix, "/")
	key := fmt.Sprintf("part-%d-%d.jsonl", s.nowMs(), s.seq.Add(1))
	if prefix != "" {
		key = prefix + "/" + key
	}
	url := strings.TrimRight(s.cfg.Endpoint, "/") + "/" + key
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	if s.cfg.S3AccessKey != "" && s.cfg.S3SecretKey != "" {
		signS3(req, body, s.cfg, time.UnixMilli(s.nowMs()).UTC())
	}
	return s.do(req)
}

func (s *HTTPSink) do(req *http.Request) error {
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("warehouse sink http status %d", resp.StatusCode)
	}
	return nil
}

// signS3 applies AWS SigV4 (header auth) to a PUT request. Stdlib-only:
// HMAC-SHA256 chain over the canonical request.
func signS3(req *http.Request, body []byte, cfg SinkConfig, now time.Time) {
	region := cfg.S3Region
	if region == "" {
		region = "us-east-1"
	}
	payloadHash := sha256.Sum256(body)
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	req.Header.Set("x-amz-content-sha256", hex.EncodeToString(payloadHash[:]))
	req.Header.Set("x-amz-date", amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method, canonicalURI, "",
		"host:" + req.URL.Host + "\n" +
			"x-amz-content-sha256:" + req.Header.Get("x-amz-content-sha256") + "\n" +
			"x-amz-date:" + amzDate + "\n",
		signedHeaders,
		hex.EncodeToString(payloadHash[:]),
	}, "\n")
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hexOf(sha256.Sum256([]byte(canonicalRequest)))
	kDate := hmacSHA256([]byte("AWS4"+cfg.S3SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		cfg.S3AccessKey, scope, signedHeaders, signature))
}

func hexOf(sum [32]byte) string { return hex.EncodeToString(sum[:]) }

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(data))
	return h.Sum(nil)
}
