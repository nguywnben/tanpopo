// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package vault implements Tanpopo's three-tier AES-256-GCM context-bound
// envelope encryption vault (Master KEK -> Org DEK -> Project DEK),
// short-lived RAM DEK caching with explicit clear(buf) zeroization,
// write-only SecretMetadata DTOs, and capability-gated UnsealWithCapability.
//
// DAG Boundary (Tier 3): May import stdlib, internal/pkg, and internal/storage/*.
package vault

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	// EnvMasterKey is the canonical environment variable holding a 256-bit Master KEK
	// (64 hex characters or 43/44 base64 characters).
	EnvMasterKey = "TANPOPO_MASTER_KEY"
	// EnvMasterKeyFile optionally references a local 0400/0600 file containing the 256-bit Master KEK.
	EnvMasterKeyFile = "TANPOPO_MASTER_KEY_FILE"

	// KeySizeBytes is the required symmetric AES-256 key length (32 bytes / 256 bits).
	KeySizeBytes = 32
	// NonceSizeBytes is the required AES-256-GCM nonce length (12 bytes / 96 bits).
	NonceSizeBytes = 12

	tpkmsEnvelopePrefix = "TPKMSv1\x00"
)

var (
	// ErrInvalidMasterKey indicates a missing, malformed, wrong-length, or all-zero Master KEK.
	ErrInvalidMasterKey = errors.New("vault: invalid 256-bit master key")
	// ErrInsecureKeyfilePermissions indicates a local Master KEK file grants group/other permissions or is a symlink.
	ErrInsecureKeyfilePermissions = errors.New("vault: master key file must be a regular non-symlink file with 0400/0600 permissions")
	// ErrKEKNotFound indicates a requested KEK identifier is not loaded in the provider.
	ErrKEKNotFound = errors.New("vault: master key ID not found")
	// ErrProjectExternalKeyUnavailable indicates a project's dedicated external KMS/Vault root key is unavailable or destroyed.
	ErrProjectExternalKeyUnavailable = errors.New("vault: dedicated external project root key unavailable")
)

// KEKProvider abstracts root key wrapping/unwrapping for static keys and future KMS/Vault adapters.
type KEKProvider interface {
	ActiveKeyID(ctx context.Context) (string, error)
	WrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, plaintextDEK []byte) (nonce, ciphertext []byte, err error)
	UnwrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, nonce, ciphertext []byte) ([]byte, error)
	WrapArchiveKey(ctx context.Context, kekKeyID string, plaintextKey []byte) (nonce, ciphertext []byte, err error)
	UnwrapArchiveKey(ctx context.Context, kekKeyID string, nonce, ciphertext []byte) ([]byte, error)
}

// ProjectRootKeyProvider optionally wraps and unwraps Project DEKs directly under
// dedicated per-project external KMS / Vault Transit root keys (DEC-017 / CR-12).
type ProjectRootKeyProvider interface {
	ProjectKeyURI(ctx context.Context, orgID, projectID string) (keyRef string, enabled bool, err error)
	WrapProjectDEK(ctx context.Context, kmsKeyRef, orgID, projectID string, dekVersion int64, plaintextDEK []byte) (wrappedBlob []byte, err error)
	UnwrapProjectDEK(ctx context.Context, kmsKeyRef, orgID, projectID string, dekVersion int64, wrappedBlob []byte) ([]byte, error)
}

// StaticKEKProvider manages one active and zero or more staged/previous 256-bit Master KEKs in memory.
type StaticKEKProvider struct {
	mu          sync.RWMutex
	activeKeyID string
	keys        map[string][]byte
}

// NewStaticKEKProvider constructs a fail-closed StaticKEKProvider requiring a valid 32-byte non-zero key.
func NewStaticKEKProvider(keyID string, rawKey []byte) (*StaticKEKProvider, error) {
	if err := validateValidKeyID(keyID); err != nil {
		return nil, err
	}
	if err := validate256BitKey(rawKey); err != nil {
		return nil, err
	}
	cp := make([]byte, KeySizeBytes)
	copy(cp, rawKey)
	return &StaticKEKProvider{
		activeKeyID: keyID,
		keys: map[string][]byte{
			keyID: cp,
		},
	}, nil
}

