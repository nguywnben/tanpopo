// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package guardrail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// ConnectorKind enumerates FEAT-056 external/sidecar neural guardrail
// connectors. Sidecar kinds run fully offline in-boundary; cloud
// kinds egress only scrubbed text (BR-056-03).
type ConnectorKind string

const (
	ConnectorONNXGLiNER  ConnectorKind = "ONNX_GLINER_SIDECAR"
	ConnectorNeMoSidecar ConnectorKind = "NEMO_SIDECAR"
	ConnectorBedrock     ConnectorKind = "BEDROCK"
	ConnectorAzureShield ConnectorKind = "AZURE_AI_SHIELD"
	ConnectorModelArmor  ConnectorKind = "MODEL_ARMOR"
	ConnectorLakera      ConnectorKind = "LAKERA"
)

// IsSidecar reports whether the connector never leaves the boundary.
func (k ConnectorKind) IsSidecar() bool {
	return k == ConnectorONNXGLiNER || k == ConnectorNeMoSidecar
}

// ConnectorConfig is the persisted connector declaration (LC-18).
type ConnectorConfig struct {
	ID                      string
	Kind                    ConnectorKind
	Model                   string
	Endpoint                string
	Region                  string
	MultiRegion             bool
	BAACovered              bool
	UpstreamZDRVerified     bool
	RestrictedJurisdictions []string
	BarredJurisdictions     []string
	LicenseAllowsUse        bool
	Enabled                 bool
	// References counts live policies/routes bound to this connector.
	References int
}

// OrgRequirements carries the org-side parity inputs (BR-056-02).
type OrgRequirements struct {
	Region     string
	RequireBAA bool
	RequireZDR bool
}

// ValidateForOrg enforces residency/BAA/ZDR parity and model license
// (403 residency_mismatch / 403 model_license_denied, AC-056-02).
func (c ConnectorConfig) ValidateForOrg(org OrgRequirements) *BlockError {
	residency := &BlockError{Code: CodeResidencyMismatch, Status: 403}
	license := &BlockError{Code: CodeModelLicenseDenied, Status: 403}
	for _, j := range c.BarredJurisdictions {
		if org.Region != "" && strings.EqualFold(org.Region, j) {
			return license
		}
	}
	if !c.LicenseAllowsUse {
		return license
	}
	// Jurisdiction-tagged model restrictions (including
	// restricted_jurisdictions tagging such as Llama Guard 4 in the
	// EU) are license bars per AC-056-02, not residency mismatches.
	for _, j := range c.RestrictedJurisdictions {
		if org.Region != "" && strings.EqualFold(org.Region, j) {
			return license
		}
	}
	if org.Region != "" && c.Region != "" && !c.MultiRegion &&
		!strings.EqualFold(org.Region, c.Region) {
		return residency
	}
	if org.RequireBAA && !c.BAACovered {
		return residency
	}
	if org.RequireZDR && !c.UpstreamZDRVerified {
		return residency
	}
	return nil
}

// Connector scans already-scrubbed text. Implementations must never
// receive raw secret/PII spans (Pipeline enforces the order).
type Connector interface {
	Scan(ctx context.Context, scrubbedText string) ([]Finding, error)
	Config() ConnectorConfig
}

// SidecarConnector is the offline Tier-3 sidecar shape (ONNX GLiNER /
// NeMo): an injected in-process detector, zero network egress.
type SidecarConnector struct {
	cfg    ConnectorConfig
	detect func(text string) []Finding
}

func NewSidecarConnector(cfg ConnectorConfig, detect func(text string) []Finding) *SidecarConnector {
	return &SidecarConnector{cfg: cfg, detect: detect}
}

func (c *SidecarConnector) Config() ConnectorConfig { return c.cfg }

func (c *SidecarConnector) Scan(_ context.Context, scrubbedText string) ([]Finding, error) {
	if c.detect == nil {
		return nil, fmt.Errorf("guardrail: sidecar detector unwired for %s", c.cfg.ID)
	}
	return c.detect(scrubbedText), nil
}

// HTTPDoer is the injected SSRF-guarded transport seam (production
// wiring injects the egress-guarded client; never http.DefaultClient).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// HTTPConnector is a cloud guardrail SaaS connector (Bedrock, Azure,
// ModelArmor, Lakera). It POSTs only scrubbed text as JSON.
type HTTPConnector struct {
	cfg    ConnectorConfig
	client HTTPDoer
}

