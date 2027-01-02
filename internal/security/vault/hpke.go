// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0078 (FEAT-134/137, FND-004, ADR-CAND-24): RFC 9180 HPKE
// recipient-key sealing for failure flight-recorder capsules and
// matter-sealed WORM records.
//
// Suites (hpke_kem_suite CHECK domain):
//   - DHKEM_P256_HKDF_SHA256: Go crypto/hpke DHKEM(P-256, HKDF-SHA256)
//   - AES-256-GCM. Public key encoding: 65-byte uncompressed P-256
//     point. Private key encoding: 32-byte ecdh private key.
//   - MLKEM768_P256_HKDF_SHA256: crypto/hpke MLKEM768-P256 hybrid +
//     HKDF-SHA256 + AES-256-GCM. Public key encoding: ML-KEM-768
//     encapsulation key (1184 bytes) || P-256 point (65 bytes).
//     Private key encoding: 64-byte ML-KEM seed (d||z) || 32-byte ecdh
//     private key. Recipient-private material never transits the
//     gateway: operators hold it offline ("tanpopo debug
//     decrypt-capsule" parity lives in DecryptCapsuleBytes callers).
//   - FIPS_ONLY_ECDH_P256_GCM: single-shot ECDH(P-256) + HKDF-SHA256 +
//     cipher.NewGCMWithRandomNonce for GODEBUG=fips140=only builds,
//     where RFC 9180 XOR sequence nonces are disallowed. enc is the
//     65-byte ephemeral P-256 point; sealed is nonce||ciphertext||tag
//     as produced by the random-nonce AEAD.
//
// Sealed payloads are undecryptable by the Master KEK, Org DEK, and
// Project DEK (AC-134-01/AC-137-01): no operational key participates.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// HPKE suite identifiers matching the hpke_debug_capsules and
// legal_hold_matters CHECK domains.
const (
	HKPESuiteDHKEMP256      = "DHKEM_P256_HKDF_SHA256"
	HKPESuiteMLKEM768P256   = "MLKEM768_P256_HKDF_SHA256"
	HKPESuiteFIPSOnlyECDH   = "FIPS_ONLY_ECDH_P256_GCM"
	hpkeFIPSOnlyInfoDomain  = "tanpopo:fips-only-ecdh-p256-gcm:v1\x00"
	hpkeMLKEM768PubKeyBytes = 1184
	hpkeP256PubKeyBytes     = 65
	hpkeP256PrivKeyBytes    = 32
	hpkeMLKEMSeedBytes      = 64
)

// HPKE max sizes mirroring the SQL CHECK bounds.
const (
	MaxHPKEEncBlobBytesNormal = 4096
	MaxHPKEPubKeyB64Chars     = 4096
)

var (
	// ErrInvalidHPKESuite indicates an unsupported hpke_kem_suite value.
	ErrInvalidHPKESuite = errors.New("vault: invalid HPKE suite")
	// ErrHPKEKeyFormat indicates a malformed recipient key encoding.
	ErrHPKEKeyFormat = errors.New("vault: invalid HPKE recipient key encoding")
	// ErrHPKEOpenFailed indicates HPKE decapsulation/open failure.
	ErrHPKEOpenFailed = errors.New("vault: HPKE open failed")
)

// ValidHKPESuite reports whether suite is in the CHECK domain.
func ValidHKPESuite(suite string) bool {
	switch suite {
	case HKPESuiteDHKEMP256, HKPESuiteMLKEM768P256, HKPESuiteFIPSOnlyECDH:
		return true
	default:
		return false
	}
}

func parseP256PublicKey(raw []byte) (*ecdh.PublicKey, error) {
	if len(raw) != hpkeP256PubKeyBytes {
		return nil, fmt.Errorf("%w: P-256 public key is %d bytes, want %d", ErrHPKEKeyFormat, len(raw), hpkeP256PubKeyBytes)
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, err)
	}
	return pub, nil
}

func parseP256PrivateKey(raw []byte) (*ecdh.PrivateKey, error) {
	if len(raw) != hpkeP256PrivKeyBytes {
		return nil, fmt.Errorf("%w: P-256 private key is %d bytes, want %d", ErrHPKEKeyFormat, len(raw), hpkeP256PrivKeyBytes)
	}
	priv, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, err)
	}
	return priv, nil
}