// RegisterKey adds an additional KEK version (such as a staged rotation target kek_v2 or legacy kek_v1).
// When setActive is true, activeKeyID updates to keyID for newly minted Org DEKs.
func (p *StaticKEKProvider) RegisterKey(keyID string, rawKey []byte, setActive bool) error {
	if err := validateValidKeyID(keyID); err != nil {
		return err
	}
	if err := validate256BitKey(rawKey); err != nil {
		return err
	}
	cp := make([]byte, KeySizeBytes)
	copy(cp, rawKey)

	p.mu.Lock()
	defer p.mu.Unlock()
	if old, exists := p.keys[keyID]; exists {
		clear(old)
	}
	p.keys[keyID] = cp
	if setActive {
		p.activeKeyID = keyID
	}
	return nil
}

// RetireKey scrubs and removes an old KEK version from memory once Data Plane cache eviction completes.
func (p *StaticKEKProvider) RetireKey(keyID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if keyID == p.activeKeyID {
		return fmt.Errorf("%w: cannot retire active master key %q", ErrInvalidMasterKey, keyID)
	}
	if old, exists := p.keys[keyID]; exists {
		clear(old)
		delete(p.keys, keyID)
	}
	return nil
}

// Close scrubs all Master KEK material from RAM.
func (p *StaticKEKProvider) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, k := range p.keys {
		clear(k)
		delete(p.keys, id)
	}
	p.activeKeyID = ""
}

// ActiveKeyID returns the currently active Master KEK identifier.
func (p *StaticKEKProvider) ActiveKeyID(context.Context) (string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.activeKeyID == "" {
		return "", ErrInvalidMasterKey
	}
	return p.activeKeyID, nil
}

// LoadedKeyIDs returns a deterministic sorted list of Master KEK IDs loaded in RAM.
func (p *StaticKEKProvider) LoadedKeyIDs() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.keys))
	for k := range p.keys {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// WrapDEK seals a 256-bit Org DEK under the named Master KEK binding orgID and dekVersion in AAD.
func (p *StaticKEKProvider) WrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, plaintextDEK []byte) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := validate256BitKey(plaintextDEK); err != nil {
		return nil, nil, fmt.Errorf("vault: invalid org DEK plaintext: %w", err)
	}
	aad, err := orgDEKWrapAAD(kekKeyID, orgID, dekVersion)
	if err != nil {
		return nil, nil, err
	}
	kekCopy, err := p.copyKey(kekKeyID)
	if err != nil {
		return nil, nil, err
	}
	defer clear(kekCopy)

	return sealAESGCM(kekCopy, aad, plaintextDEK)
}

// UnwrapDEK decrypts a wrapped 256-bit Org DEK under kekKeyID verifying its exact orgID/dekVersion AAD.
func (p *StaticKEKProvider) UnwrapDEK(ctx context.Context, kekKeyID, orgID string, dekVersion int64, nonce, ciphertext []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	aad, err := orgDEKWrapAAD(kekKeyID, orgID, dekVersion)
	if err != nil {
		return nil, err
	}
	kekCopy, err := p.copyKey(kekKeyID)
	if err != nil {
		return nil, err
	}
	defer clear(kekCopy)

	out, err := openAESGCM(kekCopy, aad, nonce, ciphertext)
	if err != nil {
		return nil, err
	}
	if err := validate256BitKey(out); err != nil {
		clear(out)
		return nil, err
	}
	return out, nil
}

