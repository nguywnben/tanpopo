// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package vault

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// KEKProviderInfo describes one loaded Master KEK registration for the
// vault_kek_registry lifecycle ledger (LC-09): the provider kind stored in
// the registry CHECK domain plus the operator-facing key URI (never key
// material).
type KEKProviderInfo struct {
	KeyID        string
	ProviderKind string
	KeyURI       string
}

// PreviousKeySpec is one parsed TANPOPO_MASTER_KEY_PREVIOUS entry in the
// canonical <kek_id>=<material_or_uri> form (BR-059-02). Exactly one of
// Material / URI is set.
type PreviousKeySpec struct {
	KeyID    string
	Material string
	URI      string
	IsURI    bool
}

// ParsePreviousKeySpecs parses the comma-separated
// TANPOPO_MASTER_KEY_PREVIOUS value. Entries are split on the first '=' so
// base64 padding and URI query values survive intact. Bare legacy CSV
// entries without a kek_id fail closed with migration guidance: silently
// inventing synthetic IDs (the pre-TP-IMP-0052 kek_prev_N behavior) breaks
// org_encryption_keys.kek_key_id attribution during rotation.
func ParsePreviousKeySpecs(spec string) ([]PreviousKeySpec, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	parts := strings.Split(spec, ",")
	out := make([]PreviousKeySpec, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		idx := strings.Index(entry, "=")
		if idx <= 0 {
			// Never echo entry text: a bare legacy entry is raw key
			// material and boot errors land in logs (SA Medium-3).
			return nil, fmt.Errorf("%w: TANPOPO_MASTER_KEY_PREVIOUS entry (length %d) must use <kek_id>=<material_or_uri> form", ErrInvalidMasterKey, len(entry))
		}
		keyID := strings.TrimSpace(entry[:idx])
		value := strings.TrimSpace(entry[idx+1:])
		if err := validateRingKeyID(keyID); err != nil {
			return nil, err
		}
		if value == "" {
			return nil, fmt.Errorf("%w: TANPOPO_MASTER_KEY_PREVIOUS entry (length %d) must use <kek_id>=<material_or_uri> form (empty material/URI)", ErrInvalidMasterKey, len(entry))
		}
		if _, dup := seen[keyID]; dup {
			return nil, fmt.Errorf("%w: TANPOPO_MASTER_KEY_PREVIOUS duplicates kek_id (length %d)", ErrInvalidMasterKey, len(keyID))
		}
		seen[keyID] = struct{}{}
		if strings.Contains(value, "://") {
			out = append(out, PreviousKeySpec{KeyID: keyID, URI: value, IsURI: true})
			continue
		}
		// Material entries validate eagerly so boot fails before any
		// provider is constructed from a malformed ring.
		raw, err := ParseMasterKeyString(value)
		if err != nil {
			return nil, fmt.Errorf("%w: TANPOPO_MASTER_KEY_PREVIOUS entry (kek_id length %d): %w", ErrInvalidMasterKey, len(keyID), err)
		}
		clear(raw)
		out = append(out, PreviousKeySpec{KeyID: keyID, Material: value})
	}
	return out, nil
}

// validateRingKeyID validates a ring kek_id without ever echoing the
// input: in TANPOPO_MASTER_KEY_PREVIOUS the would-be id segment of a bare
// legacy entry is key material itself, and boot errors reach logs.
func validateRingKeyID(keyID string) error {
	if len(keyID) == 0 || len(keyID) > 128 {
		return fmt.Errorf("%w: invalid kek_id length %d (want 1..128)", ErrInvalidMasterKey, len(keyID))
	}
	for _, r := range keyID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.':
		default:
			return fmt.Errorf("%w: invalid kek_id (length %d) in TANPOPO_MASTER_KEY_PREVIOUS (allowed: letters, digits, '_', '-', '.')", ErrInvalidMasterKey, len(keyID))
		}
	}
	if err := validateValidKeyID(keyID); err != nil {
		return fmt.Errorf("%w: invalid kek_id (length %d)", ErrInvalidMasterKey, len(keyID))
	}
	return nil
}

// RingKEKProvider dispatches Org/archive DEK wrapping and unwrapping to the
// per-key provider registered for each kek_key_id (TP-IMP-0052, BR-059-02):
// the active primary plus every previous decryption-only ring key loaded at
// boot from static material or a KMS/Vault/PKCS#11 URI. Dispatch by explicit
// kek_key_id is what makes multi-node rotation safe: DEKs wrapped under a
// previous KEK keep unwrapping on every node until counted rewrapped and
// the KEK is retired from the ring.
type RingKEKProvider struct {
	mu          sync.RWMutex
	activeKeyID string
	providers   map[string]KEKProvider
	infos       map[string]KEKProviderInfo
}

