// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package builtin deterministically packs Tanpopo's embedded official adapters
// into verified .tpkg archives and resolves tanpopo-builtin:// marketplace URIs
// without external network access.
package builtin

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"

	"github.com/nguywnben/tanpopo/extensions/official"
	"github.com/nguywnben/tanpopo/internal/extension/installer"
	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
	"github.com/nguywnben/tanpopo/internal/security/trust"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const (
	// SourceScheme identifies official adapter packages bundled directly in the binary.
	SourceScheme = "tanpopo-builtin://"
	// SigningDomain binds derived per-deployment Ed25519 root keys to built-in packages.
	SigningDomain = "tanpopo:builtin-official-root-ed25519:v1"
)

// ErrPackageNotFound indicates a requested tanpopo-builtin:// URI does not match any bundled adapter.
var ErrPackageNotFound = fmt.Errorf("%w: builtin official package not found", port.ErrNotFound)

// Package holds an embedded official extension package alongside its deterministic .tpkg archive.
type Package struct {
	Slug             string
	PackageID        string
	DisplayName      string
	Version          string
	ExecutionTier    string
	OriginTier       string
	SourceURI        string
	ArchiveSHA256    string
	ArchiveBytes     []byte
	TreeMerkleSHA256 string
	Summary          string
	Capabilities     []string
}

// Catalog holds all built-in official packages pre-validated and packed once at startup.
type Catalog struct {
	ordered     []*Package
	byURI       map[string]*Package
	releaseSigs map[string][]byte
}

// SignerFunc signs a canonical SignatureSigningPayload with an external test key.
type SignerFunc func(payload []byte) ([]byte, error)

// NewCatalog reads extensions/official assets from the binary, validates every
// manifest, and builds deterministic .tpkg archives in memory.
func NewCatalog() (*Catalog, error) {
	fsys := official.FS()
	slugs := official.CatalogSlugs()
	relSigs, err := loadEmbeddedReleaseSignatures()
	if err != nil {
		return nil, err
	}
	cat := &Catalog{
		ordered:     make([]*Package, 0, len(slugs)),
		byURI:       make(map[string]*Package, len(slugs)),
		releaseSigs: relSigs,
	}
	for _, slug := range slugs {
		pkg, err := buildOfficialPackage(fsys, slug)
		if err != nil {
			return nil, fmt.Errorf("builtin: build package %q: %w", slug, err)
		}
		cat.ordered = append(cat.ordered, pkg)
		cat.byURI[pkg.SourceURI] = pkg
	}
	return cat, nil
}

// Packages returns a shallow copy of the built-in package descriptors sorted by PackageID.
func (c *Catalog) Packages() []Package {
	if c == nil || len(c.ordered) == 0 {
		return nil
	}
	out := make([]Package, len(c.ordered))
	for i, pkg := range c.ordered {
		out[i] = Package{
			Slug:             pkg.Slug,
			PackageID:        pkg.PackageID,
			DisplayName:      pkg.DisplayName,
			Version:          pkg.Version,
			ExecutionTier:    pkg.ExecutionTier,
			OriginTier:       pkg.OriginTier,
			SourceURI:        pkg.SourceURI,
			ArchiveSHA256:    pkg.ArchiveSHA256,
			TreeMerkleSHA256: pkg.TreeMerkleSHA256,
			Summary:          pkg.Summary,
			Capabilities:     append([]string(nil), pkg.Capabilities...),
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].PackageID < out[j].PackageID
	})
	return out
}