// WrapArchiveKey seals a random backup data key with archive-specific authenticated context.
func (p *StaticKEKProvider) WrapArchiveKey(ctx context.Context, kekKeyID string, plaintextKey []byte) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := validate256BitKey(plaintextKey); err != nil {
		return nil, nil, err
	}
	kekCopy, err := p.copyKey(kekKeyID)
	if err != nil {
		return nil, nil, err
	}
	defer clear(kekCopy)
	return sealAESGCM(kekCopy, []byte("tanpopo:backup-data-key:v1:"+kekKeyID), plaintextKey)
}

// UnwrapArchiveKey opens a backup data key using the same archive-specific context.
func (p *StaticKEKProvider) UnwrapArchiveKey(ctx context.Context, kekKeyID string, nonce, ciphertext []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	kekCopy, err := p.copyKey(kekKeyID)
	if err != nil {
		return nil, err
	}
	defer clear(kekCopy)
	out, err := openAESGCM(kekCopy, []byte("tanpopo:backup-data-key:v1:"+kekKeyID), nonce, ciphertext)
	if err != nil {
		return nil, err
	}
	if err := validate256BitKey(out); err != nil {
		clear(out)
		return nil, err
	}
	return out, nil
}

func (p *StaticKEKProvider) copyKey(keyID string) ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	raw, ok := p.keys[keyID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrKEKNotFound, keyID)
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}

// DeriveDomainEd25519PublicKeys deterministically derives domain-separated
// Ed25519 verification keys across all loaded Master KEK revisions so nodes
// sharing the same Master KEK (and across key rotations) verify built-in
// platform signatures without persisting static private keys in binaries or Git.
func (p *StaticKEKProvider) DeriveDomainEd25519PublicKeys(domain string) (string, map[string]ed25519.PublicKey, error) {
	trimmedDomain := strings.TrimSpace(domain)
	if trimmedDomain == "" {
		return "", nil, fmt.Errorf("%w: ed25519 derivation domain must not be empty", ErrInvalidMasterKey)
	}
	p.mu.RLock()
	activeID := p.activeKeyID
	if activeID == "" || len(p.keys) == 0 {
		p.mu.RUnlock()
		return "", nil, ErrInvalidMasterKey
	}
	copied := make(map[string][]byte, len(p.keys))
	for id, raw := range p.keys {
		cp := make([]byte, len(raw))
		copy(cp, raw)
		copied[id] = cp
	}
	p.mu.RUnlock()
	defer func() {
		for _, cp := range copied {
			clear(cp)
		}
	}()

	pubs := make(map[string]ed25519.PublicKey, len(copied))
	for id, raw := range copied {
		priv, err := deriveDomainEd25519PrivateKey(raw, trimmedDomain)
		if err != nil {
			return "", nil, err
		}
		pub := append(ed25519.PublicKey(nil), priv.Public().(ed25519.PublicKey)...)
		clear(priv)
		pubs[domainScopedKeyID(id)] = pub
	}
	return domainScopedKeyID(activeID), pubs, nil
}

// SignDomainEd25519 transiently derives the active Master KEK's domain-separated
// Ed25519 private key, signs message, and zeroes all key material before return.
func (p *StaticKEKProvider) SignDomainEd25519(domain string, message []byte) (string, []byte, error) {
	trimmedDomain := strings.TrimSpace(domain)
	if trimmedDomain == "" {
		return "", nil, fmt.Errorf("%w: ed25519 derivation domain must not be empty", ErrInvalidMasterKey)
	}
	p.mu.RLock()
	activeID := p.activeKeyID
	raw, ok := p.keys[activeID]
	var rawCopy []byte
	if ok {
		rawCopy = make([]byte, len(raw))
		copy(rawCopy, raw)
	}
	p.mu.RUnlock()
	if activeID == "" || !ok {
		return "", nil, ErrInvalidMasterKey
	}
	defer clear(rawCopy)

	priv, err := deriveDomainEd25519PrivateKey(rawCopy, trimmedDomain)
	if err != nil {
		return "", nil, err
	}
	defer clear(priv)

	sig := ed25519.Sign(priv, message)
	return domainScopedKeyID(activeID), sig, nil
}

