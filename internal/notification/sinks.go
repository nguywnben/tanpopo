// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AuditExportRow is one audit_events row read for SIEM export
// (org chain only; SYSTEM chain is never tenant-exported).
type AuditExportRow struct {
	SeqNo        int64
	ChainKey     string
	OrgID        string
	ActorKind    string
	ActorID      string
	EntryPoint   string
	EventType    string
	TargetType   string
	TargetID     string
	CreatedAtMs  int64
	PrevHash     string
	EntryHash    string
	MetadataJSON string
}

// RollupRow is one usage_rollups_hourly row read for FinOps
// warehouse export. Pico fields stay decimal strings end-to-end:
// zero floating point crosses this boundary (ARCH-003).
type RollupRow struct {
	OrgID             string
	ProjectID         string
	EnvID             string
	VirtualKeyID      string
	LogicalModelSlug  string
	BucketStartMs     int64
	RequestCount      int64
	ExactPicos        string
	EstimatedPicos    string
	UnreconciledPicos string
	InputTokens       int64
	OutputTokens      int64
	Pseudonym         string
	UpdateAtMs        int64
}

var scrubKeys = []string{
	"password", "passwd", "pwd", "secret", "token", "prompt", "completion",
	"apikey", "authorization", "cookie", "credential", "privatekey",
	"signingkey", "sessionkey", "dsn", "connectionstring", "databaseurl",
	"webhookurl", "bearer", "jwt",
}

func normalizeScrubKey(k string) string {
	k = strings.ToLower(k)
	k = strings.ReplaceAll(k, "-", "")
	k = strings.ReplaceAll(k, "_", "")
	return k
}

// ScrubExportValue drops secret/prompt-bearing keys recursively
// (BRULE-025 metadata-only, BRULE-054). Non-object values pass
// through; nested objects/arrays are filtered in place by copy.
func ScrubExportValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			lk := normalizeScrubKey(k)
			scrubbed := false
			for _, bad := range scrubKeys {
				if strings.Contains(lk, bad) {
					scrubbed = true
					break
				}
			}
			if scrubbed {
				continue
			}
			out[k] = ScrubExportValue(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = ScrubExportValue(val)
		}
		return out
	default:
		return v
	}
}

func scrubMetadataJSON(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return map[string]any{}
	}
	if cleaned, ok := ScrubExportValue(obj).(map[string]any); ok {
		return cleaned
	}
	return map[string]any{}
}

func ocfsSeverityID(eventType string) int {
	et := strings.ToLower(eventType)
	switch {
	case strings.Contains(et, "kill_switch") || strings.Contains(et, "quarantine") || strings.Contains(et, "policy.violation"):
		return 5 // critical
	case strings.Contains(et, "budget.exhausted") || strings.Contains(et, "degraded"):
		return 4 // high
	case strings.Contains(et, "threshold") || strings.Contains(et, "expiring"):
		return 3 // medium
	default:
		return 2 // low
	}
}

// MapOCSF renders one audit row as an OCSF v1.3-style detection
// finding carrying the hash-chain proofs in unmapped (FEAT-117).
func MapOCSF(row AuditExportRow) map[string]any {
	return map[string]any{
		"category_uid": 9,
		"class_uid":    1001,
		"type_uid":     100101,
		"activity_id":  1,
		"severity_id":  ocfsSeverityID(row.EventType),
		"time":         row.CreatedAtMs * 1_000_000,
		"timestamp":    time.UnixMilli(row.CreatedAtMs).UTC().Format(time.RFC3339),
		"message":      row.EventType,
		"actor": map[string]any{
			"type": row.ActorKind,
			"user": map[string]any{"uid": row.ActorID},
		},
		"resources": []any{
			map[string]any{"type": row.TargetType, "name": row.TargetType, "uid": row.TargetID},
		},
		"delta": scrubMetadataJSON(row.MetadataJSON),
		"metadata": map[string]any{
			"product":  map[string]any{"vendor_name": "Tanpopo", "name": "AI Gateway"},
			"profiles": []any{},
		},
		"unmapped": map[string]any{
			"chain_key":   row.ChainKey,
			"seq_no":      row.SeqNo,
			"entry_point": row.EntryPoint,
			"prev_hash":   row.PrevHash,
			"entry_hash":  row.EntryHash,
			"event_type":  row.EventType,
		},
	}
}

// FormatCEF renders one audit row as CEF (ArcSight) with the chain
// proofs as extensions. Values escape CEF separators.
func FormatCEF(row AuditExportRow) string {
	esc := func(s string) string {
		r := strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\r", "\\r", "=", "\\=", "|", "\\|")
		return r.Replace(s)
	}
	return fmt.Sprintf("CEF:0|Tanpopo|AI Gateway|1.0|%s|%s|%d|rt=%d src=%s chain_key=%s seq_no=%d entry_hash=%s prev_hash=%s",
		esc(row.EventType), esc(row.EventType), ocfsSeverityID(row.EventType), row.CreatedAtMs,
		esc(row.EntryPoint), esc(row.ChainKey), row.SeqNo, row.EntryHash, row.PrevHash)
}