// NewRingKEKProvider constructs an empty ring keyed by kek_key_id. The
// active provider must be registered (RegisterProvider) before use;
// ActiveKeyID fails closed until then.
func NewRingKEKProvider(activeKeyID string) (*RingKEKProvider, error) {
	if err := validateRingKeyID(activeKeyID); err != nil {
		return nil, err
	}
	return &RingKEKProvider{
		activeKeyID: activeKeyID,
		providers:   make(map[string]KEKProvider),
		infos:       make(map[string]KEKProviderInfo),
	}, nil
}

// RegisterProvider binds one KEKProvider to its kek_key_id. Duplicate IDs
// fail closed so a misconfigured ring cannot silently shadow a key.
func (r *RingKEKProvider) RegisterProvider(info KEKProviderInfo, provider KEKProvider) error {
	if provider == nil {
		return fmt.Errorf("%w: nil KEK provider for %q", ErrInvalidInput, info.KeyID)
	}
	if err := validateRingKeyID(info.KeyID); err != nil {
		return err
	}
	if strings.TrimSpace(info.ProviderKind) == "" || strings.TrimSpace(info.KeyURI) == "" {
		return fmt.Errorf("%w: provider_kind and key_uri are required for %q", ErrInvalidInput, info.KeyID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[info.KeyID]; exists {
		return fmt.Errorf("%w: duplicate KEK provider registration for %q", ErrInvalidInput, info.KeyID)
	}
	r.providers[info.KeyID] = provider
	r.infos[info.KeyID] = info
	return nil
}

// SetActive promotes a registered ring key to ACTIVE_PRIMARY. The previously
// active key stays loaded (decryption-only) until RetireKey, mirroring the
// LC-09 successor-promotion side effect.
func (r *RingKEKProvider) SetActive(keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.providers[keyID]; !ok {
		return fmt.Errorf("%w: %q", ErrKEKNotFound, keyID)
	}
	r.activeKeyID = keyID
	return nil
}

// SignDomainEd25519 delegates domain-separated Ed25519 signing to the
// active provider when it supports local signing (StaticKEKProvider).
// TP-IMP-0076: backs audit partition seals via serve wiring. Providers
// without local key material (remote KMS) fail closed.
func (r *RingKEKProvider) SignDomainEd25519(domain string, message []byte) (string, []byte, error) {
	r.mu.RLock()
	p := r.providers[r.activeKeyID]
	r.mu.RUnlock()
	signer, ok := p.(interface {
		SignDomainEd25519(domain string, message []byte) (string, []byte, error)
	})
	if !ok || p == nil {
		return "", nil, fmt.Errorf("%w: active KEK provider cannot sign domain %q", ErrInvalidMasterKey, domain)
	}
	return signer.SignDomainEd25519(domain, message)
}

// ActiveKeyID returns the ring's active primary KEK identifier.
func (r *RingKEKProvider) ActiveKeyID(context.Context) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.activeKeyID == "" {
		return "", ErrInvalidMasterKey
	}
	if _, ok := r.providers[r.activeKeyID]; !ok {
		return "", ErrInvalidMasterKey
	}
	return r.activeKeyID, nil
}

// LoadedKeyIDs returns the sorted kek_key_ids resident in the ring. The
// cluster heartbeat persists this set as loaded_kek_ids_json; KEK retirement
// convergence requires the retiring ID to be absent from every live node's
// heartbeat set (BR-059-03).
func (r *RingKEKProvider) LoadedKeyIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.providers) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.providers))
	for id := range r.providers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// LoadedInfos returns registry metadata for every loaded key, sorted by ID.
func (r *RingKEKProvider) LoadedInfos() []KEKProviderInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]KEKProviderInfo, 0, len(r.infos))
	for _, info := range r.infos {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].KeyID < out[j].KeyID })
	return out
}

func (r *RingKEKProvider) providerFor(keyID string) (KEKProvider, error) {
	if err := validateValidKeyID(keyID); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[keyID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrKEKNotFound, keyID)
	}
	return p, nil
}

// WrapDEK dispatches to the provider registered for kekKeyID.
func (r *RingKEKProvider) WrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, plaintextDEK []byte) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	p, err := r.providerFor(kekKeyID)
	if err != nil {
		return nil, nil, err
	}
	return p.WrapDEK(ctx, kekKeyID, orgID, dekVersion, plaintextDEK)
}

