// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package testharness

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/sdk"
)

var validPluginSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ScaffoldOptions configures `tanpopo plugin init`.
type ScaffoldOptions struct {
	Name      string
	Namespace string
	Tier      string
	Dir       string
	Force     bool
	// Lang selects the polyglot authoring SDK starter (TP-IMP-0086):
	// go|rust|ts|ts-aot|yaml|sidecar-go. Empty preserves legacy behavior.
	Lang string
	// Category declares the 12-category contract (e.g. TOOL_CONNECTOR).
	// Empty preserves legacy behavior.
	Category string
}

// ScaffoldResult reports files created by ScaffoldExtension.
type ScaffoldResult struct {
	ExtensionID string   `json:"extension_id" yaml:"extension_id"`
	Tier        string   `json:"tier" yaml:"tier"`
	Lang        string   `json:"lang,omitempty" yaml:"lang,omitempty"`
	Category    string   `json:"category,omitempty" yaml:"category,omitempty"`
	OutputDir   string   `json:"output_dir" yaml:"output_dir"`
	Files       []string `json:"files" yaml:"files"`
	Status      string   `json:"status" yaml:"status"`
}

// ScaffoldExtension materializes a standalone Tier-1 Declarative or Tier-2 Wasm
// adapter workspace from binary-embedded SDK templates with zero network calls.
func ScaffoldExtension(opts ScaffoldOptions) (*ScaffoldResult, error) {
	name := strings.TrimSpace(opts.Name)
	if !validPluginSlugRe.MatchString(name) || strings.Contains(name, "..") {
		return nil, validationErr(fmt.Sprintf("invalid plugin name %q: must match ^[a-z0-9][a-z0-9._-]{0,62}$", opts.Name), nil)
	}

	tmplRoot, canonicalTier, oldID, oldSlug, err := resolveTemplateTier(opts.Tier)
	if err != nil {
		return nil, err
	}

	// CR R1: validate polyglot combos (language set, category lookup,
	// category-requires-language, tier matrix, TS snapshot fence)
	// BEFORE creating anything so rejected scaffolds leave no residue.
	langNorm := strings.ToLower(strings.TrimSpace(opts.Lang))
	categoryNorm := strings.ToUpper(strings.TrimSpace(opts.Category))
	if err := validatePolyglotCombo(langNorm, categoryNorm, canonicalTier); err != nil {
		return nil, err
	}

	outDir := strings.TrimSpace(opts.Dir)
	if outDir == "" {
		outDir = name
	}
	if info, statErr := os.Lstat(outDir); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, securityErr(fmt.Sprintf("target directory %q cannot be a symlink", outDir), nil)
		}
		if !info.IsDir() {
			return nil, validationErr(fmt.Sprintf("target path %q exists and is not a directory", outDir), nil)
		}
		entries, rerr := os.ReadDir(outDir)
		if rerr != nil {
			return nil, validationErr("read target directory", rerr)
		}
		if len(entries) > 0 && !opts.Force {
			return nil, validationErr(fmt.Sprintf("target directory %q is non-empty (pass --force to overwrite)", outDir), nil)
		}
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, validationErr("create target plugin directory", err)
	}

	namespace := strings.TrimSpace(opts.Namespace)
	if namespace == "" {
		namespace = "example"
	}
	if !validPluginSlugRe.MatchString(namespace) || strings.Contains(namespace, "..") {
		return nil, validationErr(fmt.Sprintf("invalid plugin namespace %q", opts.Namespace), nil)
	}
	extID := "@" + namespace + "/" + name
	var createdFiles []string

	err = fs.WalkDir(sdk.EmbeddedAssets, tmplRoot, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		rel := strings.TrimPrefix(path, tmplRoot)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			return nil
		}
		dstPath := filepath.Join(outDir, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		data, rerr := sdk.EmbeddedAssets.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if rel == "manifest.yaml" {
			txt := string(data)
			txt = strings.ReplaceAll(txt, oldID, extID)
			txt = strings.ReplaceAll(txt, oldSlug, name)
			data = []byte(txt)
		}
		if werr := os.WriteFile(dstPath, data, 0o644); werr != nil {
			return werr
		}
		createdFiles = append(createdFiles, rel)
		return nil
	})
	if err != nil {
		return nil, validationErr("copy embedded extension template", err)
	}

	lang := strings.ToLower(strings.TrimSpace(opts.Lang))
	category := strings.ToUpper(strings.TrimSpace(opts.Category))
	if lang != "" || category != "" {
		extra, perr := writePolyglotStarter(outDir, lang, category)
		if perr != nil {
			return nil, perr
		}
		createdFiles = append(createdFiles, extra...)
	}

	return &ScaffoldResult{
		ExtensionID: extID,
		Tier:        canonicalTier,
		Lang:        lang,
		Category:    category,
		OutputDir:   outDir,
		Files:       createdFiles,
		Status:      "CREATED",
	}, nil
}

