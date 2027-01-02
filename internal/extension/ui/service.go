// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// ErrProviderUnavailable reports that no host data/action port is wired
// for the requested surface. Ports are fail-closed: an unwired provider
// is a 503-style degradation, never a silent empty success.
var ErrProviderUnavailable = errors.New("ui: provider not wired")

// ErrUnknownDataSource / ErrUnknownAction report identifiers that are not
// declared by the installation's active descriptor.
var (
	ErrUnknownDataSource = errors.New("ui: unknown data source")
	ErrUnknownAction     = errors.New("ui: unknown action")
)

// ErrSecretPayloadMisuse reports secret values travelling outside the
// secret channel (in values, or staged for Four-Eyes).
var ErrSecretPayloadMisuse = errors.New("ui: secret values must use the secret channel only")

// DataRequest identifies one declared ui-data resolution.
type DataRequest struct {
	OrgID              string
	InstallationID     string
	PackageID          string
	SourceID           string
	RequiredPermission string
	MaxPayloadBytes    int
}

// DataProvider resolves declared data sources host-side (guest execution
// or host data plane). Implementations must honor MaxPayloadBytes and
// must never return declared secret-slot values.
type DataProvider interface {
	FetchDataSource(ctx context.Context, req DataRequest) ([]byte, error)
}

// ActionInvocation is one allowlisted host action dispatch. Secrets are
// carried ONLY in Secrets, bound for the Vault/BlindHostCredentialBroker
// path by the executor; Values must never contain secret material.
type ActionInvocation struct {
	OrgID          string
	InstallationID string
	PackageID      string
	ActionID       string
	RiskClass      string
	ActorID        string
	Values         map[string]any
	Secrets        map[string]string
}

// ActionExecutor executes declared actions host-side (sandboxed guest or
// host broker). HIGH_RISK_FOUR_EYES invocations never reach the executor
// until the four-eyes staging slice lands (see handler DEV note); the
// executor must treat Secrets as broker-bound and never echo them.
type ActionExecutor interface {
	ExecuteAction(ctx context.Context, inv ActionInvocation) ([]byte, error)
}

// Service bundles descriptor persistence with the fail-closed ports.
type Service struct {
	store          Store
	dataProvider   DataProvider
	actionExecutor ActionExecutor
}

// NewService constructs the engine. Nil ports are allowed and fail closed
// at call time (ErrProviderUnavailable); nil store is an error.
func NewService(store Store, dataProvider DataProvider, actionExecutor ActionExecutor) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: ui service requires a store", port.ErrInvalidInput)
	}
	return &Service{store: store, dataProvider: dataProvider, actionExecutor: actionExecutor}, nil
}

// ValidateAndPersist validates raw against the frozen schema, canonicalizes
// it (JCS), and upserts one row per contribution slot for the version.
// It returns the typed descriptor and the canonical SHA-256.
func (s *Service) ValidateAndPersist(ctx context.Context, extensionVersionID string, raw []byte) (*Descriptor, string, error) {
	if extensionVersionID == "" {
		return nil, "", fmt.Errorf("%w: extension version id is required", port.ErrInvalidInput)
	}
	descriptor, canonical, err := Validate(raw)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(canonical)
	sha := hex.EncodeToString(sum[:])
	for _, contribution := range descriptor.Contributions {
		row := Row{
			ID:                 RowIDFor(extensionVersionID, string(contribution.Slot)),
			ExtensionVersionID: extensionVersionID,
			SlotName:           string(contribution.Slot),
			SchemaVersion:      SchemaVersion,
			DescriptorJSON:     canonical,
			DescriptorSHA256:   sha,
			RequiredPermission: contribution.RequiredPermission,
		}
		if err := s.store.UpsertDescriptor(ctx, row); err != nil {
			return nil, "", err
		}
	}
	return descriptor, sha, nil
}

// ListForOrg returns descriptor entries visible to an org (empty orgID =
// instance-wide operator view; caller enforces RBAC).
func (s *Service) ListForOrg(ctx context.Context, orgID string) ([]ListEntry, error) {
	return s.store.ListByOrg(ctx, orgID)
}

