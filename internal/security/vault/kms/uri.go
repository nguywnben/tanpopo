// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package kms

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/nguywnben/tanpopo/internal/security/vault"
)

// Environment knobs for URI-bootstrapped KMS providers (TP-IMP-0052,
// BR-059-02). Credentials are read only from these explicit variables: the
// hand-rolled SigV4/OAuth flows in this package never fall back to ambient
// instance metadata, keeping boot fail-closed and hermetic-test friendly.
const (
	EnvAWSRegion       = "TANPOPO_KMS_AWS_REGION"
	EnvAWSAccessKeyID  = "TANPOPO_KMS_AWS_ACCESS_KEY_ID"
	EnvAWSSecretKey    = "TANPOPO_KMS_AWS_SECRET_ACCESS_KEY"
	EnvAWSSessionToken = "TANPOPO_KMS_AWS_SESSION_TOKEN"
	EnvGCPToken        = "TANPOPO_KMS_GCP_ACCESS_TOKEN"
	EnvVaultAddr       = "TANPOPO_KMS_VAULT_ADDR"
	EnvVaultToken      = "TANPOPO_KMS_VAULT_TOKEN"
	EnvVaultMount      = "TANPOPO_KMS_VAULT_MOUNT"
	EnvVaultNamespace  = "TANPOPO_KMS_VAULT_NAMESPACE"
	defaultVaultAddr   = "https://127.0.0.1:8200"
	defaultVaultMount  = "transit"
)

// NewKEKProviderFromURI constructs the KEK provider named by a master-key
// URI (aws-kms://, gcp-kms://, vault-transit://, openbao://, pkcs11://) for
// local kek_key_id keyID, plus its vault_kek_registry metadata. The URI
// reference (key id/ARN, GCP key name, transit key name, token label) is
// the remote key identity; keyID stays the local registry identifier so
// org_encryption_keys.kek_key_id attribution survives provider swaps.
// Unknown schemes, missing regions, and missing credentials fail closed.
func NewKEKProviderFromURI(uriRef, keyID string, lookupEnv func(string) (string, bool)) (vault.KEKProvider, vault.KEKProviderInfo, error) {
	if lookupEnv == nil {
		lookupEnv = func(string) (string, bool) { return "", false }
	}
	env := func(name string) string {
		v, _ := lookupEnv(name)
		return strings.TrimSpace(v)
	}
	u, err := url.Parse(strings.TrimSpace(uriRef))
	if err != nil || u.Scheme == "" {
		return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms: invalid master key URI %q", vault.ErrInvalidInput, uriRef)
	}
	remoteRef := strings.Trim(u.Host+u.Path, "/")
	switch u.Scheme {
	case "aws-kms":
		if remoteRef == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/aws URI must carry a key id or ARN", vault.ErrInvalidInput)
		}
		region := u.Query().Get("region")
		if region == "" {
			region = env(EnvAWSRegion)
		}
		if region == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/aws region required (?region= or %s)", vault.ErrInvalidInput, EnvAWSRegion)
		}
		accessKey := env(EnvAWSAccessKeyID)
		secretKey := env(EnvAWSSecretKey)
		if accessKey == "" || secretKey == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/aws credentials required (%s and %s)", vault.ErrInvalidInput, EnvAWSAccessKeyID, EnvAWSSecretKey)
		}
		prov, err := NewAWSKMSProvider(AWSKMSConfig{
			Region:      region,
			ActiveKeyID: remoteRef,
			Creds: StaticAWSCredentials{Creds: AWSCredentials{
				AccessKeyID:     accessKey,
				SecretAccessKey: secretKey,
				SessionToken:    env(EnvAWSSessionToken),
			}},
		})
		if err != nil {
			return nil, vault.KEKProviderInfo{}, err
		}
		return prov, vault.KEKProviderInfo{KeyID: keyID, ProviderKind: "AWS_KMS", KeyURI: "aws-kms://" + remoteRef}, nil
	case "gcp-kms":
		if remoteRef == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/gcp URI must carry a crypto key name", vault.ErrInvalidInput)
		}
		token := env(EnvGCPToken)
		if token == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/gcp access token required (%s)", vault.ErrInvalidInput, EnvGCPToken)
		}
		prov, err := NewGCPKMSProvider(GCPKMSConfig{
			ActiveKeyName: remoteRef,
			TokenSource:   StaticBearerToken(token),
		})
		if err != nil {
			return nil, vault.KEKProviderInfo{}, err
		}
		return prov, vault.KEKProviderInfo{KeyID: keyID, ProviderKind: "GCP_KMS", KeyURI: "gcp-kms://" + remoteRef}, nil
	case "vault-transit", "openbao":
		if remoteRef == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/vault URI must carry a transit key name", vault.ErrInvalidInput)
		}
		token := env(EnvVaultToken)
		if token == "" {
			return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms/vault token required (%s)", vault.ErrInvalidInput, EnvVaultToken)
		}
		addr := env(EnvVaultAddr)
		if addr == "" {
			addr = defaultVaultAddr
		}
		mount := env(EnvVaultMount)
		if mount == "" {
			mount = defaultVaultMount
		}
		prov, err := NewVaultTransitProvider(VaultTransitConfig{
			Address:       addr,
			Token:         token,
			Namespace:     env(EnvVaultNamespace),
			Mount:         mount,
			ActiveKeyName: remoteRef,
		})
		if err != nil {
			return nil, vault.KEKProviderInfo{}, err
		}
		return prov, vault.KEKProviderInfo{KeyID: keyID, ProviderKind: "VAULT_TRANSIT", KeyURI: "vault-transit://" + remoteRef}, nil
	case "pkcs11":
		// Pure-go hermetic builds cannot load a PKCS#11 C module; the
		// provider exists for composition roots that inject a backend
		// (NewPKCS11Provider). Fail closed instead of silently downgrading
		// to a local static key.
		return nil, vault.KEKProviderInfo{}, fmt.Errorf("kms/pkcs11 URI %q: %w", uriRef, ErrPKCS11BackendUnavailable)
	default:
		return nil, vault.KEKProviderInfo{}, fmt.Errorf("%w: kms: unsupported master key URI scheme %q (supported: aws-kms, gcp-kms, vault-transit, openbao, pkcs11)", vault.ErrInvalidInput, u.Scheme)
	}
}