// ResolveStageRequest resolves a tanpopo-builtin://<slug>.tpkg URI, verifies its
// expected SHA-256 digest when supplied, and attaches an embedded offline release
// signature (or explicit test signer) when available without deriving keys from KEK.
func (c *Catalog) ResolveStageRequest(sourceURI, expectedSHA256 string, signer SignerFunc) (*installer.StageInstallRequest, func(), error) {
	if c == nil {
		return nil, nil, ErrPackageNotFound
	}
	trimmedURI := strings.TrimSpace(sourceURI)
	if !strings.HasPrefix(strings.ToLower(trimmedURI), SourceScheme) {
		return nil, nil, fmt.Errorf("%w: unsupported scheme %q", ErrPackageNotFound, trimmedURI)
	}
	lookupURI := SourceScheme + trimmedURI[len(SourceScheme):]
	pkg, ok := c.byURI[lookupURI]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", ErrPackageNotFound, trimmedURI)
	}

	exp := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if exp != "" {
		if len(exp) != len(pkg.ArchiveSHA256) || subtle.ConstantTimeCompare([]byte(exp), []byte(pkg.ArchiveSHA256)) != 1 {
			return nil, nil, fmt.Errorf("%w: expected=%s actual=%s", installer.ErrDigestMismatch, exp, pkg.ArchiveSHA256)
		}
	}

	var sig installer.ProvenanceSignature
	if signer != nil {
		payload := installer.SignatureSigningPayload(pkg.PackageID, pkg.Version, pkg.ArchiveSHA256)
		rawSig, err := signer(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("builtin: sign package %q: %w", pkg.PackageID, err)
		}
		sig.PublisherOrRootSig = rawSig
	} else {
		sigKey := strings.ToLower(pkg.PackageID) + "@" + pkg.Version + "#" + strings.ToLower(pkg.ArchiveSHA256)
		if relSig := c.releaseSigs[sigKey]; len(relSig) > 0 {
			sig.PublisherOrRootSig = append([]byte(nil), relSig...)
		}
	}

	return &installer.StageInstallRequest{
		ArchiveReader: bytes.NewReader(pkg.ArchiveBytes),
		Source: installer.SourceSpec{
			Kind:           installer.SourceKindLocalArchive,
			URI:            pkg.SourceURI,
			ExpectedSHA256: pkg.ArchiveSHA256,
		},
		Signature:                sig,
		TrustedBuiltinArchive:    true,
		ExpectedTreeMerkleSHA256: pkg.TreeMerkleSHA256,
	}, nil, nil
}

// TrustedBuiltinTreeSHA256 returns the compile-time ADR-CAND-04
// tree pin for a tanpopo-builtin:// URI (FND-010 Day-0 remedy).
func (c *Catalog) TrustedBuiltinTreeSHA256(sourceURI string) (string, bool) {
	if c == nil {
		return "", false
	}
	trimmedURI := strings.TrimSpace(sourceURI)
	if !strings.HasPrefix(strings.ToLower(trimmedURI), SourceScheme) {
		return "", false
	}
	lookupURI := SourceScheme + trimmedURI[len(SourceScheme):]
	pkg, ok := c.byURI[lookupURI]
	if !ok {
		return "", false
	}
	return pkg.TreeMerkleSHA256, true
}

var semverFindRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// EnvelopeMetaForManifest maps a validated manifest onto the tpkg
// envelope (shared by builtin packaging and `tanpopo plugin pack`).
func EnvelopeMetaForManifest(vm *installer.ValidatedManifest) tpkg.PackageMeta {
	return envelopeMeta(vm)
}