// LoadForInstallation returns the active descriptor for an installation,
// re-validating the stored bytes at render time (authoritative fence at
// pack, stage, and render per DOC-13 §6.1). Stored bytes that fail
// validation surface as ErrInvalidDescriptor, never as partial UI.
func (s *Service) LoadForInstallation(ctx context.Context, installationID string) (*Descriptor, string, string, error) {
	entries, err := s.store.ListByInstallation(ctx, installationID)
	if err != nil {
		return nil, "", "", err
	}
	if len(entries) == 0 {
		return nil, "", "", ErrDescriptorNotFound
	}
	row := entries[0].Row
	descriptor, canonical, err := Validate(row.DescriptorJSON)
	if err != nil {
		return nil, "", "", err
	}
	// Defense in depth: the stored SHA must match the canonical bytes.
	sum := sha256.Sum256(canonical)
	if hex.EncodeToString(sum[:]) != row.DescriptorSHA256 {
		return nil, "", "", fmt.Errorf("%w: stored descriptor integrity mismatch", ErrInvalidDescriptor)
	}
	return descriptor, row.DescriptorSHA256, entries[0].PackageID, nil
}

// FetchDataSource resolves a declared source through the wired provider,
// enforces the declared payload ceiling, and strips any key colliding
// with a declared write-only secret slot before returning bytes to the
// browser (fail-closed when no provider is wired).
func (s *Service) FetchDataSource(ctx context.Context, orgID, installationID, sourceID string) ([]byte, *DataSource, error) {
	descriptor, _, packageID, err := s.LoadForInstallation(ctx, installationID)
	if err != nil {
		return nil, nil, err
	}
	source := descriptor.DataSourceByID(sourceID)
	if source == nil {
		return nil, nil, ErrUnknownDataSource
	}
	if s.dataProvider == nil {
		return nil, source, ErrProviderUnavailable
	}
	payload, err := s.dataProvider.FetchDataSource(ctx, DataRequest{
		OrgID:              orgID,
		InstallationID:     installationID,
		PackageID:          packageID,
		SourceID:           source.SourceID,
		RequiredPermission: source.RequiredPermission,
		MaxPayloadBytes:    source.MaxPayloadBytes,
	})
	if err != nil {
		return nil, source, err
	}
	if len(payload) == 0 || len(payload) > source.MaxPayloadBytes {
		return nil, source, fmt.Errorf("%w: data source payload exceeds declared ceiling", ErrInvalidDescriptor)
	}
	cleaned, err := StripSecretSlots(payload, descriptor.SecretSlotNames())
	if err != nil {
		return nil, source, err
	}
	if !json.Valid(cleaned) {
		return nil, source, fmt.Errorf("%w: data source returned malformed JSON", ErrInvalidDescriptor)
	}
	return cleaned, source, nil
}

// DispatchAction validates and executes one declared action. Secret
// values extracted from the request envelope travel only in
// ActionInvocation.Secrets; values colliding with declared secret slots
// are rejected. HIGH_RISK_FOUR_EYES actions fail closed here as well as
// in the handler (defense in depth): staging is a separate slice.
func (s *Service) DispatchAction(ctx context.Context, inv ActionInvocation, descriptor *Descriptor) ([]byte, *ActionDescriptor, error) {
	action := descriptor.ActionByID(inv.ActionID)
	if action == nil {
		return nil, nil, ErrUnknownAction
	}
	inv.RiskClass = action.RiskClass
	if action.RiskClass == RiskHighRiskFourEyes {
		return nil, action, ErrFourEyesStagingUnavailable
	}
	if err := ValidateActionSecrets(inv.Values, inv.Secrets, descriptor.SecretSlotNames()); err != nil {
		return nil, action, err
	}
	if s.actionExecutor == nil {
		return nil, action, ErrProviderUnavailable
	}
	out, err := s.actionExecutor.ExecuteAction(ctx, inv)
	if err != nil {
		return nil, action, err
	}
	// Executors must never echo secrets back toward the browser.
	if len(inv.Secrets) > 0 && len(out) > 0 {
		cleaned, cerr := StripSecretValues(out, inv.Secrets)
		if cerr != nil {
			return nil, action, cerr
		}
		out = cleaned
	}
	return out, action, nil
}

// ErrFourEyesStagingUnavailable marks HIGH_RISK_FOUR_EYES actions whose
// staging path (foureyes action type + apply dispatch) has not landed.
var ErrFourEyesStagingUnavailable = errors.New("ui: four-eyes staging for declarative actions is not wired")