// validatePolyglotCombo enforces scaffold-time combo rules (CR R1)
// before any filesystem writes: known language, known category +
// tier-matrix legality, category requires a language, and the TS
// JS-snapshot hot-hook fence for ROUTING_STRATEGY starters.
func validatePolyglotCombo(lang, category, canonicalTier string) error {
	if lang == "" && category == "" {
		return nil
	}
	if lang == "" {
		return validationErr(fmt.Sprintf("category %q requires --sdk-lang go|rust|ts|ts-aot|yaml|sidecar-go", category), nil)
	}
	switch lang {
	case SDKLanguageGo, SDKLanguageRust, SDKLanguageTS, SDKLanguageTSAOT, SDKLanguageYAML, SDKLanguageSidecar:
	default:
		return validationErr(fmt.Sprintf("unsupported lang %q: expected go|rust|ts|ts-aot|yaml|sidecar-go", lang), nil)
	}
	if category == "" {
		return nil
	}
	reg, ok := port.LookupCategory(port.ExtensionCategory(category))
	if !ok {
		return validationErr(fmt.Sprintf("unknown extension category %q: expected one of the 12 canonical categories", category), nil)
	}
	var tier port.ExecutionTier
	switch canonicalTier {
	case "declarative":
		tier = port.Tier1Declarative
	case "sandboxed_wasm":
		tier = port.Tier2Wasm
	default:
		return validationErr(fmt.Sprintf("unsupported scaffold tier %q", canonicalTier), nil)
	}
	if !reg.AllowsTier(tier) {
		return validationErr(fmt.Sprintf("category %s is not permitted on %s (scaffold tier %q)", category, tier, canonicalTier), nil)
	}
	if lang == SDKLanguageTS && category == string(port.CategoryRoutingStrategy) {
		return validationErr("Tier-TS-JSSnapshot must not bind ROUTING_STRATEGY/ScoreCandidates; use --sdk-lang ts-aot for routing starters", nil)
	}
	return nil
}

