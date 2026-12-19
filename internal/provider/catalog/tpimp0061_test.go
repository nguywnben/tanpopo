// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// AC-013-03: Cookie material in connection config is rejected at write time,
// including nested header maps, before persistence.
func TestTPIMP0061CookieConfigRejectedAtWrite(t *testing.T) {
	cases := []string{
		`{"headers":{"Cookie":"session=abc"}}`,
		`{"headers":{"cookie":"session=abc"}}`,
		`{"Set-Cookie":"session=abc"}`,
		`{"auth":{"nested":{"COOKIE":"session=abc"}}}`,
	}
	for _, cfg := range cases {
		err := validateConnectionConfigOnWrite(AuthModeAPIKey, cfg)
		if !errors.Is(err, ErrCookieHeaderForbidden) {
			t.Fatalf("cfg %s: expected ErrCookieHeaderForbidden, got %v", cfg, err)
		}
		if !errors.Is(err, port.ErrInvalidInput) {
			t.Fatalf("cfg %s: expected wrapped ErrInvalidInput, got %v", cfg, err)
		}
	}
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, `{"headers":{"Authorization":"Bearer x"}}`); err != nil {
		t.Fatalf("non-cookie config unexpectedly rejected: %v", err)
	}
}

// AC-013-02: an explicit ambient role ARN outside the operator allowlist is
// denied; allowlisted roles and ambient-default bindings pass.
func TestTPIMP0061AmbientWIFAllowlist(t *testing.T) {
	t.Setenv(EnvWIFAllowedRoleARNs, "arn:aws:iam::111122223333:role/allowed-wif")
	cfg := `{"role_arn":"arn:aws:iam::999988887777:role/pod-ambient","workload_identity_mode":"AWS_IRSA"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, cfg); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("expected ErrAmbientWIFNotAllowlisted, got %v", err)
	}
	ok := `{"role_arn":"arn:aws:iam::111122223333:role/allowed-wif","workload_identity_mode":"AZURE_ENTRA_ID"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, ok); err != nil {
		t.Fatalf("allowlisted role unexpectedly rejected: %v", err)
	}
	ambient := `{"workload_identity_mode":"GCP_WORKLOAD_IDENTITY"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, ambient); err != nil {
		t.Fatalf("ambient-default binding unexpectedly rejected: %v", err)
	}
	badMode := `{"workload_identity_mode":"PASSWORD_GRANT"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, badMode); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad workload mode, got %v", err)
	}
	// Empty allowlist fails closed for any explicit role ARN.
	t.Setenv(EnvWIFAllowedRoleARNs, "")
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, ok); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("expected fail-closed ambient denial with empty allowlist, got %v", err)
	}
}

// AC-013-01: OAuth grant sanity is enforced at write time for OAUTH2 mode.
func TestTPIMP0061OAuthGrantValidation(t *testing.T) {
	if err := validateConnectionConfigOnWrite(AuthModeOAuth2, `{"oauth_grant":"client_credentials"}`); err != nil {
		t.Fatalf("valid oauth grant rejected: %v", err)
	}
	if err := validateConnectionConfigOnWrite(AuthModeOAuth2, `{"flow":"device_code"}`); err != nil {
		t.Fatalf("valid device flow rejected: %v", err)
	}
	if err := validateConnectionConfigOnWrite(AuthModeOAuth2, `{"oauth_grant":"password"}`); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for password grant, got %v", err)
	}
}