// MapDatadog renders one audit row for Datadog Logs/SIEM intake.
func MapDatadog(row AuditExportRow) map[string]any {
	status := "info"
	if ocfsSeverityID(row.EventType) >= 5 {
		status = "error"
	} else if ocfsSeverityID(row.EventType) == 4 {
		status = "warn"
	}
	out := map[string]any{
		"status":   status,
		"message":  row.EventType,
		"service":  "tanpopo",
		"host":     row.ChainKey,
		"ddsource": "tanpopo-audit",
		"tags":     []string{"entry_point:" + row.EntryPoint},
		"audit": map[string]any{
			"seq_no":     row.SeqNo,
			"entry_hash": row.EntryHash,
			"prev_hash":  row.PrevHash,
			"actor_id":   row.ActorID,
			"target_id":  row.TargetID,
		},
	}
	for k, v := range scrubMetadataJSON(row.MetadataJSON) {
		out["meta_"+k] = v
	}
	return out
}

var picoPerUSD = big.NewInt(1_000_000_000_000)

// PicosToDecimalString converts a decimal pico string (1 USD =
// 10^12 picos) to a USD decimal string with exact integer math.
func PicosToDecimalString(picos string) (string, error) {
	s := strings.TrimSpace(picos)
	if s == "" {
		s = "0"
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("%w: picos must be unsigned decimal digits", ErrInvalidChatOps)
		}
	}
	if len(s) > 38 {
		return "", fmt.Errorf("%w: picos exceed 38 digits", ErrInvalidChatOps)
	}
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return "", fmt.Errorf("%w: picos parse failed", ErrInvalidChatOps)
	}
	whole := new(big.Int)
	frac := new(big.Int)
	whole.QuoRem(n, picoPerUSD, frac)
	fracStr := frac.String()
	for len(fracStr) < 12 {
		fracStr = "0" + fracStr
	}
	return whole.String() + "." + fracStr, nil
}

type focusTier struct {
	accuracy string
	picos    string
}

// MapFOCUS renders FOCUS 1.1 cost rows — one per nonzero usage
// accuracy tier (BRULE-017 strict separation) with psu_*
// pseudonyms preserved and zero prompt/secret content. Malformed
// pico tiers fail closed with an error (never silently dropped).
func MapFOCUS(row RollupRow) ([]map[string]any, error) {
	tiers := []focusTier{
		{"ACTUAL", row.ExactPicos},
		{"ESTIMATED", row.EstimatedPicos},
		{"UNRECONCILED", row.UnreconciledPicos},
	}
	periodStart := time.UnixMilli(row.BucketStartMs).UTC().Format(time.RFC3339)
	rows := []map[string]any{}
	for _, tier := range tiers {
		amount, err := PicosToDecimalString(tier.picos)
		if err != nil {
			return nil, fmt.Errorf("notification: FOCUS tier %s: %w", tier.accuracy, err)
		}
		if amount == "0.000000000000" {
			continue
		}
		rows = append(rows, map[string]any{
			"charge_type":         "Usage",
			"charge_category":     "AI",
			"charge_class":        "Regular",
			"publisher_id":        "tanpopo",
			"sku_id":              row.LogicalModelSlug,
			"resource_id":         row.VirtualKeyID,
			"subaccount_id":       row.OrgID,
			"project_id":          row.ProjectID,
			"env_id":              row.EnvID,
			"charge_period_start": periodStart,
			"usage_quantity":      row.InputTokens + row.OutputTokens,
			"usage_unit":          "tokens",
			"request_count":       row.RequestCount,
			"list_cost":           amount,
			"contracted_cost":     amount,
			"billed_cost":         amount,
			"billing_currency":    "USD",
			"usage_accuracy":      tier.accuracy,
			"psu_pseudonym":       row.Pseudonym,
			"bucket_start_ms":     row.BucketStartMs,
		})
	}
	return rows, nil
}

// focusColumns is the stable Snowflake target column list (in
// MapFOCUS key order for statement building).
var focusColumns = []string{
	"charge_type", "charge_category", "charge_class", "publisher_id",
	"sku_id", "resource_id", "subaccount_id", "project_id", "env_id",
	"charge_period_start", "usage_quantity", "usage_unit",
	"request_count", "list_cost", "contracted_cost", "billed_cost",
	"billing_currency", "usage_accuracy", "psu_pseudonym",
	"bucket_start_ms",
}

