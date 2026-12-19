// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package broker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	egressinternal "github.com/nguywnben/tanpopo/internal/security/egress"
)

// workloadIdentityModeForSlot derives the federation exchange mode from the
// host-authoritative slot configuration.
func workloadIdentityModeForSlot(slot *ResolvedSlot) WorkloadIdentityMode {
	switch strings.ToUpper(strings.TrimSpace(slot.WorkloadIdentityMode)) {
	case string(WorkloadIdentityAzureEntraID):
		return WorkloadIdentityAzureEntraID
	case string(WorkloadIdentityGCPFederation):
		return WorkloadIdentityGCPFederation
	case string(WorkloadIdentityAWSIRSA):
		return WorkloadIdentityAWSIRSA
	}
	joined := strings.ToLower(slot.AdapterSlug + " " + slot.WorkloadIdentityMode)
	switch {
	case strings.Contains(joined, "entra") || strings.Contains(joined, "azure") || strings.Contains(joined, "foundry"):
		return WorkloadIdentityAzureEntraID
	case strings.Contains(joined, "vertex") || strings.Contains(joined, "gcp") || strings.Contains(joined, "google"):
		return WorkloadIdentityGCPFederation
	default:
		return WorkloadIdentityAWSIRSA
	}
}

// injectWorkloadIdentityCredential performs a keyless federation exchange for
// a WORKLOAD_IDENTITY slot and injects the short-lived credential without
// unsealing any stored secret (M-2). Stored-token fallback is deliberately
// absent: an unconfigured exchanger fails closed with
// ErrWorkloadIdentityNotWired so operators cannot mistake a long-lived
// stored token for federation.
func (b *BlindHostCredentialBroker) injectWorkloadIdentityCredential(ctx context.Context, req EgressRequest, gated *http.Request, item brokerSlotPlan, parsedURL *url.URL, scrubber *secretScrubber) error {
	if b.workloadExchanger == nil || (b.ambientTokenSource == nil && b.ambientTokenFilePath == "") {
		b.recordAudit(ctx, req, "broker.workload_identity_not_wired", map[string]any{
			"slot_name":   item.inj.SecretSlotName,
			"target_host": parsedURL.Host,
		})
		return &egressinternal.Error{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       "workload_identity_not_configured",
			Message:    "workload identity federation is not configured on this gateway",
			Err:        ErrWorkloadIdentityNotWired,
		}
	}
	mode := workloadIdentityModeForSlot(item.slot)
	var exchangePolicy *egressinternal.Policy
	entraEndpoint := ""
	// N-1: the Entra endpoint override and its loopback-allowing exchange
	// policy apply to AZURE_ENTRA_ID only. AWS/GCP exchanges always use
	// their pinned defaults and can never present credentials to an
	// operator-configured Entra URL.
	if mode == WorkloadIdentityAzureEntraID && b.entraEndpoint != "" {
		entraEndpoint = b.entraEndpoint
		if eu, perr := url.Parse(b.entraEndpoint); perr == nil && eu.Host != "" {
			// Operator-configured deployment endpoint (allowlist-enforced at
			// exchange time); mirror its scheme/host in the exchange policy.
			exchangePolicy = &egressinternal.Policy{
				AllowedHosts:   []string{eu.Host},
				AllowPrivateIP: true,
				AllowedCIDRs:   []string{"127.0.0.0/8", "::1/128"},
				RequireTLS:     eu.Scheme == "https",
			}
		}
	}
	binding := WorkloadIdentityBinding{
		BindingID:         "wif|" + req.OrgID + "|" + req.ConnectionID,
		OrgID:             req.OrgID,
		Mode:              mode,
		AllowedHosts:      item.slot.AllowedHosts,
		RoleARN:           item.slot.RoleARN,
		STSEndpoint:       entraEndpoint,
		Audience:          item.slot.TokenAudience,
		Scopes:            append([]string(nil), item.slot.Scopes...),
		AllowedTokenRoots: append([]string(nil), b.wiTokenRoots...),
		TenantID:          item.slot.TenantID,
		ClientID:          item.slot.ClientID,
		EgressPolicy:      exchangePolicy,
		HostResolver:      b.hostResolver,
	}
	// N-2: production file-backed ambient tokens go through the guarded
	// reader (roots + symlink + size checks in readAmbientOIDCToken) via
	// TokenFilePath; a func TokenSource is used only when no file is set.
	if b.ambientTokenFilePath != "" {
		binding.TokenFilePath = b.ambientTokenFilePath
	} else {
		binding.TokenSource = b.ambientTokenSource
	}
	creds, err := b.workloadExchanger.ExchangeHostCredentials(ctx, binding, parsedURL.Hostname())
	if err != nil {
		b.recordAudit(ctx, req, "broker.workload_identity_exchange_failed", map[string]any{
			"slot_name":   item.inj.SecretSlotName,
			"target_host": parsedURL.Host,
			"mode":        string(mode),
			"reason":      err.Error(),
		})
		if isAmbientWIFDenial(err) {
			return &egressinternal.Error{
				HTTPStatus: http.StatusForbidden,
				Code:       "ambient_wif_not_allowlisted",
				Message:    "workload identity role is not on the operator allowlist",
				Err:        err,
			}
		}
		return fmt.Errorf("broker: workload identity exchange failed: %w", err)
	}
	defer creds.Zeroize()
	if auditErr := b.recordAudit(ctx, req, "broker.workload_identity_exchanged", map[string]any{
		"slot_name":   item.inj.SecretSlotName,
		"target_host": parsedURL.Host,
		"mode":        string(mode),
	}); auditErr != nil {
		return fmt.Errorf("broker: audit workload identity exchange: %w", auditErr)
	}

	now := time.UnixMilli(b.nowMs()).UTC()
	if len(creds.BearerToken) > 0 {
		if item.inj.Location == TargetHostCryptoSign {
			return &egressinternal.Error{
				HTTPStatus: http.StatusBadGateway,
				Code:       "workload_identity_mode_mismatch",
				Message:    "federated bearer credentials cannot satisfy a crypto-sign injection",
				Err:        ErrInvalidEgressRequest,
			}
		}
		scrubber.addSecret(creds.BearerToken)
		_, aerr := applyCredentialInjection(gated, item.inj, creds.BearerToken, scrubber, now)
		return aerr
	}
	if creds.Mode == WorkloadIdentityAWSIRSA {
		if item.inj.Location != TargetHostCryptoSign {
			return &egressinternal.Error{
				HTTPStatus: http.StatusBadGateway,
				Code:       "workload_identity_mode_mismatch",
				Message:    "AWS federated credentials require a crypto-sign injection",
				Err:        ErrInvalidEgressRequest,
			}
		}
		awsJSON, jerr := creds.AWSCredentialJSON()
		if jerr != nil {
			return fmt.Errorf("broker: workload identity AWS credential encoding failed: %w", jerr)
		}
		defer clear(awsJSON)
		scrubber.addSecret(awsJSON)
		_, aerr := applyCredentialInjection(gated, item.inj, awsJSON, scrubber, now)
		return aerr
	}
	return fmt.Errorf("%w: federation exchange returned no usable credential for mode %s", ErrWorkloadIdentityConfig, mode)
}

func isAmbientWIFDenial(err error) bool {
	return errors.Is(err, ErrAmbientWIFNotAllowlisted)
}
