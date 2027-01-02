// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package vkey implements canonical Virtual Key generation (vk_tp_<env>_<32_base62>),
// SHA-256 hash-only persistence, SM-05 state machine transitions (including
// dual-key grace rotation and non-revivable QUOTA_PAUSED -> REVOKED), and
// sub-second ConfigSnapshot + ActiveStreamRegistry revocation propagation (TP-IMP-0009).
package vkey

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

const (
	base62Alphabet    = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	randomKeyBodyLen  = 32
	maxGraceSeconds   = int64(259200) // 72 hours max grace window per SCR-13
	defaultMaxStreams = int64(50)
)

// Revocation modes matching virtual_keys.revocation_mode CHECK constraint.
const (
	RevokeModeStandard  = "STANDARD"
	RevokeModeEmergency = "EMERGENCY_SECURITY"
)

// Canonical Virtual Key lifecycle error sentinels.
var (
	ErrInvalidStateTransition = errors.New("vkey: invalid SM-05 state transition")
	ErrAlreadyRevoked         = errors.New("vkey: key already revoked")
	// ErrAllowedPlanesRequired maps to canonical 422 allowed_planes_required (PG-012).
	ErrAllowedPlanesRequired = errors.New("vkey: allowed_planes_required")
	ErrWitnessRecordFailed   = errors.New("vkey: witness_record_failed")
	ErrSnapshotSyncFailed    = errors.New("vkey: database mutation committed but snapshot refresh failed")
)

// CreateParams configures creation of a new Environment-bound Virtual Key (TP-BR-0103).
type CreateParams struct {
	OrgID                 string
	ProjectID             string
	EnvID                 string
	OwnerPrincipalID      *string
	Name                  string
	AllowedPlanes         string
	AllowedModels         []string
	AllowedRoutes         []string
	AllowedMCPTools       []string
	CIDRAllowlist         []string
	AttributionTags       map[string]string
	RPMLimit              *int64
	TPMLimit              *int64
	MaxConcurrentStreams  int64
	IsEphemeralPlayground bool
	ExpiresAtMs           *int64
	ActorID               string
}

// RotateParams configures zero-downtime Virtual Key rotation under optimistic locking.
type RotateParams struct {
	OrgID           string
	KeyID           string
	ExpectedVersion int64
	GraceSeconds    int64
	ActorID         string
}

// UpdateParams configures partial optimistic-locked Virtual Key metadata updates.
type UpdateParams struct {
	OrgID                string
	KeyID                string
	ExpectedVersion      int64
	Name                 *string
	RPMLimit             *int64
	ClearRPMLimit        bool
	TPMLimit             *int64
	ClearTPMLimit        bool
	MaxConcurrentStreams *int64
	AllowedPlanes        string
	HasAllowedPlanes     bool
	AllowedModels        []string
	HasAllowedModels     bool
	AllowedRoutes        []string
	HasAllowedRoutes     bool
	AllowedMCPTools      []string
	HasAllowedMCPTools   bool
	CIDRAllowlist        []string
	HasCIDRAllowlist     bool
	AttributionTags      map[string]string
	HasAttributionTags   bool
	ActorID              string
}

// RevokeParams configures standard or emergency security key revocation.
type RevokeParams struct {
	OrgID           string
	KeyID           string
	ExpectedVersion int64
	Mode            string
	Reason          string
	ActorID         string
}

// RevokeReceipt captures the updated VirtualKeySummary alongside severed active streams count.
type RevokeReceipt struct {
	Summary             *VirtualKeySummary
	SeveredStreamsCount int
}

// VirtualKeySummary exposes read-safe metadata — NEVER plaintext key material or hashes (UX-GR-01).
type VirtualKeySummary struct {
	ID                    string            `json:"id"`
	OrgID                 string            `json:"org_id"`
	ProjectID             string            `json:"project_id"`
	EnvID                 string            `json:"env_id"`
	OwnerPrincipalID      *string           `json:"owner_principal_id,omitempty"`
	Name                  string            `json:"name"`
	KeyPrefix             string            `json:"key_prefix"`
	LastFour              string            `json:"last_four"`
	State                 string            `json:"state"`
	AllowedPlanes         string            `json:"allowed_planes"`
	AllowedModels         []string          `json:"allowed_models"`
	AllowedRoutes         []string          `json:"allowed_routes"`
	AllowedMCPTools       []string          `json:"allowed_mcp_tools"`
	CIDRAllowlist         []string          `json:"cidr_allowlist"`
	AttributionTags       map[string]string `json:"attribution_tags"`
	RPMLimit              *int64            `json:"rpm_limit,omitempty"`
	TPMLimit              *int64            `json:"tpm_limit,omitempty"`
	MaxConcurrentStreams  int64             `json:"max_concurrent_streams"`
	IsEphemeralPlayground bool              `json:"is_ephemeral_playground"`
	GraceExpiresAtMs      *int64            `json:"grace_expires_at_ms,omitempty"`
	ExpiresAtMs           *int64            `json:"expires_at_ms,omitempty"`
	RevokedAtMs           *int64            `json:"revoked_at_ms,omitempty"`
	RevocationMode        *string           `json:"revocation_mode,omitempty"`
	Version               int64             `json:"version"`
	CreatedAtMs           int64             `json:"created_at_ms"`
	UpdatedAtMs           int64             `json:"updated_at_ms"`
}

// CreatedVirtualKey returns the read-safe summary plus the one-time SecretKey revealed solely at create/rotate.
type CreatedVirtualKey struct {
	Summary   VirtualKeySummary `json:"summary"`
	SecretKey string            `json:"secret_key"`
}

// ServiceConfig configures Virtual Key lifecycle management.
// Snapshots is REQUIRED by default to uphold ADR-0006 standalone emergency revocation (< 1s)
// and fail-closed CoW fencing. Set AllowDetachedControlPlane=true ONLY for split control-plane
// deployments where separate cluster propagation handles Data Plane node invalidation (TP-IMP-0040).
type ServiceConfig struct {
	DB                        *sql.DB
	NowMs                     func() int64
	Snapshots                 *snapshot.Manager
	AllowDetachedControlPlane bool
	AuditSink                 port.AuditSink
	OnChange                  func(context.Context, snapshot.ChangeEvent) // Optional Layer 1 Valkey Pub/Sub broadcast hook.
	// WitnessJournal/WitnessSigner optionally record CREDENTIAL_REVOKED
	// tombstone entries on key revocation (FEAT-067 / LC-04). Nil disables.
	WitnessJournal tombstone.Journal
	WitnessSigner  *tombstone.Signer
}

// Service manages SM-05 Virtual Key persistence, hashing, rotation, and revocation.
type Service struct {
	db             *sql.DB
	dialect        port.Dialect
	nowMs          func() int64
	snapshots      *snapshot.Manager
	auditSink      port.TxAuditSink
	onChange       func(context.Context, snapshot.ChangeEvent)
	witnessJournal tombstone.Journal
	witnessSigner  *tombstone.Signer
}

// NewService validates dependencies and constructs a Virtual Key Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.DB == nil {
		return nil, fmt.Errorf("%w: non-nil *sql.DB is required", port.ErrInvalidInput)
	}
	if cfg.Snapshots == nil && !cfg.AllowDetachedControlPlane {
		return nil, fmt.Errorf("%w: non-nil snapshot.Manager is required unless AllowDetachedControlPlane is explicitly enabled", port.ErrInvalidInput)
	}
	if cfg.AuditSink == nil {
		return nil, fmt.Errorf("%w: non-nil port.TxAuditSink is required", port.ErrInvalidInput)
	}
	txAudit, ok := cfg.AuditSink.(port.TxAuditSink)
	if !ok {
		return nil, fmt.Errorf("%w: AuditSink must implement port.TxAuditSink", port.ErrInvalidInput)
	}
	nowFn := cfg.NowMs
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{
		db:             cfg.DB,
		dialect:        port.DetectDialect(context.Background(), cfg.DB),
		nowMs:          nowFn,
		snapshots:      cfg.Snapshots,
		auditSink:      txAudit,
		witnessJournal: cfg.WitnessJournal,
		witnessSigner:  cfg.WitnessSigner,
		onChange:       cfg.OnChange,
	}, nil
}