// SnowflakeInsert builds one parameterized INSERT statement for
// FOCUS rows (Snowflake SQL REST API shape). Values ride params —
// never interpolated into the statement text.
func SnowflakeInsert(rows []map[string]any) (string, []any) {
	cols := strings.Join(focusColumns, ", ")
	placeholders := make([]string, len(focusColumns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	valueRows := make([]string, len(rows))
	params := make([]any, 0, len(rows)*len(focusColumns))
	for i, row := range rows {
		valueRows[i] = "(" + strings.Join(placeholders, ", ") + ")"
		for _, col := range focusColumns {
			params = append(params, row[col])
		}
	}
	stmt := "INSERT INTO TANPOPO.FOCUS_COSTS (" + cols + ") VALUES " + strings.Join(valueRows, ", ")
	return stmt, params
}

// SinkSender posts pre-rendered JSON bytes to one SIEM/warehouse
// endpoint with broker-synthesized auth. Unwired senders fail
// closed; only HTTP 2xx counts as delivered (watermark contract).
type SinkSender struct {
	EndpointFunc EndpointFunc
	KeyFunc      EndpointFunc
	HeaderName   string // default Authorization
	HeaderPrefix string // e.g. "Splunk ", "Bearer "
	HTTP         HTTPDoer
	WrapHEC      bool
	HECIndex     string
}

func (s SinkSender) post(ctx context.Context, payload []byte, wrapHEC bool) error {
	if s.EndpointFunc == nil || s.HTTP == nil {
		return ErrChatOpsNotConfigured
	}
	endpoint, zero1, err := s.EndpointFunc(ctx)
	if err != nil {
		return fmt.Errorf("notification: sink endpoint unavailable: %w", err)
	}
	if zero1 == nil {
		zero1 = func() {}
	}
	defer zero1()
	if strings.TrimSpace(endpoint) == "" {
		return ErrChatOpsNotConfigured
	}
	var key string
	var zero2 func() = func() {}
	if s.KeyFunc != nil {
		key, zero2, err = s.KeyFunc(ctx)
		if err != nil {
			return fmt.Errorf("notification: sink credential unavailable: %w", err)
		}
		if zero2 == nil {
			zero2 = func() {}
		}
	}
	defer func() {
		zero2()
		clearString(&key)
		clearString(&endpoint)
	}()
	body := payload
	if wrapHEC {
		var event any
		if err := json.Unmarshal(payload, &event); err != nil {
			return fmt.Errorf("%w: sink payload must be one JSON value", ErrInvalidChatOps)
		}
		host := ""
		if parsed, perr := url.Parse(endpoint); perr == nil {
			host = parsed.Hostname()
		}
		index := s.HECIndex
		if index == "" {
			index = "tanpopo"
		}
		wrapped, merr := json.Marshal(map[string]any{
			"time":       time.Now().Unix(),
			"host":       host,
			"sourcetype": "tanpopo:audit",
			"index":      index,
			"event":      event,
		})
		if merr != nil {
			return fmt.Errorf("%w: sink envelope encode: %v", ErrInvalidChatOps, merr)
		}
		body = wrapped
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return sanitizeEndpointError("notification: sink build request failed", err, endpoint, key)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		header := s.HeaderName
		if header == "" {
			header = "Authorization"
		}
		req.Header.Set(header, s.HeaderPrefix+key)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return sanitizeEndpointError("notification: sink transport failure", err, endpoint, key)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notification: sink returned status %d", resp.StatusCode)
	}
	return nil
}

// SendJSON posts one JSON payload verbatim.
func (s SinkSender) SendJSON(ctx context.Context, payload []byte) error {
	return s.post(ctx, payload, false)
}

// SplunkHECSender is a SinkSender bound to Splunk HEC envelope shape.
type SplunkHECSender struct {
	SinkSender
}

// NewSplunkHECSender wires a HEC sender with sourcetype
// tanpopo:audit and the vendor "Splunk <token>" auth form.
func NewSplunkHECSender(endpoint, token EndpointFunc, httpDoer HTTPDoer, index string) SplunkHECSender {
	return SplunkHECSender{SinkSender{
		EndpointFunc: endpoint,
		KeyFunc:      token,
		HeaderPrefix: "Splunk ",
		HTTP:         httpDoer,
		WrapHEC:      true,
		HECIndex:     index,
	}}
}

// SendJSON posts one event inside the HEC envelope.
func (s SplunkHECSender) SendJSON(ctx context.Context, payload []byte) error {
	return s.SinkSender.post(ctx, payload, true)
}

// NewBearerSinkSender wires Sentinel/Snowflake-style bearer sinks
// (token synthesized by the broker in production wiring).
func NewBearerSinkSender(endpoint, token EndpointFunc, httpDoer HTTPDoer) SinkSender {
	return SinkSender{EndpointFunc: endpoint, KeyFunc: token, HeaderPrefix: "Bearer ", HTTP: httpDoer}
}

// NewDatadogSinkSender wires Datadog intake (DD-API-KEY header).
func NewDatadogSinkSender(endpoint, apiKey EndpointFunc, httpDoer HTTPDoer) SinkSender {
	return SinkSender{EndpointFunc: endpoint, KeyFunc: apiKey, HeaderName: "DD-API-KEY", HTTP: httpDoer}
}

// SendFocusRows posts FOCUS rows as one Snowflake SQL REST
// statement JSON body: {"statement": ..., "parameters": [...]}.
func (s SinkSender) SendFocusRows(ctx context.Context, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	stmt, params := SnowflakeInsert(rows)
	payload, err := json.Marshal(map[string]any{
		"statement":  stmt,
		"parameters": params,
	})
	if err != nil {
		return fmt.Errorf("%w: snowflake encode: %v", ErrInvalidChatOps, err)
	}
	return s.SendJSON(ctx, payload)
}