func domainScopedKeyID(kekID string) string {
	return "tanpopo-builtin:" + kekID
}

func deriveDomainEd25519PrivateKey(rawKEK []byte, domain string) (ed25519.PrivateKey, error) {
	if err := validate256BitKey(rawKEK); err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, rawKEK)
	_, _ = mac.Write([]byte(domain))
	seed := mac.Sum(nil)
	defer clear(seed)
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParseMasterKeyString decodes a 256-bit Master KEK from 64 hex characters or base64 encoding.
func ParseMasterKeyString(encoded string) ([]byte, error) {
	return parseMasterKeyBytes([]byte(encoded))
}

func parseMasterKeyBytes(rawEncoded []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(rawEncoded)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: master key value is empty", ErrInvalidMasterKey)
	}
	if len(trimmed) == KeySizeBytes*2 {
		decoded := make([]byte, KeySizeBytes)
		if n, err := hex.Decode(decoded, trimmed); err == nil && n == KeySizeBytes {
			if verr := validate256BitKey(decoded); verr != nil {
				clear(decoded)
				return nil, verr
			}
			return decoded, nil
		}
		clear(decoded)
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded := make([]byte, enc.DecodedLen(len(trimmed)))
		n, err := enc.Decode(decoded, trimmed)
		if err == nil && n == KeySizeBytes {
			key := decoded[:n]
			if verr := validate256BitKey(key); verr != nil {
				clear(decoded)
				return nil, verr
			}
			return key, nil
		}
		clear(decoded)
	}
	return nil, fmt.Errorf("%w: expected 32-byte key (64 hex or base64)", ErrInvalidMasterKey)
}

// LoadStaticKEKFromEnv loads a 256-bit Master KEK from TANPOPO_MASTER_KEY or falls back to
// a 0400/0600 file at TANPOPO_MASTER_KEY_FILE. Passing nil lookupEnv defaults to os.LookupEnv.
func LoadStaticKEKFromEnv(keyID string, lookupEnv func(string) (string, bool)) (*StaticKEKProvider, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if rawVal, ok := lookupEnv(EnvMasterKey); ok && strings.TrimSpace(rawVal) != "" {
		rawKey, err := ParseMasterKeyString(rawVal)
		if err != nil {
			return nil, err
		}
		defer clear(rawKey)
		return NewStaticKEKProvider(keyID, rawKey)
	}
	if pathVal, ok := lookupEnv(EnvMasterKeyFile); ok && strings.TrimSpace(pathVal) != "" {
		return LoadStaticKEKFromFile(keyID, strings.TrimSpace(pathVal))
	}
	return nil, fmt.Errorf("%w: neither %s nor %s is configured", ErrInvalidMasterKey, EnvMasterKey, EnvMasterKeyFile)
}

