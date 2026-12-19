// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tpkg

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
)

var (
	packageIDRe    = regexp.MustCompile(`^(@[a-z0-9][a-z0-9-]*/)?[a-z0-9][a-z0-9._-]{1,63}$`)
	semverRe       = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	keyIDRe        = regexp.MustCompile(`^[a-zA-Z0-9._:-]{3,64}$`)
	slotNameRe     = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	headerNameRe   = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,64}$")
	bannedHeaderRe = regexp.MustCompile(`^([Cc][Oo][Oo][Kk][Ii][Ee]2?|[Ss][Ee][Tt]-[Cc][Oo][Oo][Kk][Ii][Ee]2?|[Hh][Oo][Ss][Tt]|[Tt][Rr][Aa][Nn][Ss][Ff][Ee][Rr]-[Ee][Nn][Cc][Oo][Dd][Ii][Nn][Gg]|[Cc][Oo][Nn][Nn][Ee][Cc][Tt][Ii][Oo][Nn]|[Kk][Ee][Ee][Pp]-[Aa][Ll][Ii][Vv][Ee]|[Uu][Pp][Gg][Rr][Aa][Dd][Ee]|[Tt][Ee]|[Tt][Rr][Aa][Ii][Ll][Ee][Rr]|[Pp][Rr][Oo][Xx][Yy]-.*)$`)
	hostPatternRe  = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$|^(\d{1,3}\.){3}\d{1,3}$`)
)

var validCategories = map[string]bool{
	"PROVIDER_ADAPTER": true, "AUTH_PROVIDER": true, "ROUTING_STRATEGY": true,
	"GUARDRAIL_PROCESSOR": true, "CACHE_STRATEGY": true, "CONTEXT_TRANSFORMER": true,
	"TELEMETRY_EXPORTER": true, "NOTIFICATION_SINK": true, "CATALOG_FEED": true,
	"TOOL_CONNECTOR": true, "AGENT_MIDDLEWARE": true, "SOLUTION_PACK": true,
}

var validLicenses = map[string]bool{
	"Apache-2.0": true, "MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "ISC": true, "0BSD": true,
}

// unsignedPayload builds the JCS map whose canonical bytes feed the
// tree digest (envelope minus tree_merkle_sha256 and signatures).
func (m *Manifest) unsignedPayload() map[string]any {
	files := make([]any, 0, len(m.Files))
	for _, f := range m.Files {
		files = append(files, map[string]any{
			"path": f.Path, "mode": f.Mode, "size_bytes": f.SizeBytes, "sha256": f.SHA256,
		})
	}
	hosts := m.AllowedHosts
	if hosts == nil {
		hosts = []string{}
	}
	slots := make([]any, 0, len(m.SecretSlots))
	for _, s := range m.SecretSlots {
		slot := map[string]any{"slot_name": s.SlotName, "target_location": s.TargetLocation}
		if s.HeaderOrParamName != "" {
			slot["header_or_param_name"] = s.HeaderOrParamName
		}
		slots = append(slots, slot)
	}
	payload := map[string]any{
		"envelope_version":         m.EnvelopeVersion,
		"package_id":               m.PackageID,
		"version":                  m.Version,
		"category":                 m.Category,
		"execution_tier":           m.ExecutionTier,
		"abi_version":              m.ABIVersion,
		"min_gateway_version":      m.MinGatewayVersion,
		"license":                  m.License,
		"files":                    files,
		"total_uncompressed_bytes": m.TotalUncompressedBytes,
		"permissions": map[string]any{
			"network_egress":      map[string]any{"allowed_hosts": toAnyStrings(hosts)},
			"secret_slots":        slots,
			"max_memory_pages":    m.MaxMemoryPages,
			"max_call_timeout_ms": m.MaxCallTimeoutMs,
		},
	}
	if m.SDKProfile != "" {
		payload["sdk_profile"] = m.SDKProfile
	}
	return payload
}

func toAnyStrings(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// ComputeTreeMerkleSHA256 returns hex(SHA256(treeDomain || JCS(unsigned))).
func (m *Manifest) ComputeTreeMerkleSHA256() (string, error) {
	canon, err := jcs.CanonicalizeValue(m.unsignedPayload())
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte(TreeDomainPrefix))
	h.Write(canon)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SigningInput builds the domain-separated Ed25519 signing input.
func SigningInput(treeMerkleHex, role, keyID, signedAtUTC string) []byte {
	return []byte(SignatureDomainPrefix + strings.ToLower(strings.TrimSpace(treeMerkleHex)) + "\x00" + role + "\x00" + keyID + "\x00" + signedAtUTC)
}

// BuildManifest constructs the unsigned envelope for files+meta,
// computes the tree root, and applies signers (possibly none).
func BuildManifest(files []FileEntry, meta PackageMeta, signers []Signer) (*Manifest, error) {
	envVersion := strings.TrimSpace(meta.EnvelopeVersion)
	if envVersion == "" {
		envVersion = EnvelopeVersionV1
	}
	m := &Manifest{
		EnvelopeVersion:   envVersion,
		PackageID:         strings.TrimSpace(meta.PackageID),
		Version:           strings.TrimSpace(meta.Version),
		Category:          strings.TrimSpace(meta.Category),
		ExecutionTier:     strings.TrimSpace(meta.ExecutionTier),
		SDKProfile:        strings.TrimSpace(meta.SDKProfile),
		ABIVersion:        strings.TrimSpace(meta.ABIVersion),
		MinGatewayVersion: strings.TrimSpace(meta.MinGatewayVersion),
		License:           strings.TrimSpace(meta.License),
		AllowedHosts:      append([]string(nil), meta.AllowedHosts...),
		SecretSlots:       append([]SecretSlotMeta(nil), meta.SecretSlots...),
		MaxMemoryPages:    meta.MaxMemoryPages,
		MaxCallTimeoutMs:  meta.MaxCallTimeoutMs,
		Signatures:        []ManifestSignature{},
	}
	if m.MaxMemoryPages == 0 {
		m.MaxMemoryPages = defaultMaxMemoryPages
	}
	if m.MaxCallTimeoutMs == 0 {
		m.MaxCallTimeoutMs = defaultMaxCallTimeoutMs
	}
	sort.Strings(m.AllowedHosts)
	var total int64
	for _, f := range files {
		m.Files = append(m.Files, ManifestFileEntry{Path: f.Path, Mode: f.Mode, SizeBytes: f.Size, SHA256: f.SHA256})
		total += f.Size
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	m.TotalUncompressedBytes = total
	if err := m.validateEnvelope(); err != nil {
		return nil, err
	}
	tree, err := m.ComputeTreeMerkleSHA256()
	if err != nil {
		return nil, fmt.Errorf("%w: compute tree: %v", ErrMerkleOrSignatureInvalid, err)
	}
	m.TreeMerkleSHA256 = tree
	for _, s := range signers {
		sig, serr := signWith(s, tree)
		if serr != nil {
			return nil, serr
		}
		m.Signatures = append(m.Signatures, sig)
	}
	if err := m.validateEnvelope(); err != nil {
		return nil, err
	}
	return m, nil
}

func signWith(s Signer, tree string) (ManifestSignature, error) {
	if len(s.Key) != ed25519.PrivateKeySize {
		return ManifestSignature{}, fmt.Errorf("%w: signer %q has invalid Ed25519 private key", ErrMerkleOrSignatureInvalid, s.KeyID)
	}
	if !keyIDRe.MatchString(s.KeyID) {
		return ManifestSignature{}, fmt.Errorf("%w: signer key_id %q invalid", ErrMerkleOrSignatureInvalid, s.KeyID)
	}
	switch s.Role {
	case RoleOfficialRoot, RoleVerifiedPublisher, RoleEnterpriseSigner:
	default:
		return ManifestSignature{}, fmt.Errorf("%w: signer role %q invalid", ErrMerkleOrSignatureInvalid, s.Role)
	}
	if strings.TrimSpace(s.SignedAtUTC) == "" {
		return ManifestSignature{}, fmt.Errorf("%w: signer %q missing signed_at_utc", ErrMerkleOrSignatureInvalid, s.KeyID)
	}
	raw := ed25519.Sign(s.Key, SigningInput(tree, s.Role, s.KeyID, s.SignedAtUTC))
	return ManifestSignature{
		KeyID: s.KeyID, Role: s.Role, Alg: "Ed25519", SignedAtUTC: s.SignedAtUTC,
		SigBase64: base64.StdEncoding.EncodeToString(raw),
	}, nil
}

// MarshalJCS serializes the full signed envelope as canonical JCS bytes.
func (m *Manifest) MarshalJCS() ([]byte, error) {
	sigs := make([]any, 0, len(m.Signatures))
	for _, s := range m.Signatures {
		sigs = append(sigs, map[string]any{
			"key_id": s.KeyID, "role": s.Role, "alg": s.Alg,
			"signed_at_utc": s.SignedAtUTC, "sig_base64": s.SigBase64,
		})
	}
	payload := m.unsignedPayload()
	payload["tree_merkle_sha256"] = m.TreeMerkleSHA256
	payload["signatures"] = sigs
	return jcs.CanonicalizeValue(payload)
}

type manifestWire struct {
	EnvelopeVersion        string              `json:"envelope_version"`
	PackageID              string              `json:"package_id"`
	Version                string              `json:"version"`
	Category               string              `json:"category"`
	ExecutionTier          string              `json:"execution_tier"`
	SDKProfile             string              `json:"sdk_profile"`
	ABIVersion             string              `json:"abi_version"`
	MinGatewayVersion      string              `json:"min_gateway_version"`
	License                string              `json:"license"`
	Files                  []ManifestFileEntry `json:"files"`
	TotalUncompressedBytes int64               `json:"total_uncompressed_bytes"`
	Permissions            struct {
		NetworkEgress struct {
			AllowedHosts []string `json:"allowed_hosts"`
		} `json:"network_egress"`
		SecretSlots []struct {
			SlotName          string `json:"slot_name"`
			TargetLocation    string `json:"target_location"`
			HeaderOrParamName string `json:"header_or_param_name"`
		} `json:"secret_slots"`
		MaxMemoryPages   int `json:"max_memory_pages"`
		MaxCallTimeoutMs int `json:"max_call_timeout_ms"`
	} `json:"permissions"`
	TreeMerkleSHA256 string              `json:"tree_merkle_sha256"`
	Signatures       []ManifestSignature `json:"signatures"`
}

// ParseManifest strictly decodes manifest.sig.jcs.json bytes and
// validates the envelope contract (schema rules incl. CTV-SEC-05).
func ParseManifest(raw []byte) (*Manifest, error) {
	if len(raw) == 0 || len(raw) > MaxManifestBytes {
		return nil, fmt.Errorf("%w: manifest size %d out of bounds", ErrMerkleOrSignatureInvalid, len(raw))
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var wire manifestWire
	if err := dec.Decode(&wire); err != nil {
		return nil, fmt.Errorf("%w: decode manifest: %v", ErrMerkleOrSignatureInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing tokens after manifest JSON value", ErrMerkleOrSignatureInvalid)
	}
	m := &Manifest{
		EnvelopeVersion: wire.EnvelopeVersion, PackageID: wire.PackageID, Version: wire.Version,
		Category: wire.Category, ExecutionTier: wire.ExecutionTier, SDKProfile: wire.SDKProfile,
		ABIVersion: wire.ABIVersion, MinGatewayVersion: wire.MinGatewayVersion, License: wire.License,
		Files: wire.Files, TotalUncompressedBytes: wire.TotalUncompressedBytes,
		AllowedHosts:   wire.Permissions.NetworkEgress.AllowedHosts,
		MaxMemoryPages: wire.Permissions.MaxMemoryPages, MaxCallTimeoutMs: wire.Permissions.MaxCallTimeoutMs,
		TreeMerkleSHA256: wire.TreeMerkleSHA256, Signatures: wire.Signatures,
	}
	for _, s := range wire.Permissions.SecretSlots {
		m.SecretSlots = append(m.SecretSlots, SecretSlotMeta{SlotName: s.SlotName, TargetLocation: s.TargetLocation, HeaderOrParamName: s.HeaderOrParamName})
	}
	if m.Signatures == nil {
		m.Signatures = []ManifestSignature{}
	}
	if err := m.validateEnvelope(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manifest) validateEnvelope() error {
	if m.EnvelopeVersion != EnvelopeVersionV1 && m.EnvelopeVersion != EnvelopeVersionV11 {
		return fmt.Errorf("%w: unsupported envelope_version %q", ErrMerkleOrSignatureInvalid, m.EnvelopeVersion)
	}
	if !packageIDRe.MatchString(m.PackageID) || len(m.PackageID) > 128 {
		return fmt.Errorf("%w: package_id %q invalid", ErrMerkleOrSignatureInvalid, m.PackageID)
	}
	if !semverRe.MatchString(m.Version) {
		return fmt.Errorf("%w: version %q is not semver", ErrMerkleOrSignatureInvalid, m.Version)
	}
	if !validCategories[m.Category] {
		return fmt.Errorf("%w: category %q invalid", ErrMerkleOrSignatureInvalid, m.Category)
	}
	switch m.ExecutionTier {
	case "TIER_1_DECLARATIVE", "TIER_2_WASM", "TIER_3_SIDECAR":
	default:
		return fmt.Errorf("%w: execution_tier %q invalid", ErrMerkleOrSignatureInvalid, m.ExecutionTier)
	}
	if m.Category == "SOLUTION_PACK" && m.ExecutionTier != "TIER_1_DECLARATIVE" {
		return fmt.Errorf("%w: SOLUTION_PACK must be TIER_1_DECLARATIVE", ErrMerkleOrSignatureInvalid)
	}
	if m.Category == "ROUTING_STRATEGY" && m.ExecutionTier != "TIER_2_WASM" {
		return fmt.Errorf("%w: ROUTING_STRATEGY must be TIER_2_WASM", ErrMerkleOrSignatureInvalid)
	}
	if m.ABIVersion != "1.0" && m.ABIVersion != "1.1" {
		return fmt.Errorf("%w: abi_version %q invalid", ErrMerkleOrSignatureInvalid, m.ABIVersion)
	}
	if !semverRe.MatchString(m.MinGatewayVersion) {
		return fmt.Errorf("%w: min_gateway_version %q invalid", ErrMerkleOrSignatureInvalid, m.MinGatewayVersion)
	}
	if !validLicenses[m.License] {
		return fmt.Errorf("%w: license %q not permissive-allowlisted", ErrMerkleOrSignatureInvalid, m.License)
	}
	if len(m.Files) == 0 || len(m.Files) > MaxEntries {
		return fmt.Errorf("%w: files count %d out of bounds", ErrMerkleOrSignatureInvalid, len(m.Files))
	}
	var sum int64
	seenLower := map[string]bool{}
	for i, f := range m.Files {
		if err := ValidateManifestPath(f.Path); err != nil {
			return err
		}
		if i > 0 && m.Files[i-1].Path >= f.Path {
			return fmt.Errorf("%w: files not strictly sorted at %q", ErrMerkleOrSignatureInvalid, f.Path)
		}
		lower := strings.ToLower(f.Path)
		if seenLower[lower] {
			return fmt.Errorf("%w: case-colliding file path %q", ErrMerkleOrSignatureInvalid, f.Path)
		}
		seenLower[lower] = true
		if f.Mode != ModeTextUTF8LF && f.Mode != ModeBinaryVerbatim {
			return fmt.Errorf("%w: file %q mode %q invalid", ErrMerkleOrSignatureInvalid, f.Path, f.Mode)
		}
		if want, ok := ClassModeForPath(f.Path); ok && want != f.Mode {
			return fmt.Errorf("%w: file %q mode %q conflicts with path class %q", ErrMerkleOrSignatureInvalid, f.Path, f.Mode, want)
		}
		if !sha256HexRe.MatchString(f.SHA256) {
			return fmt.Errorf("%w: file %q sha256 invalid", ErrMerkleOrSignatureInvalid, f.Path)
		}
		if f.SizeBytes < 0 || f.SizeBytes > MaxTotalUncompressedBytes {
			return fmt.Errorf("%w: file %q size out of bounds", ErrMerkleOrSignatureInvalid, f.Path)
		}
		sum += f.SizeBytes
	}
	if m.TotalUncompressedBytes != sum {
		return fmt.Errorf("%w: total_uncompressed_bytes %d != files sum %d", ErrMerkleOrSignatureInvalid, m.TotalUncompressedBytes, sum)
	}
	if sum <= 0 || sum > MaxTotalUncompressedBytes {
		return fmt.Errorf("%w: total size %d out of bounds", ErrArchiveQuotaExceeded, sum)
	}
	if m.TreeMerkleSHA256 != "" && !sha256HexRe.MatchString(m.TreeMerkleSHA256) {
		return fmt.Errorf("%w: tree_merkle_sha256 invalid", ErrMerkleOrSignatureInvalid)
	}
	if len(m.Signatures) > 8 {
		return fmt.Errorf("%w: signatures count %d exceeds 8", ErrMerkleOrSignatureInvalid, len(m.Signatures))
	}
	for _, s := range m.Signatures {
		if !keyIDRe.MatchString(s.KeyID) || s.Alg != "Ed25519" || s.SignedAtUTC == "" {
			return fmt.Errorf("%w: signature key_id/alg invalid", ErrMerkleOrSignatureInvalid)
		}
		switch s.Role {
		case RoleOfficialRoot, RoleVerifiedPublisher, RoleEnterpriseSigner:
		default:
			return fmt.Errorf("%w: signature role %q invalid", ErrMerkleOrSignatureInvalid, s.Role)
		}
		raw, derr := base64.StdEncoding.DecodeString(s.SigBase64)
		if derr != nil || len(raw) != ed25519.SignatureSize {
			return fmt.Errorf("%w: signature sig_base64 invalid length", ErrMerkleOrSignatureInvalid)
		}
	}
	if isReservedTanpopoPackage(m.PackageID) && len(m.Signatures) > 0 {
		// Signed reserved-namespace packages must carry OFFICIAL_ROOT.
		hasRoot := false
		for _, s := range m.Signatures {
			if s.Role == RoleOfficialRoot {
				hasRoot = true
			}
		}
		if !hasRoot {
			return fmt.Errorf("%w: @tanpopo/* package signatures must include OFFICIAL_ROOT", ErrMerkleOrSignatureInvalid)
		}
	}
	if err := validatePermissions(m); err != nil {
		return err
	}
	return nil
}

func isReservedTanpopoPackage(id string) bool {
	lower := strings.ToLower(id)
	if !strings.HasPrefix(lower, "@tanpopo") {
		return false
	}
	rest := lower[len("@tanpopo"):]
	return rest == "" || strings.HasPrefix(rest, "-") || strings.HasPrefix(rest, "/")
}

func validatePermissions(m *Manifest) error {
	if len(m.AllowedHosts) > 32 {
		return fmt.Errorf("%w: allowed_hosts exceeds 32", ErrMerkleOrSignatureInvalid)
	}
	for _, h := range m.AllowedHosts {
		// Local dev adapters declare host:port endpoints (e.g.
		// 127.0.0.1:11434); validate the host part.
		hostPart := h
		if idx := strings.LastIndex(h, ":"); idx > 0 {
			portPart := h[idx+1:]
			if portPart == "" || strings.Trim(portPart, "0123456789") != "" {
				return fmt.Errorf("%w: allowed_host %q invalid port", ErrMerkleOrSignatureInvalid, h)
			}
			portNum, perr := strconv.Atoi(portPart)
			if perr != nil || portNum < 1 || portNum > 65535 {
				return fmt.Errorf("%w: allowed_host %q port out of range", ErrMerkleOrSignatureInvalid, h)
			}
			hostPart = h[:idx]
		}
		if !hostPatternRe.MatchString(strings.ToLower(hostPart)) {
			return fmt.Errorf("%w: allowed_host %q invalid", ErrMerkleOrSignatureInvalid, h)
		}
	}
	if len(m.SecretSlots) > 16 {
		return fmt.Errorf("%w: secret_slots exceeds 16", ErrMerkleOrSignatureInvalid)
	}
	for _, s := range m.SecretSlots {
		if !slotNameRe.MatchString(s.SlotName) {
			return fmt.Errorf("%w: secret slot_name %q invalid", ErrMerkleOrSignatureInvalid, s.SlotName)
		}
		switch s.TargetLocation {
		case "HEADER", "QUERY_PARAM":
			if !headerNameRe.MatchString(s.HeaderOrParamName) || bannedHeaderRe.MatchString(s.HeaderOrParamName) {
				return fmt.Errorf("%w: secret slot %q header_or_param_name %q banned/invalid", ErrMerkleOrSignatureInvalid, s.SlotName, s.HeaderOrParamName)
			}
		case "HOST_CRYPTO_SIGN":
			if s.HeaderOrParamName != "" && bannedHeaderRe.MatchString(s.HeaderOrParamName) {
				return fmt.Errorf("%w: secret slot %q header %q banned", ErrMerkleOrSignatureInvalid, s.SlotName, s.HeaderOrParamName)
			}
		default:
			return fmt.Errorf("%w: secret slot %q target_location %q invalid", ErrMerkleOrSignatureInvalid, s.SlotName, s.TargetLocation)
		}
	}
	if m.MaxMemoryPages < 1 || m.MaxMemoryPages > 1024 {
		return fmt.Errorf("%w: max_memory_pages %d out of bounds", ErrMerkleOrSignatureInvalid, m.MaxMemoryPages)
	}
	if m.MaxCallTimeoutMs < 1 || m.MaxCallTimeoutMs > 50000 {
		return fmt.Errorf("%w: max_call_timeout_ms %d out of bounds", ErrMerkleOrSignatureInvalid, m.MaxCallTimeoutMs)
	}
	if m.Category == "ROUTING_STRATEGY" {
		if len(m.AllowedHosts) > 0 || len(m.SecretSlots) > 0 {
			return fmt.Errorf("%w: ROUTING_STRATEGY must declare zero egress hosts and secret slots", ErrMerkleOrSignatureInvalid)
		}
	}
	return nil
}
