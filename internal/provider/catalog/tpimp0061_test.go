// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"errors"
	"strings"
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
	ok := `{"role_arn":"arn:aws:iam::111122223333:role/allowed-wif","workload_identity_mode":"AWS_IRSA"}`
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

// M-1: ambient-WIF enforcement is fail-closed on every path — whenever
// workload_identity_mode is present (any auth mode), role_arn is found
// recursively and case-insensitively, and nested forms cannot bypass.
func TestTPIMP0061AmbientWIFRecursiveAndAnyMode(t *testing.T) {
	t.Setenv(EnvWIFAllowedRoleARNs, "arn:aws:iam::111122223333:role/allowed-wif")
	const evil = "arn:aws:iam::999988887777:role/pod-ambient"

	// workload_identity_mode present under API_KEY must still be enforced.
	cfg := `{"workload_identity_mode":"AWS_IRSA","role_arn":"` + evil + `"}`
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, cfg); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("API_KEY mode with wi_mode+evil role: expected ErrAmbientWIFNotAllowlisted, got %v", err)
	}
	// Nested form.
	nested := `{"workload_identity":{"role_arn":"` + evil + `"}}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, nested); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("nested role_arn: expected ErrAmbientWIFNotAllowlisted, got %v", err)
	}
	// Case/whitespace-variant keys.
	variant := `{"Workload_Identity_Mode":"AWS_IRSA"," ROLE_ARN ":"` + evil + `"}`
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, variant); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("case/space variant keys: expected ErrAmbientWIFNotAllowlisted, got %v", err)
	}
	// Array-nested form.
	arr := `{"items":[{"aws_role_arn":"` + evil + `"}]}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, arr); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("array-nested role_arn: expected ErrAmbientWIFNotAllowlisted, got %v", err)
	}
	// Stored config with a bare role_arn (no wi_mode) is allowed under
	// API_KEY at create, but revalidation under WORKLOAD_IDENTITY (the
	// UPDATE transition path) must reject it.
	bare := `{"role_arn":"` + evil + `"}`
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, bare); err != nil {
		t.Fatalf("bare role_arn under API_KEY create unexpectedly rejected: %v", err)
	}
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, bare); !errors.Is(err, ErrAmbientWIFNotAllowlisted) {
		t.Fatalf("bare role_arn revalidated as WI: expected ErrAmbientWIFNotAllowlisted, got %v", err)
	}
}

// L-3: Entra tenant/client/scope formats and pinned endpoint at write time.
func TestTPIMP0061EntraWriteValidation(t *testing.T) {
	t.Setenv("TANPOPO_ENTRA_ALLOWED_TOKEN_ENDPOINTS", "")
	guid := "11111111-2222-3333-4444-555555555555"
	client := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	valid := `{"workload_identity_mode":"AZURE_ENTRA_ID","tenant_id":"` + guid + `","client_id":"` + client + `","scopes":["https://cognitiveservices.azure.com/.default"]}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, valid); err != nil {
		t.Fatalf("valid Entra config rejected: %v", err)
	}
	badTenant := `{"workload_identity_mode":"AZURE_ENTRA_ID","tenant_id":"not a tenant!!","client_id":"` + client + `"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, badTenant); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("bad tenant: expected ErrInvalidInput, got %v", err)
	}
	badClient := `{"workload_identity_mode":"AZURE_ENTRA_ID","tenant_id":"` + guid + `","client_id":"app-123"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, badClient); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("bad client: expected ErrInvalidInput, got %v", err)
	}
	badScope := `{"workload_identity_mode":"AZURE_ENTRA_ID","tenant_id":"` + guid + `","client_id":"` + client + `","scopes":["not a scope"]}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, badScope); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("bad scope: expected ErrInvalidInput, got %v", err)
	}
	override := `{"workload_identity_mode":"AZURE_ENTRA_ID","tenant_id":"` + guid + `","client_id":"` + client + `","token_endpoint":"https://evil.example.com/token"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, override); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("endpoint override: expected ErrInvalidInput, got %v", err)
	}
	missing := `{"workload_identity_mode":"AZURE_ENTRA_ID"}`
	if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, missing); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("missing tenant/client: expected ErrInvalidInput, got %v", err)
	}
}

// O2 (QA bypass on 8173ac2e): WORKLOAD_IDENTITY with empty "{}" config
// still requires an explicit workload_identity_mode.
func TestTPIMP0061WorkloadIdentityEmptyConfigRequiresMode(t *testing.T) {
	for _, cfg := range []string{"", "{}", "  {}  "} {
		if err := validateConnectionConfigOnWrite(AuthModeWorkloadIdentity, cfg); !errors.Is(err, port.ErrInvalidInput) {
			t.Fatalf("WI empty config %q: expected ErrInvalidInput, got %v", cfg, err)
		}
		if err := validateConnectionConfigOnWrite(AuthModeAPIKey, cfg); err != nil {
			t.Fatalf("API_KEY empty config %q: unexpected error %v", cfg, err)
		}
	}
}

// L-1: Cookie guard trims keys and fails closed past depth/size limits.
func TestTPIMP0061CookieGuardTrimAndDepth(t *testing.T) {
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, `{"headers":{" cookie":"session=abc"}}`); !errors.Is(err, ErrCookieHeaderForbidden) {
		t.Fatalf("space-padded cookie key: expected ErrCookieHeaderForbidden, got %v", err)
	}
	deep := `{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"a":{"cookie":"x"}}}}}}}}}}}}}}}}}}}}}}`
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, deep); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("deep nesting: expected fail-closed ErrInvalidInput, got %v", err)
	}
	big := `{"headers":{"x":"` + strings.Repeat("a", 1<<20) + `"}}`
	if err := validateConnectionConfigOnWrite(AuthModeAPIKey, big); !errors.Is(err, port.ErrInvalidInput) {
		t.Fatalf("oversize config: expected ErrInvalidInput, got %v", err)
	}
}