// envelopeMeta maps a validated manifest onto the tpkg envelope.
func envelopeMeta(vm *installer.ValidatedManifest) tpkg.PackageMeta {
	category := "PROVIDER_ADAPTER"
	switch vm.ExtensionKind {
	case installer.ExtensionKindProviderAdapter:
		category = "PROVIDER_ADAPTER"
	case installer.ExtensionKindAuthDriver:
		category = "AUTH_PROVIDER"
	case installer.ExtensionKindGuardrailPolicy:
		category = "GUARDRAIL_PROCESSOR"
	case installer.ExtensionKindTelemetryExporter:
		category = "TELEMETRY_EXPORTER"
	case installer.ExtensionKindNotificationSink:
		category = "NOTIFICATION_SINK"
	}
	execTier := "TIER_1_DECLARATIVE"
	switch vm.ExecutionTier {
	case installer.ExecutionTierDeclarativeT1:
		execTier = "TIER_1_DECLARATIVE"
	case installer.ExecutionTierWasmSandboxT2:
		execTier = "TIER_2_WASM"
	case installer.ExecutionTierIsolatedSidecarT3:
		execTier = "TIER_3_SIDECAR"
	}
	minGW := installer.ActiveCoreSemver
	if m := semverFindRe.FindString(vm.Manifest.Compatibility.CoreVersionRange); m != "" {
		minGW = m
	}
	license := strings.TrimSpace(vm.Manifest.Metadata.License)
	if license == "" {
		license = "Apache-2.0"
	}
	meta := tpkg.PackageMeta{
		PackageID:         vm.Manifest.Metadata.ID,
		Version:           vm.Manifest.Metadata.Version,
		Category:          category,
		ExecutionTier:     execTier,
		ABIVersion:        "1.1",
		MinGatewayVersion: minGW,
		License:           license,
		AllowedHosts:      append([]string(nil), vm.Permissions.AllowedHosts...),
	}
	if vm.Permissions.MaxMemoryMib > 0 {
		meta.MaxMemoryPages = vm.Permissions.MaxMemoryMib * 16
	}
	// Secret slots joined with auth-method binding modes.
	type authInfo struct{ mode, header string }
	authByID := map[string]authInfo{}
	for _, capItem := range vm.Manifest.Capabilities {
		for _, am := range capItem.AuthMethods {
			authByID[am.ID] = authInfo{mode: am.Mode, header: am.HeaderName}
		}
	}
	for _, slot := range vm.Manifest.SecretSlots {
		sm := tpkg.SecretSlotMeta{SlotName: slot.Slot, TargetLocation: "HOST_CRYPTO_SIGN"}
		for _, authID := range slot.RequiredForAuthMethods {
			info, ok := authByID[authID]
			if !ok {
				continue
			}
			if strings.EqualFold(info.mode, "host_crypto_sign") {
				sm.TargetLocation = "HOST_CRYPTO_SIGN"
				sm.HeaderOrParamName = info.header
			} else {
				sm.TargetLocation = "HEADER"
				sm.HeaderOrParamName = info.header
				if sm.HeaderOrParamName == "" {
					sm.HeaderOrParamName = "Authorization"
				}
			}
			break
		}
		meta.SecretSlots = append(meta.SecretSlots, sm)
	}
	return meta
}

func buildOfficialPackage(fsys fs.FS, slug string) (*Package, error) {
	files, err := tpkg.CollectCanonicalTree(fsys, slug)
	if err != nil {
		return nil, err
	}
	var manifestBytes []byte
	fileHashes := make(map[string]string, len(files))
	for _, f := range files {
		fileHashes[f.Path] = f.SHA256
		if f.Path == "manifest.yaml" || f.Path == "manifest.yml" {
			manifestBytes = f.Data
		}
	}
	vm, err := installer.ParseAndValidateManifest(manifestBytes, installer.DefaultValidationPolicy(), fileHashes)
	if err != nil {
		return nil, fmt.Errorf("validate manifest.yaml: %w", err)
	}
	packed, err := tpkg.PackTree(files, envelopeMeta(vm), nil)
	if err != nil {
		return nil, fmt.Errorf("pack canonical tree: %w", err)
	}

	caps := make([]string, 0, len(vm.Manifest.Capabilities))
	seen := make(map[string]struct{}, len(vm.Manifest.Capabilities))
	for _, capItem := range vm.Manifest.Capabilities {
		capType := strings.TrimSpace(capItem.Type)
		if capType == "" {
			continue
		}
		if _, ok := seen[capType]; !ok {
			seen[capType] = struct{}{}
			caps = append(caps, capType)
		}
	}

	displayName := strings.TrimSpace(vm.Manifest.Metadata.Name)
	if displayName == "" {
		displayName = vm.Manifest.Metadata.ID
	}

	return &Package{
		Slug:             slug,
		PackageID:        vm.Manifest.Metadata.ID,
		DisplayName:      displayName,
		Version:          vm.Manifest.Metadata.Version,
		ExecutionTier:    apiExecutionTier(vm.ExecutionTier),
		OriginTier:       trust.TierOfficial,
		SourceURI:        SourceScheme + slug + ".tpkg",
		ArchiveSHA256:    packed.ArchiveSHA256,
		ArchiveBytes:     packed.ArchiveBytes,
		TreeMerkleSHA256: packed.Manifest.TreeMerkleSHA256,
		Summary:          strings.TrimSpace(vm.Manifest.Metadata.Description),
		Capabilities:     caps,
	}, nil
}

func apiExecutionTier(sqlTier string) string {
	switch sqlTier {
	case installer.ExecutionTierDeclarativeT1:
		return "declarative"
	case installer.ExecutionTierWasmSandboxT2:
		return "sandboxed_wasm"
	case installer.ExecutionTierIsolatedSidecarT3:
		return "isolated_sidecar"
	default:
		return "declarative"
	}
}