func NewHTTPConnector(cfg ConnectorConfig, client HTTPDoer) *HTTPConnector {
	return &HTTPConnector{cfg: cfg, client: client}
}

func (c *HTTPConnector) Config() ConnectorConfig { return c.cfg }

type httpScanRequest struct {
	Text string `json:"text"`
}

type httpScanResponse struct {
	Flagged   bool   `json:"flagged"`
	Category  string `json:"category,omitempty"`
	ByteStart int    `json:"byte_start,omitempty"`
	ByteEnd   int    `json:"byte_end,omitempty"`
}

func (c *HTTPConnector) Scan(ctx context.Context, scrubbedText string) ([]Finding, error) {
	if c.client == nil {
		return nil, fmt.Errorf("guardrail: http connector %s has no guarded client", c.cfg.ID)
	}
	if c.cfg.Endpoint == "" {
		return nil, fmt.Errorf("guardrail: http connector %s missing endpoint", c.cfg.ID)
	}
	body, err := json.Marshal(httpScanRequest{Text: scrubbedText})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("guardrail: connector %s status %d", c.cfg.ID, resp.StatusCode)
	}
	var out httpScanResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if !out.Flagged {
		return nil, nil
	}
	cat := Category(out.Category)
	if cat == "" {
		cat = CatNeuralInjection
	}
	return []Finding{{
		Category:     cat,
		Class:        cat.ClassificationOf(),
		ByteStart:    out.ByteStart,
		ByteEnd:      out.ByteEnd,
		DigestSHA256: digestOf(scrubbedText),
	}}, nil
}

// Registry is the in-memory connector store backing admin CRUD.
// Delete is guarded by live references (409 resource_in_use).
type Registry struct {
	mu        sync.Mutex
	items     map[string]ConnectorConfig
	instances map[string]Connector
}

func NewRegistry() *Registry {
	return &Registry{items: make(map[string]ConnectorConfig), instances: make(map[string]Connector)}
}

// DefaultRegistry is the process-wide connector registry shared by
// the admin CRUD handlers (which store declarations) and the ingress
// pre-egress pipeline (which consults enabled connectors live).
var DefaultRegistry = NewRegistry()

// PutConnector registers a live connector instance (detector/client
// wired by service composition) alongside its declaration.
func (r *Registry) PutConnector(conn Connector) {
	if conn == nil {
		return
	}
	cfg := conn.Config()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[cfg.ID] = cfg
	r.instances[cfg.ID] = conn
}

// ConnectorFor returns the live instance for cfg, or a nil-backed
// connector of the cfg kind whose Scan fails closed (503 upstream).
func (r *Registry) ConnectorFor(cfg ConnectorConfig) Connector {
	r.mu.Lock()
	defer r.mu.Unlock()
	if inst, ok := r.instances[cfg.ID]; ok {
		return inst
	}
	if cfg.Kind.IsSidecar() {
		return NewSidecarConnector(cfg, nil)
	}
	return NewHTTPConnector(cfg, nil)
}

// ProvisionHTTPConnectors registers live HTTP connector instances
// for enabled declarations using the injected guarded-client
// factory (ruling item 3: construction stays inside this package's
// consumers; the factory supplies the SSRF-guarded transport).
// It returns the number provisioned. Sidecars are left fail-closed
// until a detector is provisioned through PutConnector.
func (r *Registry) ProvisionHTTPConnectors(clientFor func(cfg ConnectorConfig) (HTTPDoer, error)) int {
	if clientFor == nil {
		return 0
	}
	r.mu.Lock()
	var cfgs []ConnectorConfig
	for _, cfg := range r.items {
		if cfg.Enabled && !cfg.Kind.IsSidecar() && cfg.Endpoint != "" {
			cfgs = append(cfgs, cfg)
		}
	}
	r.mu.Unlock()
	provisioned := 0
	for _, cfg := range cfgs {
		client, err := clientFor(cfg)
		if err != nil || client == nil {
			continue
		}
		r.PutConnector(NewHTTPConnector(cfg, client))
		provisioned++
	}
	return provisioned
}

