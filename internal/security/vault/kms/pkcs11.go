// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package kms

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// ErrPKCS11BackendUnavailable reports that no PKCS#11 token backend is
// configured. The hermetic build is CGO_ENABLED=0 pure Go (NFR-017), so a
// PKCS#11 C module cannot be dlopened in-process; deployments that need an
// on-prem HSM (Mode D, ADR-CAND-16 §4.3) inject a backend implementing
// PKCS11Backend from their own CGo sidecar composition root. The URI
// factory fails closed with this error rather than pretending to reach a
// token that does not exist.
var ErrPKCS11BackendUnavailable = errors.New("kms/pkcs11: no PKCS#11 backend configured (pure-Go hermetic build cannot load a PKCS#11 C module; inject a PKCS11Backend at the composition root)")

// PKCS11Backend is the narrow token-session boundary behind the PKCS#11
// provider: authenticated encrypt/decrypt under a named token object with
// caller-supplied AAD binding (the C_EncryptInit/C_DecryptInit mechanism
// surface reduced to the two operations envelope wrapping needs).
type PKCS11Backend interface {
	Encrypt(ctx context.Context, keyRef string, aad, plaintext []byte) ([]byte, error)
	Decrypt(ctx context.Context, keyRef string, aad, ciphertext []byte) ([]byte, error)
}

// PKCS11Config configures a PKCS11Provider. KeyRefs maps local kek_key_id
// values to token object references; the active key falls back to
// ActiveKeyRef. ProjectKeys maps "orgID:projectID" to token references for
// per-project BYOK roots.
type PKCS11Config struct {
	ActiveKeyID  string
	ActiveKeyRef string
	KeyRefs      map[string]string
	ProjectKeys  map[string]string
	Backend      PKCS11Backend
}

// PKCS11Provider wraps/unwraps DEKs through a PKCS#11 token backend,
// implementing vault.KEKProvider and vault.ProjectRootKeyProvider with the
// same AAD contexts as the cloud providers (TP-IMP-0052, FND-004).
type PKCS11Provider struct {
	activeKeyID  string
	activeKeyRef string
	keyRefs      map[string]string
	projectKeys  map[string]string
	backend      PKCS11Backend
}

// NewPKCS11Provider constructs a fail-closed PKCS#11 provider. A nil backend
// returns ErrPKCS11BackendUnavailable so a pkcs11:// URI can never degrade
// into an accidental local-software fallback.
func NewPKCS11Provider(cfg PKCS11Config) (*PKCS11Provider, error) {
	if cfg.Backend == nil {
		return nil, ErrPKCS11BackendUnavailable
	}
	activeID := strings.TrimSpace(cfg.ActiveKeyID)
	activeRef := strings.TrimSpace(cfg.ActiveKeyRef)
	if activeID == "" || activeRef == "" {
		return nil, fmt.Errorf("%w: kms/pkcs11 active_key_id and active_key_ref required", vault.ErrInvalidInput)
	}
	k := make(map[string]string, len(cfg.KeyRefs))
	for id, ref := range cfg.KeyRefs {
		if strings.TrimSpace(id) != "" && strings.TrimSpace(ref) != "" {
			k[strings.TrimSpace(id)] = strings.TrimSpace(ref)
		}
	}
	pk := make(map[string]string, len(cfg.ProjectKeys))
	for key, ref := range cfg.ProjectKeys {
		if strings.TrimSpace(key) != "" && strings.TrimSpace(ref) != "" {
			pk[strings.TrimSpace(key)] = strings.TrimSpace(ref)
		}
	}
	return &PKCS11Provider{
		activeKeyID:  activeID,
		activeKeyRef: activeRef,
		keyRefs:      k,
		projectKeys:  pk,
		backend:      cfg.Backend,
	}, nil
}