// LoadStaticKEKFromFile reads a 256-bit Master KEK from a local non-symlink file enforcing
// 0400/0600 permissions on POSIX systems and avoiding Lstat-to-Read TOCTOU or heap string copies.
func LoadStaticKEKFromFile(keyID, filePath string) (*StaticKEKProvider, error) {
	if strings.TrimSpace(filePath) == "" || strings.ContainsRune(filePath, 0) {
		return nil, fmt.Errorf("%w: empty or NUL key file path", ErrInvalidMasterKey)
	}
	linfo, err := os.Lstat(filePath)
	if err != nil {
		return nil, fmt.Errorf("%w: inspect key file: %v", ErrInvalidMasterKey, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, ErrInsecureKeyfilePermissions
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("%w: open key file: %v", ErrInvalidMasterKey, err)
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: stat open key file: %v", ErrInvalidMasterKey, err)
	}
	if !os.SameFile(linfo, finfo) || !finfo.Mode().IsRegular() {
		return nil, ErrInsecureKeyfilePermissions
	}
	if err := checkPOSIXKeyfileMode(runtime.GOOS, finfo.Mode().Perm()); err != nil {
		return nil, err
	}
	// Bound key file read size to prevent OOM on malformed files (1 KiB max for 64 hex / b64 / 32 raw bytes).
	rawBytes, err := io.ReadAll(io.LimitReader(f, 1024))
	if err != nil {
		return nil, fmt.Errorf("%w: read key file: %v", ErrInvalidMasterKey, err)
	}
	defer clear(rawBytes)

	if len(rawBytes) == KeySizeBytes {
		if verr := validate256BitKey(rawBytes); verr != nil {
			return nil, verr
		}
		return NewStaticKEKProvider(keyID, rawBytes)
	}
	parsed, perr := parseMasterKeyBytes(rawBytes)
	if perr != nil {
		return nil, perr
	}
	defer clear(parsed)
	return NewStaticKEKProvider(keyID, parsed)
}

func checkPOSIXKeyfileMode(goos string, perm os.FileMode) error {
	if goos != "windows" && perm&0o177 != 0 {
		return fmt.Errorf("%w: mode %04o grants disallowed permissions", ErrInsecureKeyfilePermissions, perm)
	}
	return nil
}

func validateValidKeyID(keyID string) error {
	if strings.TrimSpace(keyID) == "" || strings.ContainsAny(keyID, ":\x00 \t\r\n") || len(keyID) > 128 {
		return fmt.Errorf("%w: invalid kek_key_id %q", ErrInvalidMasterKey, keyID)
	}
	return nil
}

func validate256BitKey(key []byte) error {
	if len(key) != KeySizeBytes {
		return fmt.Errorf("%w: expected %d bytes, got %d", ErrInvalidMasterKey, KeySizeBytes, len(key))
	}
	var zero [KeySizeBytes]byte
	if subtle.ConstantTimeCompare(key, zero[:]) == 1 {
		return fmt.Errorf("%w: all-zero key rejected", ErrInvalidMasterKey)
	}
	return nil
}

// OrgKEKWrapAAD is the exported org-DEK wrap AAD constructor shared with
// external KMS providers (TP-IMP-0052) so every provider binds wraps to the
// identical canonical context instead of duplicating the format string.
func OrgKEKWrapAAD(kekKeyID, orgID string, dekVersion int64) ([]byte, error) {
	return orgDEKWrapAAD(kekKeyID, orgID, dekVersion)
}

func orgDEKWrapAAD(kekKeyID, orgID string, dekVersion int64) ([]byte, error) {
	if err := validateValidKeyID(kekKeyID); err != nil {
		return nil, err
	}
	if err := validateAADSegment("org_id", orgID); err != nil {
		return nil, err
	}
	if dekVersion < 1 {
		return nil, fmt.Errorf("%w: dek_version must be >= 1", ErrInvalidInput)
	}
	return []byte(fmt.Sprintf("tanpopo:v1:org-dek:%s:%s:%d", kekKeyID, orgID, dekVersion)), nil
}

// gcmTagSizeBytes is the AES-GCM authentication tag length appended by Seal.
const gcmTagSizeBytes = 16

// sealAESGCM seals with cipher.NewGCMWithRandomNonce (ADR-CAND-16 §4.2,
// TP-IMP-0052): the crypto module generates the 96-bit SP 800-38D nonce and
// prepends it to the ciphertext, which keeps the seal legal under
// GODEBUG=fips140=only (caller-supplied IVs are rejected there). The stored
// nonce column duplicates the embedded nonce so existing (nonce, ciphertext)
// storage shapes and v1 readers keep working unchanged.
func sealAESGCM(key, aad, plaintext []byte) ([]byte, []byte, error) {
	if err := validate256BitKey(key); err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("vault: init AES cipher: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, nil, fmt.Errorf("vault: init GCM: %w", err)
	}
	ct := aead.Seal(nil, nil, plaintext, aad)
	nonce := append([]byte(nil), ct[:NonceSizeBytes]...)
	return nonce, ct, nil
}

func openAESGCM(key, aad, nonce, ciphertext []byte) ([]byte, error) {
	if err := validate256BitKey(key); err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 {
		return nil, fmt.Errorf("%w: invalid nonce/ciphertext length", ErrDecryptionFailed)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("vault: init AES cipher: %w", err)
	}
	// V2 rows written by sealAESGCM carry the module nonce both as the
	// ciphertext prefix and in the nonce column. A prefix/column match is
	// unambiguous (2^-96 collision) and selects the random-nonce reader;
	// any authentication failure there is terminal (no v1 downgrade trial).
	if len(nonce) == NonceSizeBytes && len(ciphertext) >= NonceSizeBytes+gcmTagSizeBytes &&
		subtle.ConstantTimeCompare(nonce, ciphertext[:NonceSizeBytes]) == 1 {
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, fmt.Errorf("vault: init GCM: %w", err)
		}
		pt, err := aead.Open(nil, nil, ciphertext, aad)
		if err != nil {
			// Never expose key bytes or plaintext fragments in decryption error messages (NEG-3).
			return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
		}
		return pt, nil
	}
	// Legacy v1 rows (explicit nonce column, ciphertext without prefix)
	// remain readable for seamless RC9 upgrade (ADR-CAND-16 §4.2).
	if len(nonce) != NonceSizeBytes {
		return nil, fmt.Errorf("%w: invalid nonce/ciphertext length", ErrDecryptionFailed)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: init GCM: %w", err)
	}
	pt, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		// Never expose key bytes or plaintext fragments in decryption error messages (NEG-3).
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	return pt, nil
}