// SplitActionBody splits a ui-actions request body into public values and
// the secret channel. Body shape: {"values": {...}, "secret_slots": {...}}.
func SplitActionBody(body []byte) (values map[string]any, secrets map[string]string, err error) {
	var envelope struct {
		Values      map[string]any    `json:"values"`
		SecretSlots map[string]string `json:"secret_slots"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, nil, fmt.Errorf("%w: malformed action payload", ErrInvalidDescriptor)
	}
	if envelope.Values == nil {
		envelope.Values = map[string]any{}
	}
	if envelope.SecretSlots == nil {
		envelope.SecretSlots = map[string]string{}
	}
	return envelope.Values, envelope.SecretSlots, nil
}

// ValidateActionSecrets enforces the secret channel contract: declared
// secret slot names must not appear in public values (at any depth), and
// the secret channel may only carry declared slot names.
func ValidateActionSecrets(values map[string]any, secrets map[string]string, declared []string) error {
	declaredSet := make(map[string]bool, len(declared))
	for _, name := range declared {
		declaredSet[name] = true
	}
	for slot := range secrets {
		if !declaredSet[slot] {
			return fmt.Errorf("%w: undeclared secret slot %q", ErrSecretPayloadMisuse, slot)
		}
	}
	return rejectSecretKeys(values, declaredSet)
}

func rejectSecretKeys(v any, declaredSet map[string]bool) error {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			if declaredSet[key] {
				return fmt.Errorf("%w: secret slot %q leaked into public values", ErrSecretPayloadMisuse, key)
			}
			if err := rejectSecretKeys(child, declaredSet); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range node {
			if err := rejectSecretKeys(child, declaredSet); err != nil {
				return err
			}
		}
	}
	return nil
}

// StripSecretSlots removes every object key colliding with a declared
// secret slot name from a JSON payload (ui-data responses).
func StripSecretSlots(payload []byte, slotNames []string) ([]byte, error) {
	if len(slotNames) == 0 {
		return payload, nil
	}
	declaredSet := make(map[string]bool, len(slotNames))
	for _, name := range slotNames {
		declaredSet[name] = true
	}
	var doc any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return nil, fmt.Errorf("%w: malformed JSON payload", ErrInvalidDescriptor)
	}
	stripKeys(doc, declaredSet)
	canonical, err := jcs.CanonicalizeJSON(mustMarshal(doc))
	if err != nil {
		return nil, err
	}
	return canonical, nil
}

// StripSecretValues removes any submitted secret value (exact string)
// appearing anywhere in an executor response payload.
func StripSecretValues(payload []byte, secrets map[string]string) ([]byte, error) {
	if len(secrets) == 0 || len(payload) == 0 {
		return payload, nil
	}
	values := make(map[string]bool, len(secrets))
	for _, v := range secrets {
		if v != "" {
			values[v] = true
		}
	}
	var doc any
	if err := json.Unmarshal(payload, &doc); err != nil {
		// Non-JSON bytes cannot be field-scrubbed: fail closed if any
		// submitted secret value appears verbatim.
		for _, secret := range secrets {
			if secret != "" && bytes.Contains(payload, []byte(secret)) {
				return nil, fmt.Errorf("%w: executor echoed a secret value", ErrSecretPayloadMisuse)
			}
		}
		return payload, nil
	}
	stripValues(doc, values)
	canonical, err := jcs.CanonicalizeJSON(mustMarshal(doc))
	if err != nil {
		return nil, err
	}
	return canonical, nil
}

func stripKeys(v any, declaredSet map[string]bool) {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			if declaredSet[key] {
				delete(node, key)
				continue
			}
			stripKeys(child, declaredSet)
		}
	case []any:
		for _, child := range node {
			stripKeys(child, declaredSet)
		}
	}
}

func stripValues(v any, values map[string]bool) {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			if s, ok := child.(string); ok && values[s] {
				node[key] = ""
				continue
			}
			stripValues(child, values)
		}
	case []any:
		for i, child := range node {
			if s, ok := child.(string); ok && values[s] {
				node[i] = ""
				continue
			}
			stripValues(child, values)
		}
	}
}

func mustMarshal(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		return []byte("null")
	}
	return raw
}
