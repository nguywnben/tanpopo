// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package installer

import (
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/extension/lockfile"
	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
	"github.com/nguywnben/tanpopo/internal/security/trust"
)

func verifyStageProvenance(
	vm *ValidatedManifest,
	actualBundleSHA256, expectedBundleSHA256 string,
	sig ProvenanceSignature,
	keyring TrustedKeyring,
	trustedBuiltin bool,
) (*ProvenanceVerdict, error) {
	// Whenever a release/publisher signature is supplied, or for any external source,
	// run strict VerifyProvenance (CT-03 / CT-05) without bypass.
	if !trustedBuiltin || len(sig.PublisherOrRootSig) > 0 || vm == nil || !trust.IsReservedTanpopoNamespace(vm.Manifest.Metadata.ID) {
		return VerifyProvenance(vm, actualBundleSHA256, expectedBundleSHA256, sig, keyring)
	}

	// Binary-embedded official package with no offline release signature configured:
	// verify SHA-256 digest and any optional enterprise signature, and report
	// truthful unsigned provenance (signature_verified=false, origin_trust_tier=unverified_external).
	actualHex := strings.ToLower(strings.TrimSpace(actualBundleSHA256))
	expHex := strings.ToLower(strings.TrimSpace(expectedBundleSHA256))
	if expHex != "" {
		expBytes, err := hex.DecodeString(expHex)
		actualBytes, aerr := hex.DecodeString(actualHex)
		if err != nil || aerr != nil || len(expBytes) != 32 || len(actualBytes) != 32 || subtle.ConstantTimeCompare(expBytes, actualBytes) != 1 {
			return nil, fmt.Errorf("%w: bundle sha256 mismatch (expected %q, actual %q)", ErrDigestMismatch, expHex, actualHex)
		}
	}

	verdict := &ProvenanceVerdict{
		OriginTrustTier:   lockfile.TrustTierUnverifiedExternal,
		SignatureVerified: false,
		BundleSHA256:      actualHex,
	}
	if len(sig.EnterpriseSig) > 0 {
		if len(sig.EnterpriseSig) != ed25519.SignatureSize {
			return nil, fmt.Errorf("%w: invalid enterprise Ed25519 signature length", ErrInvalidSignature)
		}
		payload := SignatureSigningPayload(vm.Manifest.Metadata.ID, vm.Manifest.Metadata.Version, actualHex)
		entFP := ""
		for fp, pub := range keyring.EnterprisePublicKeys {
			if len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, payload, sig.EnterpriseSig) {
				entFP = fp
				break
			}
		}
		if entFP == "" {
			return nil, fmt.Errorf("%w: enterprise signature failed Ed25519 verification", ErrInvalidSignature)
		}
		verdict.EnterpriseSigned = true
		verdict.EnterpriseKeyFingerprint = entFP
		verdict.SigningKeyFingerprint = entFP
	}
	return verdict, nil
}

// ComputeKeyringEffectiveProvenance evaluates live keyring provenance for an installed/candidate version.
func ComputeKeyringEffectiveProvenance(canonicalName string, sigVerified bool, sigFP string, entSigned bool, entFP string, keyring trust.TrustedKeyring) (originTrust string, liveSigVerified bool, liveEntSigned bool, liveFP string) {
	derived := keyring.DerivePublicTrustTier(canonicalName, sigVerified, sigFP)
	liveSigVerified = derived == trust.TierOfficial || derived == trust.TierVerified
	liveEntSigned = keyring.DeriveEnterpriseSigned(sigVerified, entSigned, sigFP, entFP)
	if !liveSigVerified && liveEntSigned {
		liveEntFP := strings.ToLower(strings.TrimSpace(entFP))
		if liveEntFP == "" {
			liveEntFP = strings.ToLower(strings.TrimSpace(sigFP))
		}
		liveFP = liveEntFP
	} else if liveSigVerified {
		liveFP = strings.ToLower(strings.TrimSpace(sigFP))
	}
	return derived, liveSigVerified, liveEntSigned, liveFP
}