// ParseRecipientPublicKey decodes a base64 recipient public key for suite.
func ParseRecipientPublicKey(suite, pubKeyB64 string) ([]byte, error) {
	if !ValidHKPESuite(suite) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidHPKESuite, suite)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil {
		return nil, fmt.Errorf("%w: recipient public key is not valid base64", ErrHPKEKeyFormat)
	}
	switch suite {
	case HKPESuiteDHKEMP256, HKPESuiteFIPSOnlyECDH:
		if _, err := parseP256PublicKey(raw); err != nil {
			return nil, err
		}
	case HKPESuiteMLKEM768P256:
		want := hpkeMLKEM768PubKeyBytes + hpkeP256PubKeyBytes
		if len(raw) != want {
			return nil, fmt.Errorf("%w: MLKEM768-P256 public key is %d bytes, want %d", ErrHPKEKeyFormat, len(raw), want)
		}
		if _, err := mlkem.NewEncapsulationKey768(raw[:hpkeMLKEM768PubKeyBytes]); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, err)
		}
		if _, err := parseP256PublicKey(raw[hpkeMLKEM768PubKeyBytes:]); err != nil {
			return nil, err
		}
	}
	return raw, nil
}

// GenerateRecipientKeyPair mints an offline recipient key pair for suite.
// The gateways only ever receive pubKeyB64; privRaw stays with the
// offline triage/compliance holder.
func GenerateRecipientKeyPair(suite string) (pubKeyB64 string, privRaw []byte, err error) {
	if !ValidHKPESuite(suite) {
		return "", nil, fmt.Errorf("%w: %q", ErrInvalidHPKESuite, suite)
	}
	switch suite {
	case HKPESuiteDHKEMP256, HKPESuiteFIPSOnlyECDH:
		priv, gerr := ecdh.P256().GenerateKey(rand.Reader)
		if gerr != nil {
			return "", nil, fmt.Errorf("vault: generate P-256 recipient key: %w", gerr)
		}
		return base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()), priv.Bytes(), nil
	case HKPESuiteMLKEM768P256:
		dk, gerr := mlkem.GenerateKey768()
		if gerr != nil {
			return "", nil, fmt.Errorf("vault: generate ML-KEM-768 recipient key: %w", gerr)
		}
		priv, gerr := ecdh.P256().GenerateKey(rand.Reader)
		if gerr != nil {
			return "", nil, fmt.Errorf("vault: generate P-256 hybrid recipient key: %w", gerr)
		}
		pub := append(append([]byte(nil), dk.EncapsulationKey().Bytes()...), priv.PublicKey().Bytes()...)
		privRaw = append(append([]byte(nil), dk.Bytes()...), priv.Bytes()...)
		return base64.StdEncoding.EncodeToString(pub), privRaw, nil
	}
	return "", nil, fmt.Errorf("%w: %q", ErrInvalidHPKESuite, suite)
}

// SealHPKE encrypts plaintext to the recipient public key under suite.
// info binds the ciphertext to its context (org/project/request or
// org/matter/seq) and must match at open time.
func SealHPKE(suite, pubKeyB64 string, info, plaintext []byte) (enc, sealed []byte, err error) {
	pubRaw, err := ParseRecipientPublicKey(suite, pubKeyB64)
	if err != nil {
		return nil, nil, err
	}
	pt := append([]byte(nil), plaintext...)
	defer clear(pt)
	switch suite {
	case HKPESuiteDHKEMP256:
		ecdhPub, perr := parseP256PublicKey(pubRaw)
		if perr != nil {
			return nil, nil, perr
		}
		hpkePub, perr := hpke.NewDHKEMPublicKey(ecdhPub)
		if perr != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, perr)
		}
		return sealHPKEStdlib(hpkePub, info, pt)
	case HKPESuiteMLKEM768P256:
		ek, perr := mlkem.NewEncapsulationKey768(pubRaw[:hpkeMLKEM768PubKeyBytes])
		if perr != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, perr)
		}
		ecdhPub, perr := parseP256PublicKey(pubRaw[hpkeMLKEM768PubKeyBytes:])
		if perr != nil {
			return nil, nil, perr
		}
		hybridPub, perr := hpke.NewHybridPublicKey(ek, ecdhPub)
		if perr != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, perr)
		}
		return sealHPKEStdlib(hybridPub, info, pt)
	case HKPESuiteFIPSOnlyECDH:
		return sealFIPSOnlyECDH(pubRaw, info, pt)
	}
	return nil, nil, fmt.Errorf("%w: %q", ErrInvalidHPKESuite, suite)
}

func sealHPKEStdlib(pub hpke.PublicKey, info, pt []byte) (enc, sealed []byte, err error) {
	enc, sender, serr := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if serr != nil {
		return nil, nil, fmt.Errorf("vault: HPKE sender: %w", serr)
	}
	sealed, serr = sender.Seal(nil, pt)
	if serr != nil {
		return nil, nil, fmt.Errorf("vault: HPKE seal: %w", serr)
	}
	return enc, sealed, nil
}

func fipsOnlyKey(shared, info []byte) ([]byte, error) {
	fullInfo := append([]byte(hpkeFIPSOnlyInfoDomain), info...)
	return hkdf.Key(sha256.New, shared, nil, string(fullInfo), 32)
}