// EnabledConnectors returns live connectors for enabled declarations.
func (r *Registry) EnabledConnectors() []Connector {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Connector
	for _, cfg := range r.items {
		if !cfg.Enabled {
			continue
		}
		if inst, ok := r.instances[cfg.ID]; ok {
			out = append(out, inst)
			continue
		}
		if cfg.Kind.IsSidecar() {
			out = append(out, NewSidecarConnector(cfg, nil))
		} else {
			out = append(out, NewHTTPConnector(cfg, nil))
		}
	}
	return out
}

func (r *Registry) Put(cfg ConnectorConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[cfg.ID] = cfg
}

func (r *Registry) Get(id string) (ConnectorConfig, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg, ok := r.items[id]
	return cfg, ok
}

func (r *Registry) List() []ConnectorConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ConnectorConfig, 0, len(r.items))
	for _, cfg := range r.items {
		out = append(out, cfg)
	}
	return out
}

// Delete removes a connector unless live references bind it.
func (r *Registry) Delete(id string) *BlockError {
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg, ok := r.items[id]
	if !ok {
		return nil
	}
	if cfg.References > 0 {
		return &BlockError{Code: CodeResourceInUse, Status: 409}
	}
	delete(r.items, id)
	delete(r.instances, id)
	return nil
}

// Pipeline is the multi-stage pre-egress pipeline (FEAT-054):
// stage-1 deterministic in-boundary scan ALWAYS completes before
// any connector egress (BRULE-026), sequentially and fail-closed.
type Pipeline struct {
	Scanner    *Scanner
	Mode       Mode
	Class      Classification
	connectors []Connector
}

func DefaultPipeline() *Pipeline {
	return &Pipeline{Scanner: &Scanner{}, Mode: ModeFailClosed, Class: ClassSecretLeakPrevention}
}

func (p *Pipeline) scanner() *Scanner {
	if p.Scanner != nil {
		return p.Scanner
	}
	return &Scanner{}
}

// WithConnectors registers external/sidecar connectors in order.
func (p *Pipeline) WithConnectors(cs ...Connector) *Pipeline {
	p.connectors = append(p.connectors, cs...)
	return p
}

// ScanText runs stage-1 deterministic scanning only.
func (p *Pipeline) ScanText(text string) ([]Finding, *BlockError) {
	findings := p.scanner().Scan(text)
	if len(findings) > 0 {
		return findings, BlockForFindings(findings)
	}
	return findings, nil
}

// ScanWithConnectors enforces BR-056-03 ordering: secret/GlassWorm
// findings block before 1 byte reaches any connector; PII spans are
// tokenized (REVERSIBLE_TOKENIZE_RAM) so external SaaS receives only
// <TOKEN_NN> placeholders. Connector failure fails closed with
// 503 guardrail_unavailable (AC-136-02 mandatory-detector rule).
// The returned tokenizer (when non-nil) must be Closed by the caller.
func (p *Pipeline) ScanWithConnectors(ctx context.Context, text string) ([]Finding, *Tokenizer, *BlockError) {
	scanner := p.scanner()
	spans := scanner.scanSpans(text)
	for _, sp := range spans {
		cat := sp.category
		if strings.HasPrefix(string(cat), "secret_") || cat == CatGlassWormTags || cat == CatBidiControls {
			return nil, nil, BlockForFindings(scanner.Scan(text))
		}
	}
	tok := NewTokenizer(scanner)
	scrubbed := tok.Tokenize(text)
	findings := scanner.Scan(text)
	for _, conn := range p.connectors {
		if !conn.Config().Enabled {
			continue
		}
		got, err := conn.Scan(ctx, scrubbed)
		if err != nil {
			tok.Close()
			return nil, nil, &BlockError{Code: CodeGuardrailUnavailable, Status: 503}
		}
		findings = append(findings, got...)
	}
	if len(findings) > 0 {
		// Neural findings on scrubbed text still block egress to the LLM.
		if berr := BlockForFindings(findings); berr != nil && hasNeuralBlocking(findings) {
			tok.Close()
			return findings, nil, berr
		}
	}
	return findings, tok, nil
}

func hasNeuralBlocking(findings []Finding) bool {
	for _, f := range findings {
		if f.Category == CatNeuralInjection || f.Category == CatNeuralNE {
			return true
		}
	}
	return false
}