// trustedKeysForKeyring flattens the installer TrustedKeyring into
// tpkg enrollment (role-bound) for envelope signature verification.
func trustedKeysForKeyring(kr TrustedKeyring) map[string]tpkg.TrustedKey {
	if len(kr.RootPublicKeys) == 0 && len(kr.PublisherPublicKeys) == 0 && len(kr.EnterprisePublicKeys) == 0 {
		return nil
	}
	out := make(map[string]tpkg.TrustedKey, len(kr.RootPublicKeys)+len(kr.PublisherPublicKeys)+len(kr.EnterprisePublicKeys))
	for id, pub := range kr.RootPublicKeys {
		out[id] = tpkg.TrustedKey{Role: tpkg.RoleOfficialRoot, PublicKey: pub}
	}
	for id, pub := range kr.PublisherPublicKeys {
		out[id] = tpkg.TrustedKey{Role: tpkg.RoleVerifiedPublisher, PublicKey: pub}
	}
	for id, pub := range kr.EnterprisePublicKeys {
		out[id] = tpkg.TrustedKey{Role: tpkg.RoleEnterpriseSigner, PublicKey: pub}
	}
	return out
}

// verifyStageProvenanceForExtract runs legacy detached-signature
// provenance, then merges ADR-CAND-04 envelope (manifest.sig.jcs.json)
// outcomes and the optional pinned tree root. Legacy archives
// (no Merkle manifest) keep exact legacy verdicts.
func verifyStageProvenanceForExtract(
	vm *ValidatedManifest,
	extracted *ExtractedArchive,
	expectedBundleSHA256, expectedTreeMerkleSHA256 string,
	sig ProvenanceSignature,
	keyring TrustedKeyring,
	trustedBuiltin bool,
) (*ProvenanceVerdict, error) {
	if extracted == nil {
		return nil, fmt.Errorf("%w: nil extracted archive", ErrInvalidArchive)
	}
	verdict, err := verifyStageProvenance(vm, extracted.BundleSHA256, expectedBundleSHA256, sig, keyring, trustedBuiltin)
	if err != nil {
		return nil, err
	}
	verdict.TreeMerkleSHA256 = extracted.TreeMerkleSHA256

	if expTree := strings.ToLower(strings.TrimSpace(expectedTreeMerkleSHA256)); expTree != "" {
		actualTree := strings.ToLower(strings.TrimSpace(extracted.TreeMerkleSHA256))
		if actualTree == "" || len(expTree) != len(actualTree) || subtle.ConstantTimeCompare([]byte(expTree), []byte(actualTree)) != 1 {
			return nil, fmt.Errorf("%w: expected tree=%s actual tree=%q", ErrTreeMerkleMismatch, expTree, actualTree)
		}
	}
	if !extracted.ManifestSigPresent {
		return verdict, nil
	}
	hasRoot := verdict.OriginTrustTier == lockfile.TrustTierOfficial
	for _, s := range extracted.ManifestSignatures {
		verdict.ManifestSignatures = append(verdict.ManifestSignatures, ManifestSignatureSummary{
			Role: s.Role, KeyID: s.KeyID, Fingerprint: s.KeyFingerprint, Verified: s.Verified,
		})
		if !s.Verified {
			continue
		}
		switch s.Role {
		case tpkg.RoleOfficialRoot:
			hasRoot = true
			verdict.OriginTrustTier = lockfile.TrustTierOfficial
			verdict.SignatureVerified = true
			verdict.SigningKeyFingerprint = s.KeyFingerprint
		case tpkg.RoleVerifiedPublisher:
			if verdict.OriginTrustTier != lockfile.TrustTierOfficial {
				verdict.OriginTrustTier = lockfile.TrustTierVerified
			}
			verdict.SignatureVerified = true
			if verdict.SigningKeyFingerprint == "" {
				verdict.SigningKeyFingerprint = s.KeyFingerprint
			}
		case tpkg.RoleEnterpriseSigner:
			verdict.EnterpriseSigned = true
			verdict.EnterpriseKeyFingerprint = s.KeyFingerprint
			if verdict.SigningKeyFingerprint == "" {
				verdict.SigningKeyFingerprint = s.KeyFingerprint
			}
		}
	}
	if vm != nil && vm.RequiresRootSignature && !hasRoot {
		// verifyStageProvenance already enforces this for strict
		// paths; repeat for the trusted-builtin bypass when a
		// Merkle manifest is present.
		return nil, fmt.Errorf("%w: package %q claims reserved @tanpopo* scope without valid Tanpopo root key signature", ErrReservedNamespaceSpoof, vm.Manifest.Metadata.ID)
	}
	return verdict, nil
}