func (p *PKCS11Provider) resolveRef(kekKeyID string) (string, error) {
	if ref, ok := p.keyRefs[kekKeyID]; ok {
		return ref, nil
	}
	if kekKeyID == p.activeKeyID {
		return p.activeKeyRef, nil
	}
	return "", fmt.Errorf("%w: kms/pkcs11 no token object for kek_key_id %q", vault.ErrKEKNotFound, kekKeyID)
}

func pkcs11PlaceholderNonce() []byte {
	nonce := make([]byte, vault.NonceSizeBytes)
	nonce[0] = 0x01
	return nonce
}

// ActiveKeyID returns the provider's local active kek_key_id.
func (p *PKCS11Provider) ActiveKeyID(_ context.Context) (string, error) {
	return p.activeKeyID, nil
}

// WrapDEK encrypts an Org DEK through the token under the object bound to
// kekKeyID with the canonical org-DEK AAD.
func (p *PKCS11Provider) WrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, plaintextDEK []byte) ([]byte, []byte, error) {
	if strings.TrimSpace(kekKeyID) == "" || strings.TrimSpace(orgID) == "" || dekVersion < 1 || len(plaintextDEK) != vault.KeySizeBytes {
		return nil, nil, fmt.Errorf("%w: kms/pkcs11 invalid WrapDEK arguments", vault.ErrInvalidInput)
	}
	ref, err := p.resolveRef(kekKeyID)
	if err != nil {
		return nil, nil, err
	}
	aad, err := vault.OrgKEKWrapAAD(kekKeyID, orgID, dekVersion)
	if err != nil {
		return nil, nil, err
	}
	ct, err := p.backend.Encrypt(ctx, ref, aad, plaintextDEK)
	if err != nil {
		return nil, nil, fmt.Errorf("kms/pkcs11 encrypt: %w", err)
	}
	return pkcs11PlaceholderNonce(), ct, nil
}

// UnwrapDEK decrypts an Org DEK through the token verifying the canonical
// org-DEK AAD.
func (p *PKCS11Provider) UnwrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, _ []byte, ciphertext []byte) ([]byte, error) {
	if strings.TrimSpace(kekKeyID) == "" || strings.TrimSpace(orgID) == "" || dekVersion < 1 || len(ciphertext) == 0 {
		return nil, fmt.Errorf("%w: kms/pkcs11 invalid UnwrapDEK arguments", vault.ErrInvalidInput)
	}
	ref, err := p.resolveRef(kekKeyID)
	if err != nil {
		return nil, err
	}
	aad, err := vault.OrgKEKWrapAAD(kekKeyID, orgID, dekVersion)
	if err != nil {
		return nil, err
	}
	pt, err := p.backend.Decrypt(ctx, ref, aad, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("kms/pkcs11 decrypt: %w", err)
	}
	if len(pt) != vault.KeySizeBytes {
		return nil, fmt.Errorf("%w: kms/pkcs11 unwrap returned %d bytes, want %d", vault.ErrInvalidInput, len(pt), vault.KeySizeBytes)
	}
	return pt, nil
}

// WrapArchiveKey seals a backup data key through the token.
func (p *PKCS11Provider) WrapArchiveKey(ctx context.Context, kekKeyID string, plaintextKey []byte) ([]byte, []byte, error) {
	if len(plaintextKey) != vault.KeySizeBytes {
		return nil, nil, fmt.Errorf("%w: kms/pkcs11 invalid archive key length", vault.ErrInvalidInput)
	}
	ref, err := p.resolveRef(kekKeyID)
	if err != nil {
		return nil, nil, err
	}
	ct, err := p.backend.Encrypt(ctx, ref, []byte("tanpopo:backup-data-key:v1:"+kekKeyID), plaintextKey)
	if err != nil {
		return nil, nil, fmt.Errorf("kms/pkcs11 encrypt archive key: %w", err)
	}
	return pkcs11PlaceholderNonce(), ct, nil
}

