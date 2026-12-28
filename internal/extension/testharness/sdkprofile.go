// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package testharness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/port"
)

// SDKProfileFileName is the optional authoring-SDK declaration read by the
// offline toolchain (TP-IMP-0086, FEAT-102). It is a development-time file:
// the tpkg distributable allowlist excludes it from packages, while the
// pack CLI stamps its ABI/category/SDK fields into the .tpkg envelope.
const SDKProfileFileName = "tanpopo.sdk.json"

// SDK languages accepted in tanpopo.sdk.json (DOM-17 §2.3 polyglot matrix).
const (
	SDKLanguageGo       = "go"
	SDKLanguageRust     = "rust"
	SDKLanguageTS       = "ts"
	SDKLanguageTSAOT    = "ts-aot"
	SDKLanguageYAML     = "yaml"
	SDKLanguageSidecar  = "sidecar-go"
	TSProfileJSSnapshot = "js_snapshot"
	TSProfileAOT        = "aot"
)

// SDKProfile is the parsed tanpopo.sdk.json declaration.
type SDKProfile struct {
	SDKLanguage       string `json:"sdk_language"`
	SDKVersion        string `json:"sdk_version,omitempty"`
	ABIVersion        string `json:"abi_version,omitempty"`
	MinGatewayVersion string `json:"min_gateway_version,omitempty"`
	Category          string `json:"category,omitempty"`
	TSProfile         string `json:"ts_profile,omitempty"`
}

// EffectiveTSProfile resolves the TypeScript tier: bare `ts` is the
// QuickJS-ng JS-snapshot profile, `ts-aot` (or ts_profile=aot) is AOT.
func (p *SDKProfile) EffectiveTSProfile() string {
	if p.TSProfile != "" {
		return p.TSProfile
	}
	if p.SDKLanguage == SDKLanguageTSAOT {
		return TSProfileAOT
	}
	return TSProfileJSSnapshot
}

// LoadSDKProfile reads dir/tanpopo.sdk.json when present. The second
// result reports presence; absence is not an error (legacy projects
// predate the polyglot SDK declaration).
func LoadSDKProfile(dir string) (*SDKProfile, bool, error) {
	path := filepath.Join(dir, SDKProfileFileName)
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, validationErr("stat SDK profile", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, true, securityErr("tanpopo.sdk.json must be a regular file (symlinks prohibited)", nil)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, true, validationErr("read SDK profile", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var prof SDKProfile
	if err := dec.Decode(&prof); err != nil {
		return nil, true, validationErr("malformed tanpopo.sdk.json", err)
	}
	return &prof, true, nil
}

func parseSemverTriple(raw string) ([3]int, error) {
	var out [3]int
	if !schemaSemverRe.MatchString(raw) {
		return out, fmt.Errorf("not SemVer: %q", raw)
	}
	core := raw
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return out, fmt.Errorf("not SemVer: %q", raw)
		}
		out[i] = n
	}
	return out, nil
}

func semverGreater(a, b [3]int) bool {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func incompatibleABIError(reason string) error {
	return validationErr(fmt.Sprintf(
		"incompatible_extension_abi: %s (running gateway %s; upgrade the Tanpopo gateway or set abi_version \"1.1\"/\"1.0\" and min_gateway_version <= %s)",
		reason, installer.ActiveCoreSemver, installer.ActiveCoreSemver), nil)
}

// ValidateSDKProfile enforces the FEAT-102 SemVer ABI gate, the
// 12-category tier matrix, and the dual-tier TypeScript hot-hook fence
// (DOM-17 §2.3, BR-102-01..03) against a validated manifest.
func ValidateSDKProfile(prof *SDKProfile, vm *installer.ValidatedManifest) error {
	if prof == nil {
		return nil
	}
	switch prof.SDKLanguage {
	case SDKLanguageGo, SDKLanguageRust, SDKLanguageTS, SDKLanguageTSAOT, SDKLanguageYAML, SDKLanguageSidecar:
	default:
		return validationErr(fmt.Sprintf("unsupported sdk_language %q: expected go|rust|ts|ts-aot|yaml|sidecar-go", prof.SDKLanguage), nil)
	}
	if prof.SDKVersion != "" {
		if _, err := parseSemverTriple(prof.SDKVersion); err != nil {
			return validationErr(fmt.Sprintf("sdk_version %q must be valid SemVer", prof.SDKVersion), nil)
		}
	}
	switch prof.ABIVersion {
	case "", "1.0", "1.1":
	default:
		return incompatibleABIError(fmt.Sprintf("unsupported abi_version %q", prof.ABIVersion))
	}
	if prof.MinGatewayVersion != "" {
		minGW, err := parseSemverTriple(prof.MinGatewayVersion)
		if err != nil {
			return incompatibleABIError(fmt.Sprintf("min_gateway_version %q must be valid SemVer", prof.MinGatewayVersion))
		}
		running, _ := parseSemverTriple(installer.ActiveCoreSemver)
		if semverGreater(minGW, running) {
			return incompatibleABIError(fmt.Sprintf("min_gateway_version %s exceeds running gateway %s", prof.MinGatewayVersion, installer.ActiveCoreSemver))
		}
	}
	if prof.Category != "" {
		reg, ok := port.LookupCategory(port.ExtensionCategory(prof.Category))
		if !ok {
			return validationErr(fmt.Sprintf("unknown extension category %q", prof.Category), nil)
		}
		var tier port.ExecutionTier
		switch vm.ExecutionTier {
		case installer.ExecutionTierDeclarativeT1:
			tier = port.Tier1Declarative
		case installer.ExecutionTierWasmSandboxT2:
			tier = port.Tier2Wasm
		case installer.ExecutionTierIsolatedSidecarT3:
			tier = port.Tier3Sidecar
		default:
			return validationErr(fmt.Sprintf("unsupported execution tier %q", vm.ExecutionTier), nil)
		}
		if !reg.AllowsTier(tier) {
			return validationErr(fmt.Sprintf("category %s is not permitted on %s", prof.Category, tier), nil)
		}
	}
	if prof.SDKLanguage == SDKLanguageTS || prof.SDKLanguage == SDKLanguageTSAOT {
		switch prof.EffectiveTSProfile() {
		case TSProfileJSSnapshot, TSProfileAOT:
		default:
			return validationErr(fmt.Sprintf("unsupported ts_profile %q: expected js_snapshot|aot", prof.TSProfile), nil)
		}
		if prof.EffectiveTSProfile() == TSProfileJSSnapshot {
			hot := prof.Category == string(port.CategoryRoutingStrategy)
			if !hot {
				for _, hook := range vm.Manifest.Permissions.Hooks {
					if strings.Contains(hook, "transform_stream_chunk") {
						hot = true
						break
					}
				}
			}
			if hot {
				return securityErr("ts_snapshot_disallowed_on_hot_chunk_hook: Tier-TS-JSSnapshot must not bind ROUTING_STRATEGY/ScoreCandidates or TransformStreamChunk; use Tier-TS-AOT (@tanpopo/sdk-ts/aot)", nil)
			}
		}
	}
	return nil
}
