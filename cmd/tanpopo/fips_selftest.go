// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build tanpopo_fips

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/fips140"
	"errors"
	"fmt"
	"os"
)

// TP-IMP-0057 / FEAT-097 (ADR-CAND-16 §4.4): the tanpopo-fips build
// profile carries a fail-closed startup crypto-module self-test. This
// file compiles ONLY under the tanpopo_fips build tag, so the default
// artifact is byte-unaffected by the profile's existence. init() runs
// before main(), hence before any port can bind (AC-097-03).
func init() {
	if err := verifyFIPSStartupSelfTest(); err != nil {
		fmt.Fprintf(os.Stderr, "tanpopo-fips: startup crypto-module self-test failed (module %q): %v\n", fips140.Version(), err)
		os.Exit(2)
	}
}

// verifyFIPSStartupSelfTest proves the embedded GOFIPS140=v1.0.0 module
// is enabled and performs an AES-256-GCM round-trip through the
// module-generated-nonce AEAD (cipher.NewGCMWithRandomNonce). A binary
// tagged tanpopo_fips but built without GOFIPS140=v1.0.0 fails here
// with a descriptive error and never reaches serving code. No secret
// material crosses this probe: the key and plaintext are fixed,
// non-sensitive self-test constants that are never persisted.
func verifyFIPSStartupSelfTest() error {
	if !fips140.Enabled() {
		return errors.New("crypto/fips140 module is not enabled: rebuild with GOFIPS140=v1.0.0")
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("aes.NewCipher: %w", err)
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return fmt.Errorf("cipher.NewGCMWithRandomNonce: %w", err)
	}
	const plaintext = "tanpopo-fips140-startup-selftest"
	const aad = "tanpopo-fips140-selftest-v1"
	ciphertext := gcm.Seal(nil, nil, []byte(plaintext), []byte(aad))
	opened, err := gcm.Open(nil, nil, ciphertext, []byte(aad))
	if err != nil {
		return fmt.Errorf("AEAD open: %w", err)
	}
	if string(opened) != plaintext {
		return errors.New("AEAD round-trip mismatch")
	}
	return nil
}