// UnwrapDEK dispatches to the provider registered for kekKeyID.
func (r *RingKEKProvider) UnwrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, nonce, ciphertext []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := r.providerFor(kekKeyID)
	if err != nil {
		return nil, err
	}
	return p.UnwrapDEK(ctx, kekKeyID, orgID, dekVersion, nonce, ciphertext)
}

// WrapArchiveKey dispatches to the provider registered for kekKeyID.
func (r *RingKEKProvider) WrapArchiveKey(ctx context.Context, kekKeyID string, plaintextKey []byte) ([]byte, []byte, error) {
	p, err := r.providerFor(kekKeyID)
	if err != nil {
		return nil, nil, err
	}
	return p.WrapArchiveKey(ctx, kekKeyID, plaintextKey)
}

// UnwrapArchiveKey dispatches to the provider registered for kekKeyID.
func (r *RingKEKProvider) UnwrapArchiveKey(ctx context.Context, kekKeyID string, nonce, ciphertext []byte) ([]byte, error) {
	p, err := r.providerFor(kekKeyID)
	if err != nil {
		return nil, err
	}
	return p.UnwrapArchiveKey(ctx, kekKeyID, nonce, ciphertext)
}

// ProjectKeyURI delegates to the active provider's project-root surface.
func (r *RingKEKProvider) ProjectKeyURI(ctx context.Context, orgID, projectID string) (string, bool, error) {
	r.mu.RLock()
	active := r.activeKeyID
	p, ok := r.providers[active]
	r.mu.RUnlock()
	if !ok {
		return "", false, nil
	}
	proj, ok := p.(ProjectRootKeyProvider)
	if !ok {
		return "", false, nil
	}
	return proj.ProjectKeyURI(ctx, orgID, projectID)
}

// WrapProjectDEK delegates to the active provider's project-root surface.
func (r *RingKEKProvider) WrapProjectDEK(ctx context.Context, kmsKeyRef, orgID, projectID string, dekVersion int64, plaintextDEK []byte) ([]byte, error) {
	r.mu.RLock()
	p, ok := r.providers[r.activeKeyID]
	r.mu.RUnlock()
	if !ok {
		return nil, ErrProjectExternalKeyUnavailable
	}
	proj, ok := p.(ProjectRootKeyProvider)
	if !ok {
		return nil, ErrProjectExternalKeyUnavailable
	}
	return proj.WrapProjectDEK(ctx, kmsKeyRef, orgID, projectID, dekVersion, plaintextDEK)
}

// UnwrapProjectDEK delegates to the active provider's project-root surface.
func (r *RingKEKProvider) UnwrapProjectDEK(ctx context.Context, kmsKeyRef, orgID, projectID string, dekVersion int64, wrappedBlob []byte) ([]byte, error) {
	r.mu.RLock()
	p, ok := r.providers[r.activeKeyID]
	r.mu.RUnlock()
	if !ok {
		return nil, ErrProjectExternalKeyUnavailable
	}
	proj, ok := p.(ProjectRootKeyProvider)
	if !ok {
		return nil, ErrProjectExternalKeyUnavailable
	}
	return proj.UnwrapProjectDEK(ctx, kmsKeyRef, orgID, projectID, dekVersion, wrappedBlob)
}

// RetireKey removes a non-active key from the ring and closes its provider
// so key material is scrubbed (KEY_RETIRE RAM zeroization, BR-059-03).
// Retiring the active key fails closed, mirroring StaticKEKProvider.
func (r *RingKEKProvider) RetireKey(keyID string) error {
	r.mu.Lock()
	if keyID == r.activeKeyID {
		r.mu.Unlock()
		return fmt.Errorf("%w: cannot retire active master key %q", ErrInvalidMasterKey, keyID)
	}
	p, ok := r.providers[keyID]
	if ok {
		delete(r.providers, keyID)
		delete(r.infos, keyID)
	}
	r.mu.Unlock()
	if !ok {
		return nil
	}
	if closer, isCloser := p.(io.Closer); isCloser {
		closer.Close()
	}
	return nil
}

// Close scrubs the whole ring: every registered provider is closed and the
// active pointer is cleared.
func (r *RingKEKProvider) Close() {
	r.mu.Lock()
	providers := r.providers
	r.providers = make(map[string]KEKProvider)
	r.infos = make(map[string]KEKProviderInfo)
	r.activeKeyID = ""
	r.mu.Unlock()
	for _, p := range providers {
		if closer, ok := p.(io.Closer); ok {
			closer.Close()
		}
	}
}