func sealFIPSOnlyECDH(pubRaw, info, pt []byte) (enc, sealed []byte, err error) {
	recipientPub, perr := parseP256PublicKey(pubRaw)
	if perr != nil {
		return nil, nil, perr
	}
	eph, gerr := ecdh.P256().GenerateKey(rand.Reader)
	if gerr != nil {
		return nil, nil, fmt.Errorf("vault: generate ephemeral P-256 key: %w", gerr)
	}
	shared, derr := eph.ECDH(recipientPub)
	if derr != nil {
		return nil, nil, fmt.Errorf("vault: ephemeral ECDH: %w", derr)
	}
	defer clear(shared)
	key, kerr := fipsOnlyKey(shared, info)
	if kerr != nil {
		return nil, nil, fmt.Errorf("vault: derive FIPS-only key: %w", kerr)
	}
	defer clear(key)
	block, berr := aes.NewCipher(key)
	if berr != nil {
		return nil, nil, fmt.Errorf("vault: FIPS-only cipher: %w", berr)
	}
	gcm, gerr := cipher.NewGCMWithRandomNonce(block)
	if gerr != nil {
		return nil, nil, fmt.Errorf("vault: FIPS-only GCM: %w", gerr)
	}
	sealed = gcm.Seal(nil, nil, pt, info)
	return eph.PublicKey().Bytes(), sealed, nil
}

// OpenHPKE decrypts a SealHPKE ciphertext with the offline recipient
// private key (privRaw encoding per GenerateRecipientKeyPair). This is
// the recovery path behind "tanpopo debug decrypt-capsule" parity; the
// gateway never holds privRaw.
func OpenHPKE(suite string, enc, sealed, info, privRaw []byte) ([]byte, error) {
	if !ValidHKPESuite(suite) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidHPKESuite, suite)
	}
	switch suite {
	case HKPESuiteDHKEMP256:
		priv, err := parseP256PrivateKey(privRaw)
		if err != nil {
			return nil, err
		}
		hpkePriv, err := hpke.NewDHKEMPrivateKey(priv)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, err)
		}
		return openHPKEStdlib(enc, sealed, info, hpkePriv)
	case HKPESuiteMLKEM768P256:
		want := hpkeMLKEMSeedBytes + hpkeP256PrivKeyBytes
		if len(privRaw) != want {
			return nil, fmt.Errorf("%w: MLKEM768-P256 private key is %d bytes, want %d", ErrHPKEKeyFormat, len(privRaw), want)
		}
		dk, err := mlkem.NewDecapsulationKey768(privRaw[:hpkeMLKEMSeedBytes])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, err)
		}
		ecdhPriv, err := parseP256PrivateKey(privRaw[hpkeMLKEMSeedBytes:])
		if err != nil {
			return nil, err
		}
		hpkePriv, err := hpke.NewHybridPrivateKey(dk, ecdhPriv)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrHPKEKeyFormat, err)
		}
		return openHPKEStdlib(enc, sealed, info, hpkePriv)
	case HKPESuiteFIPSOnlyECDH:
		return openFIPSOnlyECDH(enc, sealed, info, privRaw)
	}
	return nil, fmt.Errorf("%w: %q", ErrInvalidHPKESuite, suite)
}

func openHPKEStdlib(enc, sealed, info []byte, priv hpke.PrivateKey) ([]byte, error) {
	recipient, err := hpke.NewRecipient(enc, priv, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHPKEOpenFailed, err)
	}
	pt, err := recipient.Open(nil, sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrHPKEOpenFailed, err)
	}
	return pt, nil
}

func openFIPSOnlyECDH(enc, sealed, info, privRaw []byte) ([]byte, error) {
	ephPub, err := parseP256PublicKey(enc)
	if err != nil {
		return nil, err
	}
	priv, err := parseP256PrivateKey(privRaw)
	if err != nil {
		return nil, err
	}
	shared, derr := priv.ECDH(ephPub)
	if derr != nil {
		return nil, fmt.Errorf("%w: %v", ErrHPKEOpenFailed, derr)
	}
	defer clear(shared)
	key, kerr := fipsOnlyKey(shared, info)
	if kerr != nil {
		return nil, fmt.Errorf("vault: derive FIPS-only key: %w", kerr)
	}
	defer clear(key)
	block, berr := aes.NewCipher(key)
	if berr != nil {
		return nil, fmt.Errorf("vault: FIPS-only cipher: %w", berr)
	}
	gcm, gerr := cipher.NewGCMWithRandomNonce(block)
	if gerr != nil {
		return nil, fmt.Errorf("vault: FIPS-only GCM: %w", gerr)
	}
	pt, oerr := gcm.Open(nil, nil, sealed, info)
	if oerr != nil {
		return nil, fmt.Errorf("%w: %v", ErrHPKEOpenFailed, oerr)
	}
	return pt, nil
}
