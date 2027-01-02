// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package kms

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// NewMasterKEKRing builds the boot-time Master KEK ring (TP-IMP-0052,
// BR-059-02): the active primary from TANPOPO_MASTER_KEY (static material,
// 0400/0600 file, or a KMS/Vault URI) plus every TANPOPO_MASTER_KEY_PREVIOUS
// <kek_id>=<material_or_uri> entry as a decryption-capable previous key.
// Passing nil lookupEnv defaults to os.LookupEnv. Any malformed entry,
// duplicate kek_id, or unavailable provider fails the whole boot closed so
// a node never serves with a partially loaded key ring.
func NewMasterKEKRing(activeKEKID string, lookupEnv func(string) (string, bool)) (*vault.RingKEKProvider, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	ring, err := vault.NewRingKEKProvider(activeKEKID)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*vault.RingKEKProvider, error) {
		ring.Close()
		return nil, err
	}
	closeProvider := func(p vault.KEKProvider) {
		if closer, ok := p.(io.Closer); ok {
			closer.Close()
		}
	}

	var activeProv vault.KEKProvider
	var activeInfo vault.KEKProviderInfo
	if rawMaster := strings.TrimSpace(envOr(lookupEnv, vault.EnvMasterKey)); strings.Contains(rawMaster, "://") {
		prov, info, ferr := NewKEKProviderFromURI(rawMaster, activeKEKID, lookupEnv)
		if ferr != nil {
			return fail(fmt.Errorf("load Master KEK URI: %w", ferr))
		}
		activeProv, activeInfo = prov, info
	} else {
		prov, lerr := vault.LoadStaticKEKFromEnv(activeKEKID, lookupEnv)
		if lerr != nil {
			return fail(lerr)
		}
		activeProv = prov
		activeInfo = vault.KEKProviderInfo{KeyID: activeKEKID, ProviderKind: "LOCAL_ENV", KeyURI: activeKEKID}
	}
	if err := ring.RegisterProvider(activeInfo, activeProv); err != nil {
		closeProvider(activeProv)
		return fail(err)
	}

	specs, err := vault.ParsePreviousKeySpecs(envOr(lookupEnv, "TANPOPO_MASTER_KEY_PREVIOUS"))
	if err != nil {
		return fail(err)
	}
	for _, spec := range specs {
		if spec.KeyID == activeKEKID {
			return fail(fmt.Errorf("%w: TANPOPO_MASTER_KEY_PREVIOUS duplicates the active kek_id %q", vault.ErrInvalidMasterKey, activeKEKID))
		}
		var prov vault.KEKProvider
		var info vault.KEKProviderInfo
		if spec.IsURI {
			p, inf, ferr := NewKEKProviderFromURI(spec.URI, spec.KeyID, lookupEnv)
			if ferr != nil {
				return fail(fmt.Errorf("load previous Master KEK %q: %w", spec.KeyID, ferr))
			}
			prov, info = p, inf
		} else {
			raw, perr := vault.ParseMasterKeyString(spec.Material)
			if perr != nil {
				return fail(perr)
			}
			p, cerr := vault.NewStaticKEKProvider(spec.KeyID, raw)
			clear(raw)
			if cerr != nil {
				return fail(cerr)
			}
			prov = p
			info = vault.KEKProviderInfo{KeyID: spec.KeyID, ProviderKind: "LOCAL_ENV", KeyURI: spec.KeyID}
		}
		if err := ring.RegisterProvider(info, prov); err != nil {
			closeProvider(prov)
			return fail(err)
		}
	}
	return ring, nil
}

func envOr(lookupEnv func(string) (string, bool), name string) string {
	v, _ := lookupEnv(name)
	return v
}