type externalProjectDEKEnvelope struct {
	KeyRef string `json:"k"`
	Blob   []byte `json:"b"`
}

func isExternalProjectDEKEnvelope(wrapped []byte) bool {
	return bytes.HasPrefix(wrapped, []byte(tpkmsEnvelopePrefix))
}

func encodeExternalProjectDEKEnvelope(keyRef string, blob []byte) ([]byte, error) {
	if strings.TrimSpace(keyRef) == "" || len(blob) == 0 {
		return nil, fmt.Errorf("%w: non-empty keyRef and wrapped blob required", ErrInvalidInput)
	}
	payload, err := json.Marshal(externalProjectDEKEnvelope{
		KeyRef: strings.TrimSpace(keyRef),
		Blob:   append([]byte(nil), blob...),
	})
	if err != nil {
		return nil, fmt.Errorf("vault: marshal external project DEK envelope: %w", err)
	}
	out := make([]byte, 0, len(tpkmsEnvelopePrefix)+len(payload))
	out = append(out, tpkmsEnvelopePrefix...)
	out = append(out, payload...)
	return out, nil
}

func decodeExternalProjectDEKEnvelope(wrapped []byte) (keyRef string, blob []byte, err error) {
	if !isExternalProjectDEKEnvelope(wrapped) {
		return "", nil, fmt.Errorf("%w: missing external project DEK envelope prefix", ErrDecryptionFailed)
	}
	var env externalProjectDEKEnvelope
	if uerr := json.Unmarshal(wrapped[len(tpkmsEnvelopePrefix):], &env); uerr != nil {
		return "", nil, fmt.Errorf("%w: invalid external project DEK envelope: %v", ErrDecryptionFailed, uerr)
	}
	if strings.TrimSpace(env.KeyRef) == "" || len(env.Blob) == 0 {
		return "", nil, fmt.Errorf("%w: incomplete external project DEK envelope", ErrDecryptionFailed)
	}
	return env.KeyRef, env.Blob, nil
}

func generateRandomNonce() ([]byte, error) {
	nonce := make([]byte, NonceSizeBytes)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("vault: generate nonce: %w", err)
	}
	var zero [NonceSizeBytes]byte
	if subtle.ConstantTimeCompare(nonce, zero[:]) == 1 {
		return nil, errors.New("vault: degenerate zero nonce generated")
	}
	return nonce, nil
}
