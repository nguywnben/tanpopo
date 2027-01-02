// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package kms

import (
	"errors"
	"strings"
	"testing"
)

func envLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestNewKEKProviderFromURI_FailClosedMatrix(t *testing.T) {
	// Unknown scheme.
	if _, _, err := NewKEKProviderFromURI("azure-kv://vault/keys/k1", "kek_v1", envLookup(nil)); err == nil {
		t.Fatal("unknown scheme accepted")
	}
	// PKCS#11: hermetic pure-Go build has no C module loader (NFR-017).
	_, _, err := NewKEKProviderFromURI("pkcs11://label=tanpopo-master-v1", "kek_hsm_v1", envLookup(nil))
	if !errors.Is(err, ErrPKCS11BackendUnavailable) {
		t.Fatalf("pkcs11 URI error = %v, want ErrPKCS11BackendUnavailable", err)
	}
	// AWS without region/credentials.
	if _, _, err := NewKEKProviderFromURI("aws-kms://key-1234", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "region") {
		t.Fatalf("aws no-region error = %v", err)
	}
	if _, _, err := NewKEKProviderFromURI("aws-kms://key-1234?region=us-east-1", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "TANPOPO_KMS_AWS") {
		t.Fatalf("aws no-creds error = %v", err)
	}
	// GCP without token.
	if _, _, err := NewKEKProviderFromURI("gcp-kms://projects/p/locations/l/keyRings/r/cryptoKeys/k", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "TANPOPO_KMS_GCP") {
		t.Fatalf("gcp no-token error = %v", err)
	}
	// Vault Transit without token.
	if _, _, err := NewKEKProviderFromURI("vault-transit://tanpopo-master", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "TANPOPO_KMS_VAULT_TOKEN") {
		t.Fatalf("vault no-token error = %v", err)
	}
}

func TestNewKEKProviderFromURI_ConstructsProviders(t *testing.T) {
	awsProv, awsInfo, err := NewKEKProviderFromURI("aws-kms://key-1234?region=eu-west-1", "kek_v1", envLookup(map[string]string{
		"TANPOPO_KMS_AWS_ACCESS_KEY_ID":     "AKIATEST",
		"TANPOPO_KMS_AWS_SECRET_ACCESS_KEY": "secret",
	}))
	if err != nil {
		t.Fatalf("aws construct: %v", err)
	}
	if awsProv == nil || awsInfo.ProviderKind != "AWS_KMS" || awsInfo.KeyID != "kek_v1" || !strings.Contains(awsInfo.KeyURI, "key-1234") {
		t.Fatalf("aws info = %+v prov=%v", awsInfo, awsProv)
	}

	gcpProv, gcpInfo, err := NewKEKProviderFromURI("gcp-kms://projects/p/locations/l/keyRings/r/cryptoKeys/k", "kek_v2", envLookup(map[string]string{
		"TANPOPO_KMS_GCP_ACCESS_TOKEN": "ya29.test",
	}))
	if err != nil {
		t.Fatalf("gcp construct: %v", err)
	}
	if gcpProv == nil || gcpInfo.ProviderKind != "GCP_KMS" {
		t.Fatalf("gcp info = %+v", gcpInfo)
	}

	vtProv, vtInfo, err := NewKEKProviderFromURI("openbao://tanpopo-master", "kek_v3", envLookup(map[string]string{
		"TANPOPO_KMS_VAULT_ADDR":  "https://vault.internal:8200",
		"TANPOPO_KMS_VAULT_TOKEN": "hvs.test",
	}))
	if err != nil {
		t.Fatalf("vault construct: %v", err)
	}
	if vtProv == nil || vtInfo.ProviderKind != "VAULT_TRANSIT" || !strings.Contains(vtInfo.KeyURI, "tanpopo-master") {
		t.Fatalf("vault info = %+v", vtInfo)
	}
}

func TestNewKEKProviderFromURI_MoreFailClosedBranches(t *testing.T) {
	// Nil env lookup falls back to the process environment (no creds set
	// in the hermetic test env), so AWS construction fails on credentials.
	if _, _, err := NewKEKProviderFromURI("aws-kms://key-1234?region=us-east-1", "kek_v1", nil); err == nil || !strings.Contains(err.Error(), "TANPOPO_KMS_AWS") {
		t.Fatalf("aws nil-lookup error = %v, want credentials error", err)
	}
	// No scheme at all is not a URI factory input.
	if _, _, err := NewKEKProviderFromURI("key-1234", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "master key URI") {
		t.Fatalf("no-scheme error = %v, want invalid-URI error", err)
	}
	// Empty remote refs are rejected per scheme before credential checks.
	if _, _, err := NewKEKProviderFromURI("aws-kms://", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "key id or ARN") {
		t.Fatalf("aws empty-ref error = %v", err)
	}
	if _, _, err := NewKEKProviderFromURI("gcp-kms://", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "key name") {
		t.Fatalf("gcp empty-ref error = %v", err)
	}
	if _, _, err := NewKEKProviderFromURI("vault-transit://", "kek_v1", envLookup(nil)); err == nil || !strings.Contains(err.Error(), "key name") {
		t.Fatalf("vault empty-ref error = %v", err)
	}
	// A region containing a space makes the derived AWS endpoint invalid;
	// the constructor error must propagate (never echo the URI).
	if _, _, err := NewKEKProviderFromURI("aws-kms://key-1234", "kek_v1", envLookup(map[string]string{
		"TANPOPO_KMS_AWS_REGION":            "bad region",
		"TANPOPO_KMS_AWS_ACCESS_KEY_ID":     "AKIATEST",
		"TANPOPO_KMS_AWS_SECRET_ACCESS_KEY": "secret",
	})); err == nil {
		t.Fatal("aws bad-region endpoint accepted")
	}
}

func TestNewKEKProviderFromURI_VaultDefaultsAndBadAddr(t *testing.T) {
	// Token only: default address and mount are applied.
	prov, info, err := NewKEKProviderFromURI("vault-transit://tanpopo-master", "kek_v9", envLookup(map[string]string{
		"TANPOPO_KMS_VAULT_TOKEN": "hvs.test",
	}))
	if err != nil {
		t.Fatalf("vault defaults construct: %v", err)
	}
	if prov == nil || info.KeyID != "kek_v9" {
		t.Fatalf("vault defaults info = %+v prov=%v", info, prov)
	}
	// Unparseable configured address fails closed in the constructor.
	if _, _, err := NewKEKProviderFromURI("vault-transit://tanpopo-master", "kek_v9", envLookup(map[string]string{
		"TANPOPO_KMS_VAULT_ADDR":  "://bad addr",
		"TANPOPO_KMS_VAULT_TOKEN": "hvs.test",
	})); err == nil {
		t.Fatal("vault bad address accepted")
	}
}