// UnwrapArchiveKey opens a backup data key through the token.
func (p *PKCS11Provider) UnwrapArchiveKey(ctx context.Context, kekKeyID string, _ []byte, ciphertext []byte) ([]byte, error) {
	ref, err := p.resolveRef(kekKeyID)
	if err != nil {
		return nil, err
	}
	pt, err := p.backend.Decrypt(ctx, ref, []byte("tanpopo:backup-data-key:v1:"+kekKeyID), ciphertext)
	if err != nil {
		return nil, fmt.Errorf("kms/pkcs11 decrypt archive key: %w", err)
	}
	if len(pt) != vault.KeySizeBytes {
		return nil, fmt.Errorf("%w: kms/pkcs11 archive unwrap returned %d bytes, want %d", vault.ErrInvalidInput, len(pt), vault.KeySizeBytes)
	}
	return pt, nil
}

// ProjectKeyURI returns the pkcs11:// URI bound to (orgID, projectID).
func (p *PKCS11Provider) ProjectKeyURI(_ context.Context, orgID, projectID string) (string, bool, error) {
	ref, ok := p.projectKeys[orgID+":"+projectID]
	if !ok {
		return "", false, nil
	}
	return "pkcs11://" + ref, true, nil
}

func (p *PKCS11Provider) resolveProjectRef(kmsKeyRef, orgID, projectID string) (string, error) {
	if ref, ok := p.projectKeys[orgID+":"+projectID]; ok {
		return ref, nil
	}
	ref := strings.TrimSpace(kmsKeyRef)
	ref = strings.TrimPrefix(ref, "pkcs11://")
	if ref == "" {
		return "", fmt.Errorf("%w: kms/pkcs11 no project key bound for %s/%s", vault.ErrProjectExternalKeyUnavailable, orgID, projectID)
	}
	return ref, nil
}

// WrapProjectDEK wraps a Project DEK under the bound token object.
func (p *PKCS11Provider) WrapProjectDEK(ctx context.Context, kmsKeyRef, orgID, projectID string, dekVersion int64, plaintextDEK []byte) ([]byte, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" || dekVersion < 1 || len(plaintextDEK) != vault.KeySizeBytes {
		return nil, fmt.Errorf("%w: kms/pkcs11 invalid WrapProjectDEK arguments", vault.ErrInvalidInput)
	}
	ref, err := p.resolveProjectRef(kmsKeyRef, orgID, projectID)
	if err != nil {
		return nil, err
	}
	ct, err := p.backend.Encrypt(ctx, ref, gcpProjectAAD(orgID, projectID, dekVersion), plaintextDEK)
	if err != nil {
		return nil, fmt.Errorf("kms/pkcs11 encrypt project DEK: %w", err)
	}
	return ct, nil
}

// UnwrapProjectDEK unwraps a Project DEK through the token.
func (p *PKCS11Provider) UnwrapProjectDEK(ctx context.Context, kmsKeyRef, orgID, projectID string, dekVersion int64, wrappedBlob []byte) ([]byte, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" || dekVersion < 1 || len(wrappedBlob) == 0 {
		return nil, fmt.Errorf("%w: kms/pkcs11 invalid UnwrapProjectDEK arguments", vault.ErrInvalidInput)
	}
	ref, err := p.resolveProjectRef(kmsKeyRef, orgID, projectID)
	if err != nil {
		return nil, err
	}
	pt, err := p.backend.Decrypt(ctx, ref, gcpProjectAAD(orgID, projectID, dekVersion), wrappedBlob)
	if err != nil {
		return nil, fmt.Errorf("kms/pkcs11 decrypt project DEK: %w", err)
	}
	if len(pt) != vault.KeySizeBytes {
		return nil, fmt.Errorf("%w: kms/pkcs11 project unwrap returned %d bytes, want %d", vault.ErrInvalidInput, len(pt), vault.KeySizeBytes)
	}
	return pt, nil
}

// Close closes the backend when it owns closable token sessions.
func (p *PKCS11Provider) Close() {
	if closer, ok := p.backend.(io.Closer); ok {
		closer.Close()
	}
}