// writePolyglotStarter stamps tanpopo.sdk.json plus a minimal source stub
// for the requested authoring language (TP-IMP-0086, FEAT-102).
func writePolyglotStarter(outDir, lang, category string) ([]string, error) {
	if category == "" {
		category = "PROVIDER_ADAPTER"
	}
	if _, ok := port.LookupCategory(port.ExtensionCategory(category)); !ok {
		return nil, validationErr(fmt.Sprintf("unknown extension category %q: expected one of the 12 canonical categories", category), nil)
	}
	prof := SDKProfile{
		SDKLanguage:       lang,
		SDKVersion:        "1.1.0",
		ABIVersion:        "1.1",
		MinGatewayVersion: "0.1.0",
		Category:          category,
	}
	var stubRel, stubBody string
	switch lang {
	case SDKLanguageGo, SDKLanguageSidecar:
		stubRel, stubBody = "main.go", scaffoldGoStub
	case SDKLanguageRust:
		stubRel, stubBody = filepath.Join("src", "lib.rs"), scaffoldRustStub
	case SDKLanguageTS:
		stubRel, stubBody = filepath.Join("src", "index.ts"), scaffoldTSStub
	case SDKLanguageTSAOT:
		prof.SDKLanguage = SDKLanguageTS
		prof.TSProfile = TSProfileAOT
		stubRel, stubBody = filepath.Join("src", "index.ts"), scaffoldTSStub
	case SDKLanguageYAML:
		// Declarative-only starter: no guest source.
	case "":
		return nil, validationErr("polyglot starter requires --lang go|rust|ts|ts-aot|yaml|sidecar-go (or pass --category with --lang)", nil)
	default:
		return nil, validationErr(fmt.Sprintf("unsupported lang %q: expected go|rust|ts|ts-aot|yaml|sidecar-go", lang), nil)
	}
	raw, err := json.MarshalIndent(prof, "", "  ")
	if err != nil {
		return nil, validationErr("encode SDK profile", err)
	}
	created := []string{SDKProfileFileName}
	if werr := os.WriteFile(filepath.Join(outDir, SDKProfileFileName), append(raw, '\n'), 0o644); werr != nil {
		return nil, validationErr("write SDK profile", werr)
	}
	// Tier-TS-JSSnapshot starters must not bind the hot chunk hook
	// (DOM-17 §2.3): drop transform_stream_chunk from the copied
	// template manifest so the scaffold validates out of the box.
	// TS-AOT starters bind it legitimately and keep the hook.
	if lang == SDKLanguageTS {
		manifestPath := filepath.Join(outDir, "manifest.yaml")
		if mraw, rerr := os.ReadFile(manifestPath); rerr == nil {
			lines := strings.Split(string(mraw), "\n")
			kept := lines[:0]
			for _, line := range lines {
				if strings.Contains(line, "transform_stream_chunk") {
					continue
				}
				kept = append(kept, line)
			}
			if werr := os.WriteFile(manifestPath, []byte(strings.Join(kept, "\n")), 0o644); werr != nil {
				return nil, validationErr("write TS starter manifest", werr)
			}
		}
	}
	if stubRel != "" {
		dst := filepath.Join(outDir, stubRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, validationErr("create starter source directory", err)
		}
		if werr := os.WriteFile(dst, []byte(stubBody), 0o644); werr != nil {
			return nil, validationErr("write starter source", werr)
		}
		created = append(created, filepath.ToSlash(stubRel))
	}
	return created, nil
}

const scaffoldGoStub = `// Starter handler for the Tanpopo Go SDK (sdk/go). Copy the sdk/go module
// contract types into your build (or vendor it) and replace handleTransform
// with your category logic. Credentials never enter guest memory: request
// them by slot name via HostSecretRef and let the host broker inject them.
package main

func handleTransform(payload []byte) ([]byte, error) {
	// Author logic goes here. payload is the canonical envelope JSON.
	return payload, nil
}

func main() {}
`

const scaffoldRustStub = `//! Starter handler for the Tanpopo Rust SDK (sdk/rust).
// Credentials never enter guest memory: request them by slot name via
// HostSecretRef and let the host broker inject them.

/// Entry point invoked by the host envelope dispatcher.
pub fn handle(op: &str, payload: &[u8]) -> Result<Vec<u8>, String> {
    match op {
        "transform_request" => Ok(payload.to_vec()),
        other => Err(format!("unsupported op {other}")),
    }
}
`

const scaffoldTSStub = `// Starter handler for @tanpopo/sdk-ts. Credentials never enter guest
// memory: request them by slot name via HostSecretRef and let the host
// broker inject them. Tier-TS-JSSnapshot guests must not bind
// ROUTING_STRATEGY or TransformStreamChunk (use the /aot entrypoint).

export interface TransformRequestInput {
  request_id: string;
  config_json?: string;
  normalized_request_json?: string;
}

export function handleTransform(input: TransformRequestInput): string {
  return input.normalized_request_json ?? "{}";
}
`

func resolveTemplateTier(rawTier string) (tmplRoot, canonicalTier, oldID, oldSlug string, err error) {
	norm := strings.ToLower(strings.TrimSpace(rawTier))
	switch norm {
	case "", "1", "tier1", "declarative", "declarative_t1":
		return "templates/tier1-declarative", "declarative", "@example/starter-declarative-adapter", "starter-declarative", nil
	case "2", "tier2", "wasm", "sandboxed_wasm", "wasm_sandbox_t2":
		return "templates/tier2-wasm", "sandboxed_wasm", "@example/starter-wasm-adapter", "starter-wasm", nil
	default:
		return "", "", "", "", validationErr(fmt.Sprintf("unsupported tier %q: expected 1|declarative or 2|wasm", rawTier), nil)
	}
}