// Create mints a new vk_tp_<env>_<32_base62> key, stores only its raw 32-byte SHA-256 digest,
// records a config_changelog entry, refreshes ConfigSnapshot, and returns the secret strictly once.
func (s *Service) Create(ctx context.Context, params CreateParams) (*CreatedVirtualKey, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	created, epoch, err := s.createTxWithEpoch(ctx, tx, params)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publishChange(ctx, snapshot.ChangeEvent{
		ConfigEpoch:  epoch,
		OrgID:        params.OrgID,
		EntityKind:   "virtual_key",
		EntityID:     created.Summary.ID,
		MutationType: port.MutationUpsert,
	})
	if syncErr := s.syncSnapshot(ctx); syncErr != nil {
		return created, syncErr
	}
	return created, nil
}

// CreateTx creates a Virtual Key inside caller-supplied tx without refreshing ConfigSnapshot
// (callers MUST refresh ConfigSnapshot or call SyncSnapshot after tx commits).
func (s *Service) CreateTx(ctx context.Context, tx *sql.Tx, params CreateParams) (*CreatedVirtualKey, error) {
	created, _, err := s.createTxWithEpoch(ctx, tx, params)
	return created, err
}

func (s *Service) createTxWithEpoch(ctx context.Context, tx *sql.Tx, params CreateParams) (*CreatedVirtualKey, int64, error) {
	if tx == nil {
		return nil, 0, fmt.Errorf("%w: tx is required", port.ErrInvalidInput)
	}
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.ProjectID) == "" ||
		strings.TrimSpace(params.EnvID) == "" || strings.TrimSpace(params.Name) == "" {
		return nil, 0, fmt.Errorf("%w: org_id, project_id, env_id, and name are required", port.ErrInvalidInput)
	}
	if params.RPMLimit != nil && *params.RPMLimit <= 0 {
		return nil, 0, fmt.Errorf("%w: rpm_limit must be > 0", port.ErrInvalidInput)
	}
	if params.TPMLimit != nil && *params.TPMLimit <= 0 {
		return nil, 0, fmt.Errorf("%w: tpm_limit must be > 0", port.ErrInvalidInput)
	}
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, params.OrgID); err != nil {
		return nil, 0, err
	}

	maxStreams := params.MaxConcurrentStreams
	if maxStreams <= 0 {
		maxStreams = defaultMaxStreams
	}
	planes, err := normalizeAllowedPlanes(params.AllowedPlanes)
	if err != nil {
		return nil, 0, err
	}
	models := params.AllowedModels
	if len(models) == 0 {
		models = []string{"*"}
	}
	routes := params.AllowedRoutes
	if len(routes) == 0 {
		routes = []string{"*"}
	}
	mcpTools := params.AllowedMCPTools
	if mcpTools == nil {
		mcpTools = []string{}
	}

	modelsJSON, err := json.Marshal(models)
	if err != nil {
		return nil, 0, err
	}
	routesJSON, err := json.Marshal(routes)
	if err != nil {
		return nil, 0, err
	}
	mcpJSON, err := json.Marshal(mcpTools)
	if err != nil {
		return nil, 0, err
	}
	cidrs, err := normalizeCIDRAllowlist(params.CIDRAllowlist)
	if err != nil {
		return nil, 0, err
	}
	tags, err := normalizeAttributionTags(params.AttributionTags)
	if err != nil {
		return nil, 0, err
	}
	cidrsJSON, err := json.Marshal(cidrs)
	if err != nil {
		return nil, 0, err
	}
	tagsJSON, err := json.Marshal(tags)
	if err != nil {
		return nil, 0, err
	}

	keyID, err := idgen.New(idgen.PrefixVirtualKey)
	if err != nil {
		return nil, 0, err
	}

	now := s.nowMs()
	if params.ExpiresAtMs != nil && *params.ExpiresAtMs <= now {
		return nil, 0, fmt.Errorf("%w: expires_at_ms must be in the future", port.ErrInvalidInput)
	}

	var envSlug string
	if scanErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT slug FROM environments
		WHERE org_id = ? AND project_id = ? AND id = ?`),
		params.OrgID, params.ProjectID, params.EnvID,
	).Scan(&envSlug); scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil, 0, port.ErrNotFound
		}
		return nil, 0, scanErr
	}

	rawSecret, prefix, lastFour, digest, err := generateVirtualKey(envSlug)
	if err != nil {
		return nil, 0, err
	}
	defer clear(digest[:])

	var ownerVal any
	var ownerCopy *string
	if params.OwnerPrincipalID != nil && strings.TrimSpace(*params.OwnerPrincipalID) != "" {
		v := strings.TrimSpace(*params.OwnerPrincipalID)
		var ownerOK int
		if ownerErr := tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
			SELECT 1 FROM principals WHERE id = ? AND org_id = ?`),
			v, params.OrgID,
		).Scan(&ownerOK); ownerErr != nil {
			if errors.Is(ownerErr, sql.ErrNoRows) {
				// Return uniform 404 resource_not_found on cross-org or missing principal IDs (AUTH-15).
				return nil, 0, port.ErrNotFound
			}
			return nil, 0, fmt.Errorf("vkey: verify owner_principal_id: %w", ownerErr)
		}
		ownerVal = v
		ownerCopy = &v
	}

	if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		INSERT INTO virtual_keys (
			id, org_id, project_id, env_id, owner_principal_id, active_key_recipient_principal_id, name,
			key_prefix, last_four, active_key_hash, previous_key_hash, grace_expires_at_ms,
			state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			cidr_allowlist_json, attribution_tags_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, 'CREATED_ACTIVE', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, 1, ?, ?)`),
		keyID, params.OrgID, params.ProjectID, params.EnvID, ownerVal, nullableActor(params.ActorID), strings.TrimSpace(params.Name),
		prefix, lastFour, digest[:], planes, string(modelsJSON), string(routesJSON), string(mcpJSON),
		string(cidrsJSON), string(tagsJSON),
		nullInt64Ptr(params.RPMLimit), nullInt64Ptr(params.TPMLimit), maxStreams, port.BoolVal(s.dialect, params.IsEphemeralPlayground),
		nullInt64Ptr(params.ExpiresAtMs), now, now,
	); err != nil {
		return nil, 0, err
	}

	epoch, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, params.OrgID, "virtual_key", keyID, port.MutationUpsert, false, now)
	if err != nil {
		return nil, 0, err
	}

	actor := strings.TrimSpace(params.ActorID)
	if actor == "" {
		actor = "system"
	}
	if _, aerr := s.emitAuditTx(ctx, tx, params.OrgID, "PRINCIPAL", actor, port.AuditEntryPointAdminAPI, "virtual_key.created", keyID, map[string]any{
		"env_id":         params.EnvID,
		"allowed_planes": planes,
	}, now); aerr != nil {
		return nil, 0, aerr
	}

	return &CreatedVirtualKey{
		Summary: VirtualKeySummary{
			ID:                    keyID,
			OrgID:                 params.OrgID,
			ProjectID:             params.ProjectID,
			EnvID:                 params.EnvID,
			OwnerPrincipalID:      ownerCopy,
			Name:                  strings.TrimSpace(params.Name),
			KeyPrefix:             prefix,
			LastFour:              lastFour,
			State:                 snapshot.KeyStateCreatedActive,
			AllowedPlanes:         planes,
			AllowedModels:         append([]string(nil), models...),
			AllowedRoutes:         append([]string(nil), routes...),
			AllowedMCPTools:       append([]string(nil), mcpTools...),
			CIDRAllowlist:         append([]string(nil), cidrs...),
			AttributionTags:       tags,
			RPMLimit:              cloneInt64Ptr(params.RPMLimit),
			TPMLimit:              cloneInt64Ptr(params.TPMLimit),
			MaxConcurrentStreams:  maxStreams,
			IsEphemeralPlayground: params.IsEphemeralPlayground,
			ExpiresAtMs:           cloneInt64Ptr(params.ExpiresAtMs),
			Version:               1,
			CreatedAtMs:           now,
			UpdatedAtMs:           now,
		},
		SecretKey: rawSecret,
	}, epoch, nil
}

// Get fetches read-safe Virtual Key metadata scoped strictly to orgID (AUTH-15).
func (s *Service) Get(ctx context.Context, orgID, keyID string) (*VirtualKeySummary, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(keyID) == "" {
		return nil, fmt.Errorf("%w: org_id and key_id required", port.ErrInvalidInput)
	}
	q := port.Rebind(s.dialect, `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			grace_expires_at_ms, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms, cidr_allowlist_json, attribution_tags_json
		FROM virtual_keys
		WHERE org_id = ? AND id = ?`)
	var summary *VirtualKeySummary
	var err error
	if s.dialect != port.DialectPostgres {
		summary, err = scanVirtualKeySummary(s.db.QueryRowContext(ctx, q, orgID, keyID))
	} else {
		var tx *sql.Tx
		tx, err = s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
			return nil, err
		}
		summary, err = scanVirtualKeySummary(tx.QueryRowContext(ctx, q, orgID, keyID))
	}
	if err != nil {
		return nil, err
	}
	// PG-002: elapsed keys project EXPIRED at read time (reaper persists later).
	return ProjectExpiredState(summary, s.nowMs()), nil
}

// Rotate transitions a key to ROTATING_DUAL_VALID (or replaces active hash immediately if graceSeconds == 0)
// keeping previous_key_hash valid until now + graceSeconds under optimistic locking (AC-2 / AUTH-05).
func (s *Service) Rotate(ctx context.Context, params RotateParams) (*CreatedVirtualKey, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.KeyID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: org_id, key_id, and expected_version >= 1 required", port.ErrInvalidInput)
	}
	if params.GraceSeconds < 0 || params.GraceSeconds > maxGraceSeconds {
		return nil, fmt.Errorf("%w: grace_seconds must be within [0, %d]", port.ErrInvalidInput, maxGraceSeconds)
	}

	now := s.nowMs()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, params.OrgID); err != nil {
		return nil, err
	}
	// Acquire the key row before reading its current recipient. Approval decisions
	// use the same row lock so a concurrent rotation and four-eyes check have a
	// single transaction order.
	locked, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `UPDATE virtual_keys SET id=id WHERE org_id=? AND id=?`), params.OrgID, params.KeyID)
	if err != nil {
		return nil, err
	}
	lockCount, err := locked.RowsAffected()
	if err != nil {
		return nil, err
	}
	if lockCount != 1 {
		return nil, port.ErrNotFound
	}

	var (
		envID        string
		curState     string
		curVer       int64
		curHash      []byte
		curRecipient sql.NullString
		curExpMs     sql.NullInt64
		envSlug      string
	)
	err = tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT vk.env_id, vk.state, vk.version, vk.active_key_hash, vk.expires_at_ms, e.slug, vk.active_key_recipient_principal_id
		FROM virtual_keys vk
		JOIN environments e ON e.org_id = vk.org_id AND e.id = vk.env_id
		WHERE vk.org_id = ? AND vk.id = ?`),
		params.OrgID, params.KeyID,
	).Scan(&envID, &curState, &curVer, &curHash, &curExpMs, &envSlug, &curRecipient)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, port.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if curVer != params.ExpectedVersion {
		return nil, port.ErrVersionConflict
	}
	if curExpMs.Valid && now >= curExpMs.Int64 {
		return nil, ErrInvalidStateTransition
	}
	switch curState {
	case snapshot.KeyStateCreatedActive, snapshot.KeyStateRotatingDualValid:
	default:
		return nil, fmt.Errorf("%w: cannot rotate key in state %s", ErrInvalidStateTransition, curState)
	}

	rawSecret, prefix, lastFour, newDigest, err := generateVirtualKey(envSlug)
	if err != nil {
		return nil, err
	}
	defer clear(newDigest[:])

	nextState := snapshot.KeyStateCreatedActive
	var prevHashVal any
	var graceVal any
	var previousRecipient any
	if params.GraceSeconds > 0 {
		nextState = snapshot.KeyStateRotatingDualValid
		prevHashVal = curHash
		previousRecipient = nullableActor(curRecipient.String)
		graceVal = now + params.GraceSeconds*1000
	}

	res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE virtual_keys
		SET key_prefix = ?, last_four = ?, active_key_hash = ?, previous_key_hash = ?,
		    active_key_recipient_principal_id = ?, previous_key_recipient_principal_id = ?,
		    grace_expires_at_ms = ?, state = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		prefix, lastFour, newDigest[:], prevHashVal, nullableActor(params.ActorID), previousRecipient, graceVal, nextState, now,
		params.OrgID, params.KeyID, params.ExpectedVersion,
	)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, port.ErrVersionConflict
	}

	committedEpoch, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, params.OrgID, "virtual_key", params.KeyID, port.MutationUpsert, false, now)
	if err != nil {
		return nil, err
	}

	summary, err := scanVirtualKeySummary(tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			grace_expires_at_ms, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms, cidr_allowlist_json, attribution_tags_json
		FROM virtual_keys
		WHERE org_id = ? AND id = ?`), params.OrgID, params.KeyID))
	if err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(params.ActorID)
	if actor == "" {
		actor = "system"
	}
	if _, aerr := s.emitAuditTx(ctx, tx, params.OrgID, "PRINCIPAL", actor, port.AuditEntryPointAdminAPI, "virtual_key.rotated", params.KeyID, map[string]any{
		"grace_seconds": params.GraceSeconds,
		"state":         nextState,
	}, now); aerr != nil {
		return nil, aerr
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publishChange(ctx, snapshot.ChangeEvent{
		ConfigEpoch:  committedEpoch,
		OrgID:        params.OrgID,
		EntityKind:   "virtual_key",
		EntityID:     params.KeyID,
		MutationType: port.MutationUpsert,
	})

	rotated := &CreatedVirtualKey{
		Summary:   *summary,
		SecretKey: rawSecret,
	}
	if syncErr := s.syncSnapshot(ctx); syncErr != nil {
		if s.snapshots != nil {
			if params.GraceSeconds == 0 {
				s.snapshots.FenceInvalidateKeyDigest(params.KeyID, now, committedEpoch)
			} else if curState == snapshot.KeyStateRotatingDualValid {
				s.snapshots.FenceExpirePreviousKeyGrace(params.KeyID, now, committedEpoch)
			}
		}
		return rotated, syncErr
	}

	return rotated, nil
}

// MarkQuotaPaused transitions an active or rotating key into QUOTA_PAUSED (SM-05).
func (s *Service) MarkQuotaPaused(ctx context.Context, orgID, keyID string, expectedVersion int64) (*VirtualKeySummary, error) {
	return s.transitionState(ctx, orgID, keyID, expectedVersion,
		[]string{snapshot.KeyStateCreatedActive, snapshot.KeyStateRotatingDualValid},
		snapshot.KeyStateQuotaPaused,
	)
}

// ResumeFromQuotaPaused transitions ONLY a still-QUOTA_PAUSED key back to active.
// Enforces SM-05 Non-Revival Invariant: REVOKED or EXPIRED keys can never auto-revive (AUTH-05).
func (s *Service) ResumeFromQuotaPaused(ctx context.Context, orgID, keyID string, expectedVersion int64) (*VirtualKeySummary, error) {
	return s.transitionState(ctx, orgID, keyID, expectedVersion,
		[]string{snapshot.KeyStateQuotaPaused},
		snapshot.KeyStateCreatedActive,
	)
}

// Suspend places a key in temporary investigation hold (SUSPENDED).
func (s *Service) Suspend(ctx context.Context, orgID, keyID string, expectedVersion int64) (*VirtualKeySummary, error) {
	return s.transitionState(ctx, orgID, keyID, expectedVersion,
		[]string{snapshot.KeyStateCreatedActive, snapshot.KeyStateRotatingDualValid, snapshot.KeyStateQuotaPaused},
		snapshot.KeyStateSuspended,
	)
}

// ReactivateFromSuspended returns a cleared SUSPENDED key to CREATED_ACTIVE.
func (s *Service) ReactivateFromSuspended(ctx context.Context, orgID, keyID string, expectedVersion int64) (*VirtualKeySummary, error) {
	return s.transitionState(ctx, orgID, keyID, expectedVersion,
		[]string{snapshot.KeyStateSuspended},
		snapshot.KeyStateCreatedActive,
	)
}

func (s *Service) transitionState(ctx context.Context, orgID, keyID string, expectedVersion int64, allowedFrom []string, nextState string) (*VirtualKeySummary, error) {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(keyID) == "" || expectedVersion < 1 {
		return nil, fmt.Errorf("%w: org_id, key_id, and expected_version >= 1 required", port.ErrInvalidInput)
	}
	now := s.nowMs()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
		return nil, err
	}

	var (
		curState string
		curVer   int64
		curExpMs sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT state, version, expires_at_ms FROM virtual_keys WHERE org_id = ? AND id = ?`),
		orgID, keyID,
	).Scan(&curState, &curVer, &curExpMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, port.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if curVer != expectedVersion {
		return nil, port.ErrVersionConflict
	}
	if curExpMs.Valid && now >= curExpMs.Int64 {
		return nil, fmt.Errorf("%w: key TTL has already expired", ErrInvalidStateTransition)
	}

	allowed := false
	for _, st := range allowedFrom {
		if curState == st {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, fmt.Errorf("%w: %s -> %s not permitted", ErrInvalidStateTransition, curState, nextState)
	}

	var res sql.Result
	if nextState == snapshot.KeyStateCreatedActive {
		res, err = tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE virtual_keys
			SET state = ?, previous_key_hash = NULL, grace_expires_at_ms = NULL, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND version = ?`),
			nextState, now, orgID, keyID, expectedVersion,
		)
	} else {
		res, err = tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE virtual_keys
			SET state = ?, version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND version = ?`),
			nextState, now, orgID, keyID, expectedVersion,
		)
	}
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, port.ErrVersionConflict
	}

	committedEpoch, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, orgID, "virtual_key", keyID, port.MutationUpsert, false, now)
	if err != nil {
		return nil, err
	}

	summary, err := scanVirtualKeySummary(tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			grace_expires_at_ms, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms, cidr_allowlist_json, attribution_tags_json
		FROM virtual_keys
		WHERE org_id = ? AND id = ?`), orgID, keyID))
	if err != nil {
		return nil, err
	}

	if _, aerr := s.emitAuditTx(ctx, tx, orgID, "SYSTEM", "vkey_lifecycle", port.AuditEntryPointAdminAPI, "virtual_key.state_transition", keyID, map[string]any{
		"from": curState,
		"to":   nextState,
	}, now); aerr != nil {
		return nil, aerr
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publishChange(ctx, snapshot.ChangeEvent{
		ConfigEpoch:  committedEpoch,
		OrgID:        orgID,
		EntityKind:   "virtual_key",
		EntityID:     keyID,
		MutationType: port.MutationUpsert,
	})

	if syncErr := s.syncSnapshot(ctx); syncErr != nil {
		if (nextState == snapshot.KeyStateSuspended || nextState == snapshot.KeyStateQuotaPaused) && s.snapshots != nil {
			s.snapshots.FenceKeyRestrictiveState(keyID, nextState, now, committedEpoch)
		}
		return summary, syncErr
	}
	return summary, nil
}

// Update mutates metadata fields (name, limits, allowlists) under optimistic locking,
// records config_changelog + immutable audit, and refreshes ConfigSnapshot immediately.
func (s *Service) Update(ctx context.Context, params UpdateParams) (*VirtualKeySummary, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.KeyID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: org_id, key_id, and expected_version >= 1 required", port.ErrInvalidInput)
	}
	if params.Name != nil && strings.TrimSpace(*params.Name) == "" {
		return nil, fmt.Errorf("%w: name cannot be blank", port.ErrInvalidInput)
	}
	if params.RPMLimit != nil && *params.RPMLimit <= 0 {
		return nil, fmt.Errorf("%w: rpm_limit must be > 0", port.ErrInvalidInput)
	}
	if params.TPMLimit != nil && *params.TPMLimit <= 0 {
		return nil, fmt.Errorf("%w: tpm_limit must be > 0", port.ErrInvalidInput)
	}
	if params.MaxConcurrentStreams != nil && *params.MaxConcurrentStreams <= 0 {
		return nil, fmt.Errorf("%w: max_concurrent_streams must be > 0", port.ErrInvalidInput)
	}

	now := s.nowMs()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, params.OrgID); err != nil {
		return nil, err
	}

	cur, err := scanVirtualKeySummary(tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			grace_expires_at_ms, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms, cidr_allowlist_json, attribution_tags_json
		FROM virtual_keys
		WHERE org_id = ? AND id = ?`), params.OrgID, params.KeyID))
	if err != nil {
		return nil, err
	}
	if cur.Version != params.ExpectedVersion {
		return nil, port.ErrVersionConflict
	}
	switch cur.State {
	case snapshot.KeyStateRevoked, snapshot.KeyStateExpired, snapshot.KeyStatePurgedMetadataRetained:
		return nil, fmt.Errorf("%w: cannot update key in state %s", ErrInvalidStateTransition, cur.State)
	}

	nextName := cur.Name
	if params.Name != nil {
		nextName = strings.TrimSpace(*params.Name)
	}
	nextRPM := cur.RPMLimit
	if params.ClearRPMLimit {
		nextRPM = nil
	} else if params.RPMLimit != nil {
		nextRPM = cloneInt64Ptr(params.RPMLimit)
	}
	nextTPM := cur.TPMLimit
	if params.ClearTPMLimit {
		nextTPM = nil
	} else if params.TPMLimit != nil {
		nextTPM = cloneInt64Ptr(params.TPMLimit)
	}
	nextStreams := cur.MaxConcurrentStreams
	if params.MaxConcurrentStreams != nil {
		nextStreams = *params.MaxConcurrentStreams
	}
	nextPlanes := cur.AllowedPlanes
	if params.HasAllowedPlanes {
		if strings.TrimSpace(params.AllowedPlanes) == "" {
			return nil, ErrAllowedPlanesRequired
		}
		normPlanes, perr := normalizeAllowedPlanes(params.AllowedPlanes)
		if perr != nil {
			return nil, perr
		}
		nextPlanes = normPlanes
	}
	nextModels := cur.AllowedModels
	if params.HasAllowedModels {
		if len(params.AllowedModels) == 0 {
			nextModels = []string{}
		} else {
			nextModels = append([]string(nil), params.AllowedModels...)
		}
	}
	nextRoutes := cur.AllowedRoutes
	if params.HasAllowedRoutes {
		if len(params.AllowedRoutes) == 0 {
			nextRoutes = []string{}
		} else {
			nextRoutes = append([]string(nil), params.AllowedRoutes...)
		}
	}
	nextMCP := cur.AllowedMCPTools
	if params.HasAllowedMCPTools {
		if len(params.AllowedMCPTools) == 0 {
			nextMCP = []string{}
		} else {
			nextMCP = append([]string(nil), params.AllowedMCPTools...)
		}
	}
	nextCIDRs := cur.CIDRAllowlist
	if params.HasCIDRAllowlist {
		normCIDRs, cerr := normalizeCIDRAllowlist(params.CIDRAllowlist)
		if cerr != nil {
			return nil, cerr
		}
		nextCIDRs = normCIDRs
	}
	nextTags := cur.AttributionTags
	if params.HasAttributionTags {
		normTags, terr := normalizeAttributionTags(params.AttributionTags)
		if terr != nil {
			return nil, terr
		}
		nextTags = normTags
	}
	modelsJSON, err := json.Marshal(nextModels)
	if err != nil {
		return nil, err
	}
	routesJSON, err := json.Marshal(nextRoutes)
	if err != nil {
		return nil, err
	}
	mcpJSON, err := json.Marshal(nextMCP)
	if err != nil {
		return nil, err
	}
	cidrsJSON, err := json.Marshal(nextCIDRs)
	if err != nil {
		return nil, err
	}
	tagsJSON, err := json.Marshal(nextTags)
	if err != nil {
		return nil, err
	}

	res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE virtual_keys
		SET name = ?, rpm_limit = ?, tpm_limit = ?, max_concurrent_streams = ?,
		    allowed_planes = ?, allowed_models_json = ?, allowed_routes_json = ?, allowed_mcp_tools_json = ?,
		    cidr_allowlist_json = ?, attribution_tags_json = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		nextName, nullInt64Ptr(nextRPM), nullInt64Ptr(nextTPM), nextStreams,
		nextPlanes, string(modelsJSON), string(routesJSON), string(mcpJSON),
		string(cidrsJSON), string(tagsJSON), now,
		params.OrgID, params.KeyID, params.ExpectedVersion,
	)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, port.ErrVersionConflict
	}

	committedEpoch, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, params.OrgID, "virtual_key", params.KeyID, port.MutationUpsert, false, now)
	if err != nil {
		return nil, err
	}

	summary, err := scanVirtualKeySummary(tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			grace_expires_at_ms, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms, cidr_allowlist_json, attribution_tags_json
		FROM virtual_keys
		WHERE org_id = ? AND id = ?`), params.OrgID, params.KeyID))
	if err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(params.ActorID)
	if actor == "" {
		actor = "system"
	}
	if _, aerr := s.emitAuditTx(ctx, tx, params.OrgID, "PRINCIPAL", actor, port.AuditEntryPointAdminAPI, "virtual_key.updated", params.KeyID, map[string]any{
		"name":                   nextName,
		"max_concurrent_streams": nextStreams,
		"allowed_planes":         nextPlanes,
		"allowed_routes":         nextRoutes,
	}, now); aerr != nil {
		return nil, aerr
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.publishChange(ctx, snapshot.ChangeEvent{
		ConfigEpoch:  committedEpoch,
		OrgID:        params.OrgID,
		EntityKind:   "virtual_key",
		EntityID:     params.KeyID,
		MutationType: port.MutationUpsert,
	})
	if syncErr := s.syncSnapshot(ctx); syncErr != nil {
		return summary, syncErr
	}
	return summary, nil
}

// Revoke permanently revokes a Virtual Key from any non-terminal state (including QUOTA_PAUSED).
// Under RevokeModeEmergency, it immediately aborts all active SSE streams bound to this key (AC-3 / AUTH-06).
func (s *Service) Revoke(ctx context.Context, params RevokeParams) (*VirtualKeySummary, error) {
	receipt, err := s.RevokeWithReceipt(ctx, params)
	if receipt == nil {
		return nil, err
	}
	return receipt.Summary, err
}

// RevokeWithReceipt revokes a Virtual Key and reports the count of active streams severed immediately.
func (s *Service) RevokeWithReceipt(ctx context.Context, params RevokeParams) (*RevokeReceipt, error) {
	if strings.TrimSpace(params.OrgID) == "" || strings.TrimSpace(params.KeyID) == "" || params.ExpectedVersion < 1 {
		return nil, fmt.Errorf("%w: org_id, key_id, and expected_version >= 1 required", port.ErrInvalidInput)
	}
	mode := params.Mode
	if mode == "" {
		mode = RevokeModeStandard
	}
	if mode != RevokeModeStandard && mode != RevokeModeEmergency {
		return nil, fmt.Errorf("%w: invalid revocation_mode %q", port.ErrInvalidInput, mode)
	}
	emergency := mode == RevokeModeEmergency
	now := s.nowMs()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, s.dialect, params.OrgID); err != nil {
		return nil, err
	}

	var (
		curState string
		curVer   int64
	)
	err = tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT state, version FROM virtual_keys WHERE org_id = ? AND id = ?`),
		params.OrgID, params.KeyID,
	).Scan(&curState, &curVer)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, port.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if curVer != params.ExpectedVersion {
		return nil, port.ErrVersionConflict
	}

	switch curState {
	case snapshot.KeyStateCreatedActive, snapshot.KeyStateRotatingDualValid, snapshot.KeyStateQuotaPaused, snapshot.KeyStateSuspended:
	case snapshot.KeyStateRevoked, snapshot.KeyStatePurgedMetadataRetained:
		return nil, ErrAlreadyRevoked
	default:
		return nil, fmt.Errorf("%w: cannot revoke key in state %s", ErrInvalidStateTransition, curState)
	}

	res, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
		UPDATE virtual_keys
		SET state = ?, previous_key_hash = NULL, grace_expires_at_ms = NULL,
		    revoked_at_ms = ?, revocation_mode = ?, version = version + 1, updated_at_ms = ?
		WHERE org_id = ? AND id = ? AND version = ?`),
		snapshot.KeyStateRevoked, now, mode, now, params.OrgID, params.KeyID, params.ExpectedVersion,
	)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, port.ErrVersionConflict
	}

	committedEpoch, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, params.OrgID, "virtual_key", params.KeyID, port.MutationRevoke, emergency, now)
	if err != nil {
		return nil, err
	}

	summary, err := scanVirtualKeySummary(tx.QueryRowContext(ctx, port.Rebind(s.dialect, `
		SELECT
			id, org_id, project_id, env_id, owner_principal_id, name,
			key_prefix, last_four, state, allowed_planes, allowed_models_json, allowed_routes_json, allowed_mcp_tools_json,
			rpm_limit, tpm_limit, max_concurrent_streams, is_ephemeral_playground,
			grace_expires_at_ms, expires_at_ms, revoked_at_ms, revocation_mode, version, created_at_ms, updated_at_ms, cidr_allowlist_json, attribution_tags_json
		FROM virtual_keys
		WHERE org_id = ? AND id = ?`), params.OrgID, params.KeyID))
	if err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(params.ActorID)
	if actor == "" {
		actor = "system"
	}
	meta := map[string]any{
		"mode": mode,
	}
	if reason := strings.TrimSpace(params.Reason); reason != "" {
		meta["reason"] = reason
	}
	if _, aerr := s.emitAuditTx(ctx, tx, params.OrgID, "PRINCIPAL", actor, port.AuditEntryPointAdminAPI, "virtual_key.revoked", params.KeyID, meta, now); aerr != nil {
		return nil, aerr
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	s.publishChange(ctx, snapshot.ChangeEvent{
		ConfigEpoch:  committedEpoch,
		OrgID:        params.OrgID,
		EntityKind:   "virtual_key",
		EntityID:     params.KeyID,
		MutationType: port.MutationRevoke,
		Emergency:    emergency,
	})

	severed := 0
	if emergency && s.snapshots != nil && s.snapshots.Streams() != nil {
		severed = s.snapshots.Streams().AbortKey(params.KeyID)
	}
	syncErr := s.syncSnapshot(ctx)
	if syncErr != nil && s.snapshots != nil {
		// Fail closed in local RAM immediately and preserve active stream cancellation
		// without falsely claiming Refresh succeeded.
		s.snapshots.FenceKeyRevocation(params.KeyID, mode, now, committedEpoch)
		if s.snapshots.Streams() != nil {
			severed += s.snapshots.Streams().AbortKey(params.KeyID)
		}
	}
	receipt := &RevokeReceipt{
		Summary:             summary,
		SeveredStreamsCount: severed,
	}

	// FEAT-067 / LC-04: external TombstoneWitness CREDENTIAL_REVOKED mirror.
	// The revocation already committed; a witness failure is surfaced (the
	// key stays revoked) so callers can retry the mirror append idempotently.
	witnessErr := s.recordVirtualKeyRevoked(ctx, params.OrgID, params.KeyID, summary.KeyPrefix, now)
	if witnessErr != nil {
		witnessErr = fmt.Errorf("%w: %w", ErrWitnessRecordFailed, witnessErr)
	}

	if syncErr != nil {
		var pendingAuditErr error
		if audID, idErr := idgen.New(idgen.PrefixAudit); idErr != nil {
			pendingAuditErr = idErr
		} else {
			pendingAuditErr = s.auditSink.Append(context.WithoutCancel(ctx), port.AuditEvent{
				ID:           audID,
				CreatedAtMs:  now,
				OrgID:        &params.OrgID,
				ActorKind:    "PRINCIPAL",
				ActorID:      actor,
				EntryPoint:   port.AuditEntryPointAdminAPI,
				EventType:    "virtual_key.snapshot_sync_pending",
				TargetType:   "virtual_key",
				TargetID:     params.KeyID,
				MetadataJSON: fmt.Sprintf(`{"mode":%q,"snapshot_sync_pending":true}`, mode),
			})
		}
		return receipt, errors.Join(syncErr, pendingAuditErr, witnessErr)
	}
	return receipt, witnessErr
}

// FinalizeExpiredRotations clears elapsed previous_key_hash grace windows cleanly back to CREATED_ACTIVE.
func (s *Service) FinalizeExpiredRotations(ctx context.Context) (int, error) {
	return s.finalizeExpiredRotations(ctx, "")
}

// FinalizeExpiredRotationsForOrg deterministically finalizes elapsed grace windows
// scoped to a single organization (safe and fast on read/mutation paths under PG RLS).
func (s *Service) FinalizeExpiredRotationsForOrg(ctx context.Context, orgID string) (int, error) {
	if s == nil || s.db == nil || strings.TrimSpace(orgID) == "" {
		return 0, nil
	}
	return s.finalizeExpiredRotations(ctx, strings.TrimSpace(orgID))
}

func (s *Service) finalizeExpiredRotations(ctx context.Context, targetOrgID string) (int, error) {
	now := s.nowMs()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	type keyRef struct{ orgID, id string }
	var due []keyRef
	if targetOrgID != "" {
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, targetOrgID); err != nil {
			return 0, err
		}
		rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
			SELECT id FROM virtual_keys
			WHERE org_id = ? AND state = 'ROTATING_DUAL_VALID' AND grace_expires_at_ms IS NOT NULL AND grace_expires_at_ms <= ?`),
			targetOrgID, now)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var keyID string
			if scanErr := rows.Scan(&keyID); scanErr != nil {
				_ = rows.Close()
				return 0, fmt.Errorf("vkey: scan expired rotation: %w", scanErr)
			}
			due = append(due, keyRef{orgID: targetOrgID, id: keyID})
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("vkey: iterate expired rotations: %w", err)
		}
		if err := rows.Close(); err != nil {
			return 0, fmt.Errorf("vkey: close expired rotations cursor: %w", err)
		}
	} else if s.dialect == port.DialectPostgres {
		orgIDs, err := port.ListOrgIDsTx(ctx, tx, s.dialect)
		if err != nil {
			return 0, fmt.Errorf("vkey: list org ids: %w", err)
		}
		for _, orgID := range orgIDs {
			if err := port.SetOrgRLSTx(ctx, tx, s.dialect, orgID); err != nil {
				return 0, err
			}
			rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
				SELECT id FROM virtual_keys
				WHERE org_id = ? AND state = 'ROTATING_DUAL_VALID' AND grace_expires_at_ms IS NOT NULL AND grace_expires_at_ms <= ?`),
				orgID, now)
			if err != nil {
				return 0, err
			}
			for rows.Next() {
				var keyID string
				if scanErr := rows.Scan(&keyID); scanErr != nil {
					_ = rows.Close()
					return 0, fmt.Errorf("vkey: scan expired rotation: %w", scanErr)
				}
				due = append(due, keyRef{orgID: orgID, id: keyID})
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return 0, fmt.Errorf("vkey: iterate expired rotations: %w", err)
			}
			if err := rows.Close(); err != nil {
				return 0, fmt.Errorf("vkey: close expired rotations cursor: %w", err)
			}
		}
	} else {
		rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
			SELECT org_id, id FROM virtual_keys
			WHERE state = 'ROTATING_DUAL_VALID' AND grace_expires_at_ms IS NOT NULL AND grace_expires_at_ms <= ?`), now)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var r keyRef
			if scanErr := rows.Scan(&r.orgID, &r.id); scanErr != nil {
				_ = rows.Close()
				return 0, fmt.Errorf("vkey: scan expired rotation: %w", scanErr)
			}
			due = append(due, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("vkey: iterate expired rotations: %w", err)
		}
		if err := rows.Close(); err != nil {
			return 0, fmt.Errorf("vkey: close expired rotations cursor: %w", err)
		}
	}
	if len(due) == 0 {
		return 0, nil
	}

	type finalizedEvent struct {
		ref   keyRef
		epoch int64
	}
	var (
		committedEpoch int64
		finalized      []keyRef
		events         []finalizedEvent
	)
	for _, r := range due {
		if err := port.SetOrgRLSTx(ctx, tx, s.dialect, r.orgID); err != nil {
			return 0, err
		}
		updRes, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
			UPDATE virtual_keys
			SET state = 'CREATED_ACTIVE', previous_key_hash = NULL, grace_expires_at_ms = NULL,
			    version = version + 1, updated_at_ms = ?
			WHERE org_id = ? AND id = ? AND state = 'ROTATING_DUAL_VALID' AND grace_expires_at_ms IS NOT NULL AND grace_expires_at_ms <= ?`),
			now, r.orgID, r.id, now,
		)
		if err != nil {
			return 0, fmt.Errorf("vkey: finalize expired rotation %s: %w", r.id, err)
		}
		affected, err := updRes.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("vkey: rows affected finalizing %s: %w", r.id, err)
		}
		if affected == 0 {
			continue
		}
		epoch, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, r.orgID, "virtual_key", r.id, port.MutationUpsert, false, now)
		if err != nil {
			return 0, err
		}
		committedEpoch = epoch
		if _, aerr := s.emitAuditTx(ctx, tx, r.orgID, "SYSTEM", "system_reaper", port.AuditEntryPointSystemReaper, "virtual_key.rotation_finalized", r.id, map[string]any{
			"reason": "grace_period_expired",
		}, now); aerr != nil {
			return 0, aerr
		}
		finalized = append(finalized, r)
		events = append(events, finalizedEvent{ref: r, epoch: epoch})
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if len(finalized) == 0 {
		return 0, nil
	}
	for _, ev := range events {
		s.publishChange(ctx, snapshot.ChangeEvent{
			ConfigEpoch:  ev.epoch,
			OrgID:        ev.ref.orgID,
			EntityKind:   "virtual_key",
			EntityID:     ev.ref.id,
			MutationType: port.MutationUpsert,
		})
	}
	if syncErr := s.syncSnapshot(ctx); syncErr != nil {
		if s.snapshots != nil {
			for _, r := range finalized {
				s.snapshots.FenceExpirePreviousKeyGrace(r.id, now, committedEpoch)
			}
		}
		return len(finalized), syncErr
	}
	return len(finalized), nil
}

func (s *Service) publishChange(ctx context.Context, ev snapshot.ChangeEvent) {
	if s != nil && s.onChange != nil {
		s.onChange(ctx, ev)
	}
}

func (s *Service) syncSnapshot(ctx context.Context) error {
	if s.snapshots == nil {
		return nil
	}
	s.snapshots.Notify()
	if err := s.snapshots.Refresh(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrSnapshotSyncFailed, err)
	}
	return nil
}

func (s *Service) emitAuditTx(
	ctx context.Context,
	tx *sql.Tx,
	orgID, actorKind, actorID, entryPoint, eventType, targetID string,
	meta map[string]any,
	now int64,
) (bool, error) {
	if s.auditSink == nil {
		return false, fmt.Errorf("%w: non-nil port.TxAuditSink is required", port.ErrInvalidInput)
	}
	audID, err := idgen.New(idgen.PrefixAudit)
	if err != nil {
		return true, err
	}
	if meta == nil {
		meta = map[string]any{}
	}
	rawMeta, merr := json.Marshal(meta)
	if merr != nil {
		return true, merr
	}
	if strings.TrimSpace(actorKind) == "" {
		actorKind = "PRINCIPAL"
	}
	if strings.TrimSpace(actorID) == "" {
		actorID = "system"
	}
	if strings.TrimSpace(entryPoint) == "" {
		entryPoint = port.AuditEntryPointAdminAPI
	}
	return true, s.auditSink.AppendTx(ctx, tx, port.AuditEvent{
		ID:           audID,
		CreatedAtMs:  now,
		OrgID:        &orgID,
		ActorKind:    actorKind,
		ActorID:      actorID,
		EntryPoint:   entryPoint,
		EventType:    eventType,
		TargetType:   "virtual_key",
		TargetID:     targetID,
		MetadataJSON: string(rawMeta),
	})
}

func generateVirtualKey(envSlug string) (rawSecret, keyPrefix, lastFour string, digest [32]byte, err error) {
	cleanSlug := sanitizeEnvSlug(envSlug)
	body, err := randomBase62(randomKeyBodyLen)
	if err != nil {
		return "", "", "", [32]byte{}, err
	}
	keyPrefix = "vk_tp_" + cleanSlug + "_"
	rawSecret = keyPrefix + body
	lastFour = rawSecret[len(rawSecret)-4:]
	digest = sha256.Sum256([]byte(rawSecret))
	return rawSecret, keyPrefix, lastFour, digest, nil
}

func sanitizeEnvSlug(slug string) string {
	lower := strings.ToLower(strings.TrimSpace(slug))
	var b strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == '-' || r == '_' {
			b.WriteByte('-')
		}
		if b.Len() >= 16 { // Ensures "vk_tp_" + <=16 + "_" <= 23 <= VARCHAR(24)
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "env"
	}
	return out
}

func randomBase62(length int) (string, error) {
	out := make([]byte, length)
	buf := make([]byte, length*2)
	written := 0
	for written < length {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("vkey: rand read: %w", err)
		}
		for _, b := range buf {
			if b < 248 { // 248 = 4 * 62 => zero modulo bias
				out[written] = base62Alphabet[int(b)%len(base62Alphabet)]
				written++
				if written == length {
					break
				}
			}
		}
	}
	clear(buf)
	secret := string(out)
	clear(out)
	return secret, nil
}

func scanVirtualKeySummary(row interface{ Scan(...any) error }) (*VirtualKeySummary, error) {
	var (
		s                               VirtualKeySummary
		ownerID, revMode                sql.NullString
		rpmLim, tpmLim, graceMs, expMs  sql.NullInt64
		revMs                           sql.NullInt64
		ephBool                         port.FlexBool
		modelsJSON, routesJSON, mcpJSON string
	)
	var cidrsJSON, tagsJSON string
	err := row.Scan(
		&s.ID, &s.OrgID, &s.ProjectID, &s.EnvID, &ownerID, &s.Name,
		&s.KeyPrefix, &s.LastFour, &s.State, &s.AllowedPlanes, &modelsJSON, &routesJSON, &mcpJSON,
		&rpmLim, &tpmLim, &s.MaxConcurrentStreams, &ephBool,
		&graceMs, &expMs, &revMs, &revMode, &s.Version, &s.CreatedAtMs, &s.UpdatedAtMs,
		&cidrsJSON, &tagsJSON,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, port.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if ownerID.Valid {
		v := ownerID.String
		s.OwnerPrincipalID = &v
	}
	if revMode.Valid {
		v := revMode.String
		s.RevocationMode = &v
	}
	if rpmLim.Valid {
		n := rpmLim.Int64
		s.RPMLimit = &n
	}
	if tpmLim.Valid {
		n := tpmLim.Int64
		s.TPMLimit = &n
	}
	if graceMs.Valid {
		n := graceMs.Int64
		s.GraceExpiresAtMs = &n
	}
	if expMs.Valid {
		n := expMs.Int64
		s.ExpiresAtMs = &n
	}
	if revMs.Valid {
		n := revMs.Int64
		s.RevokedAtMs = &n
	}
	s.IsEphemeralPlayground = bool(ephBool)
	_ = json.Unmarshal([]byte(modelsJSON), &s.AllowedModels)
	_ = json.Unmarshal([]byte(routesJSON), &s.AllowedRoutes)
	_ = json.Unmarshal([]byte(mcpJSON), &s.AllowedMCPTools)
	s.CIDRAllowlist = []string{}
	if err := json.Unmarshal([]byte(cidrsJSON), &s.CIDRAllowlist); err != nil || s.CIDRAllowlist == nil {
		s.CIDRAllowlist = []string{}
	}
	s.AttributionTags = map[string]string{}
	if err := json.Unmarshal([]byte(tagsJSON), &s.AttributionTags); err != nil || s.AttributionTags == nil {
		s.AttributionTags = map[string]string{}
	}
	return &s, nil
}

func nullInt64Ptr(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullableActor(id string) any {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	return strings.TrimSpace(id)
}

func normalizeAllowedPlanes(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		// FEAT-067 / PG-012: zero preselected planes; explicit selection required.
		return "", ErrAllowedPlanesRequired
	}
	parts := strings.Split(trimmed, ",")
	seen := make(map[string]bool, len(parts))
	normalized := make([]string, 0, len(parts))
	for _, p := range parts {
		token := strings.ToUpper(strings.TrimSpace(p))
		switch token {
		case "PROVIDER", "MCP", "A2A":
		default:
			return "", fmt.Errorf("%w: invalid allowed_planes token %q", port.ErrInvalidInput, p)
		}
		if seen[token] {
			continue
		}
		seen[token] = true
		normalized = append(normalized, token)
	}
	if len(normalized) == 0 {
		return "", fmt.Errorf("%w: allowed_planes cannot be empty", port.ErrInvalidInput)
	}
	return strings.Join(normalized, ","), nil
}

// normalizeCIDRAllowlist validates and canonicalizes CIDR entries (FEAT-067).
func normalizeCIDRAllowlist(cidrs []string) ([]string, error) {
	out := make([]string, 0, len(cidrs))
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		_, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid CIDR %q", port.ErrInvalidInput, c)
		}
		out = append(out, ipnet.String())
	}
	return out, nil
}

// IPAllowedByCIDRs reports whether clientIP is inside the allowlist
// (empty allowlist = unrestricted). Exported for data-plane enforcement.
func IPAllowedByCIDRs(clientIP string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return false
	}
	for _, c := range cidrs {
		_, ipnet, err := net.ParseCIDR(c)
		if err != nil {
			continue
		}
		if ipnet.Contains(ip) {
			return true
		}
		if ip4 := ip.To4(); ip4 != nil && ipnet.Contains(ip4) {
			return true
		}
	}
	return false
}

const (
	maxAttributionTags      = 32
	maxAttributionTagKeyLen = 64
	maxAttributionTagValLen = 128
)

// normalizeAttributionTags trims and bounds attribution tag pairs (FEAT-067).
func normalizeAttributionTags(tags map[string]string) (map[string]string, error) {
	if tags == nil {
		return map[string]string{}, nil
	}
	if len(tags) > maxAttributionTags {
		return nil, fmt.Errorf("%w: attribution_tags exceeds %d entries", port.ErrInvalidInput, maxAttributionTags)
	}
	out := make(map[string]string, len(tags))
	for k, v := range tags {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || len(k) > maxAttributionTagKeyLen {
			return nil, fmt.Errorf("%w: attribution tag key length must be 1..%d", port.ErrInvalidInput, maxAttributionTagKeyLen)
		}
		if len(v) > maxAttributionTagValLen {
			return nil, fmt.Errorf("%w: attribution tag value exceeds %d chars", port.ErrInvalidInput, maxAttributionTagValLen)
		}
		out[k] = v
	}
	return out, nil
}

// ProjectExpiredState applies the PG-002 read-time EXPIRED projection:
// an elapsed expires_at_ms projects EXPIRED immediately, ahead of the reaper.
func ProjectExpiredState(summary *VirtualKeySummary, now int64) *VirtualKeySummary {
	if summary == nil || summary.ExpiresAtMs == nil || *summary.ExpiresAtMs > now {
		return summary
	}
	switch summary.State {
	case snapshot.KeyStateCreatedActive, snapshot.KeyStateRotatingDualValid, snapshot.KeyStateQuotaPaused, snapshot.KeyStateSuspended:
		clone := *summary
		clone.State = snapshot.KeyStateExpired
		return &clone
	}
	return summary
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// recordVirtualKeyRevoked appends a signed CREDENTIAL_REVOKED tombstone
// entry when witness journal+signer are configured (LC-04 mirror; DB-side
// definer staging is owned by FEAT-074).
func (s *Service) recordVirtualKeyRevoked(ctx context.Context, orgID, keyID, keyPrefix string, now int64) error {
	if s.witnessJournal == nil || s.witnessSigner == nil || len(s.witnessSigner.PrivateKey) == 0 {
		return nil
	}
	entries, err := s.witnessJournal.Entries(ctx)
	if err != nil {
		return fmt.Errorf("vkey: read witness journal: %w", err)
	}
	var seq int64 = 1
	prev := tombstone.GenesisPrevSHA256
	if len(entries) > 0 {
		head := entries[len(entries)-1]
		seq = head.Seq + 1
		prev = head.EntrySHA256
	}
	entry := tombstone.Entry{
		Seq: seq, Kind: tombstone.KindCredentialRevoked,
		InstanceID: "tanpopo-control-plane", OccurredAtMs: now,
		Payload: map[string]any{
			"credential_kind": "VIRTUAL_KEY",
			"credential_id":   keyID,
			"org_id":          orgID,
			"key_prefix":      keyPrefix,
		},
		SignerKeyID: s.witnessSigner.KeyID, PrevEntrySHA256: prev,
	}
	signingBytes, err := tombstone.SigningBytes(entry)
	if err != nil {
		return fmt.Errorf("vkey: witness signing bytes: %w", err)
	}
	entry.SignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(s.witnessSigner.PrivateKey, signingBytes))
	hash, err := tombstone.ComputeEntrySHA256(entry)
	if err != nil {
		return fmt.Errorf("vkey: witness entry hash: %w", err)
	}
	entry.EntrySHA256 = hash
	if err := s.witnessJournal.Append(ctx, entry); err != nil {
		return fmt.Errorf("vkey: append witness entry: %w", err)
	}
	return nil
}

// ReapExpiredKeys persists EXPIRED for due keys (PG-002 O(k_expired) reaper):
// read-time projection handles immediacy; this converges stored state.
// Org-scoped when orgID is non-empty (safe under PG RLS on hot paths).
func (s *Service) ReapExpiredKeys(ctx context.Context, orgID string) (int, error) {
	now := s.nowMs()
	reapOrg := func(tx *sql.Tx, oid string) ([]string, error) {
		if s.dialect == port.DialectPostgres {
			if err := port.SetOrgRLSTx(ctx, tx, s.dialect, oid); err != nil {
				return nil, err
			}
		}
		rows, err := tx.QueryContext(ctx, port.Rebind(s.dialect, `
			SELECT id FROM virtual_keys
			WHERE org_id = ? AND expires_at_ms IS NOT NULL AND expires_at_ms <= ?
			  AND state IN ('CREATED_ACTIVE','ROTATING_DUAL_VALID','QUOTA_PAUSED','SUSPENDED')
			ORDER BY expires_at_ms ASC, id ASC LIMIT 1000`), oid, now)
		if err != nil {
			return nil, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, port.Rebind(s.dialect, `
				UPDATE virtual_keys SET state = 'EXPIRED', version = version + 1, updated_at_ms = ?
				WHERE org_id = ? AND id = ? AND expires_at_ms <= ?`), now, oid, id, now); err != nil {
				return nil, fmt.Errorf("vkey: mark key expired: %w", err)
			}
			if _, err := port.AppendConfigChangelogTx(ctx, tx, s.dialect, oid, "virtual_key", id, port.MutationUpsert, false, now); err != nil {
				return nil, err
			}
		}
		return ids, nil
	}

	total := 0
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if strings.TrimSpace(orgID) != "" {
		ids, err := reapOrg(tx, strings.TrimSpace(orgID))
		if err != nil {
			return 0, err
		}
		total = len(ids)
	} else if s.dialect == port.DialectPostgres {
		orgIDs, err := port.ListOrgIDsTx(ctx, tx, s.dialect)
		if err != nil {
			return 0, fmt.Errorf("vkey: list org ids for expiry reaper: %w", err)
		}
		for _, oid := range orgIDs {
			ids, err := reapOrg(tx, oid)
			if err != nil {
				return 0, err
			}
			total += len(ids)
		}
	} else {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT org_id FROM virtual_keys WHERE expires_at_ms IS NOT NULL AND expires_at_ms <= ?`, now)
		if err != nil {
			return 0, err
		}
		var oids []string
		for rows.Next() {
			var oid string
			if err := rows.Scan(&oid); err != nil {
				_ = rows.Close()
				return 0, err
			}
			oids = append(oids, oid)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, err
		}
		_ = rows.Close()
		for _, oid := range oids {
			ids, err := reapOrg(tx, oid)
			if err != nil {
				return 0, err
			}
			total += len(ids)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if total > 0 {
		if err := s.syncSnapshot(ctx); err != nil {
			return total, err
		}
	}
	return total, nil
}

// AuthorizeKeyCIDR reports whether a due key summary may serve clientIP
// under its CIDR allowlist (empty allowlist = unrestricted). Data-plane
// enforcement composes this with snapshot lookup at the ingress choke point.
func AuthorizeKeyCIDR(clientIP string, cidrs []string) bool {
	return IPAllowedByCIDRs(clientIP, cidrs)
}
