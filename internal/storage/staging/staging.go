// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package staging implements the in-boundary encrypted StagingStore for
// /v1/files and /v1/batches inputs (TP-IMP-0081, FEAT-126, DOM-21,
// ADR-CAND-25, LC-07).
//
// Every staged plaintext byte is sealed into <=64 KiB AES-256-GCM frames
// under a fresh per-file FileDEK (wrapped under the tenant Project DEK
// through the injected DEKWrapper port; this storage-tier package never
// imports the security tier). Chunk AAD binds
// (org_id, project_id, file_id, chunk_index, is_final) so frame swap,
// replay, cross-file splice, and silent tail truncation all fail closed.
// Inspection (DLP) happens in the ingress/files package before READY;
// this package only seals, stores, and crypto-shreds.
package staging

import (
	"context"
	"errors"
	"path"
	"regexp"
	"strings"
)

// Scope is the tenant isolation unit for every staged file.
type Scope struct {
	OrgID     string
	ProjectID string
}

// Purpose values (tenant_staged_files.purpose CHECK, SQLite 0032 /
// PostgreSQL 0012).
type Purpose string

const (
	PurposeBatch        Purpose = "batch"
	PurposeBatchOutput  Purpose = "batch_output"
	PurposeAssistants   Purpose = "assistants"
	PurposeVision       Purpose = "vision"
	PurposeAudio        Purpose = "audio"
	PurposeOCR          Purpose = "ocr"
	PurposeEvalCassette Purpose = "eval_cassette"
)

func (p Purpose) Valid() bool {
	switch p {
	case PurposeBatch, PurposeBatchOutput, PurposeAssistants, PurposeVision, PurposeAudio, PurposeOCR, PurposeEvalCassette:
		return true
	}
	return false
}

// State values (LC-07; tenant_staged_files.state CHECK).
type State string

const (
	StateUploadingStaged State = "UPLOADING_STAGED"
	StateDLPScanning     State = "DLP_SCANNING"
	StateReady           State = "READY"
	StateQuarantinedDLP  State = "QUARANTINED_DLP"
	StateExpiring        State = "EXPIRING"
	StateShreddedDeleted State = "SHREDDED_DELETED"
)

// Verdict values (tenant_staged_files.dlp_verdict CHECK).
type Verdict string

const (
	VerdictPending         Verdict = "PENDING"
	VerdictCleanReady      Verdict = "CLEAN_READY"
	VerdictRedactedReady   Verdict = "REDACTED_READY"
	VerdictQuarantinedDLP  Verdict = "QUARANTINED_DLP"
	VerdictMalwareRejected Verdict = "MALWARE_REJECTED"
)

// Backend values (tenant_staged_files.staging_backend CHECK). This slice
// implements BackendLocalQuotaFS only; object-store backends stay reserved
// behind the same port.
const (
	BackendLocalQuotaFS     = "LOCAL_QUOTA_FS"
	BackendObjectStoreS3    = "OBJECT_STORE_S3"
	BackendObjectStoreGCS   = "OBJECT_STORE_GCS"
	BackendObjectStoreAzure = "OBJECT_STORE_AZURE"
)

// AEAD suite recorded on every row.
const AEADSsuite = "AES-256-GCM-RANDNONCE"

const (
	// ChunkPlaintextBytes is the maximum plaintext per sealed frame.
	ChunkPlaintextBytes = 65_536
	// OverlapWindowBytes is the cross-chunk DLP overlap carried by the
	// ingress inspector (ADR-CAND-25 §2.1 stage 3).
	OverlapWindowBytes = 4_096
	// MaxFileBytesDefault caps one staged file at 512 MiB.
	MaxFileBytesDefault int64 = 512 << 20
	// MaxChunksDefault caps frames per file (512 MiB / 64 KiB).
	MaxChunksDefault = MaxFileBytesDefault / ChunkPlaintextBytes
	// DefaultTTLMs is the staged-file lifetime when the caller does not
	// pin one (7 days; batch completion windows are <=24h).
	DefaultTTLMs int64 = 7 * 24 * 60 * 60 * 1000
	// DefaultPerTenantQuotaBytes bounds live ciphertext per (org,project).
	DefaultPerTenantQuotaBytes int64 = 2 << 30
	// DefaultGlobalQuotaBytes bounds live ciphertext across the store.
	DefaultGlobalQuotaBytes int64 = 20 << 30
	// MinFreeBytesFloor is the absolute free-space floor (max with 10%
	// of volume size) guarding SQLite WAL headroom (TENS-T03-05).
	MinFreeBytesFloor int64 = 512 << 20

	frameHeaderBytes = 4
	nonceBytes       = 12
	tagBytes         = 16
)

var (
	ErrInvalidInput   = errors.New("staging: invalid input")
	ErrNotFound       = errors.New("staging: staged file not found")
	ErrQuotaExceeded  = errors.New("staging: staging quota exceeded")
	ErrFileTooLarge   = errors.New("staging: staged file too large")
	ErrInvalidState   = errors.New("staging: invalid state transition")
	ErrOffsetMismatch = errors.New("staging: chunk offset mismatch")
	ErrIntegrity      = errors.New("staging: sealed chunk integrity failure")
	// ErrFileReferenced fences expiry/deletion while a non-terminal
	// batch still references the file (CR R8: finalize re-reads the
	// staged input, so shredding mid-job would strand settlement).
	ErrFileReferenced = errors.New("staging: file referenced by active batch")
	// ErrQuarantinedUnusable is returned when plaintext is requested for a
	// DLP-quarantined file (canonical quarantined_file_unusable, LC-07).
	ErrQuarantinedUnusable = errors.New("staging: quarantined file unusable")
)

// DEKWrapper wraps per-file FileDEKs under the tenant Project DEK. The
// production adapter (ingress/files) seals through the vault; this tier
// only depends on the port.
type DEKWrapper interface {
	WrapFileDEK(ctx context.Context, orgID, projectID, fileID string, fileDEK []byte) (wrapped []byte, generation int64, err error)
	UnwrapFileDEK(ctx context.Context, orgID, projectID, fileID string, wrapped []byte) ([]byte, error)
}

// UpstreamPurger deletes provider-side copies via the blind credential
// broker before local shredding completes (AC-126-03).
type UpstreamPurger interface {
	Purge(ctx context.Context, orgID, projectID, fileID string, upstreamRefs []string) error
}

// ReferenceChecker reports whether a non-terminal batch references a
// staged file. Implemented by the batch service (tier 6) and injected
// into the store at serve wiring (late-bound via SetReferenceChecker
// because the batch service itself consumes the store).
type ReferenceChecker interface {
	HasActiveReferences(ctx context.Context, scope Scope, fileID string) (bool, error)
}

// PurgerFunc adapts a function to UpstreamPurger.
type PurgerFunc func(ctx context.Context, orgID, projectID, fileID string, upstreamRefs []string) error

func (f PurgerFunc) Purge(ctx context.Context, orgID, projectID, fileID string, upstreamRefs []string) error {
	return f(ctx, orgID, projectID, fileID, upstreamRefs)
}

// FileRecord is the tenant-visible staged-file metadata row. Wrapped key
// material never leaves the package through this type.
type FileRecord struct {
	ID                   string
	OrgID                string
	ProjectID            string
	PinnedConnectionID   string
	HasPinnedConnection  bool
	CreatedByVKeyID      string
	Purpose              Purpose
	FilenameSanitized    string
	DetectedMimeType     string
	PlaintextSizeBytes   int64
	CiphertextSizeBytes  int64
	ChunkCount           int64
	PlaintextSHA256      string
	State                State
	Verdict              Verdict
	UpstreamProviderRefs []string
	ExpiresAtMs          int64
	CreatedAtMs          int64
	UpdatedAtMs          int64
}

// UploadMeta describes one BeginUpload call.
type UploadMeta struct {
	Filename           string
	Purpose            Purpose
	PinnedConnectionID string
	CreatedByVKeyID    string
	// DeclaredSize is the caller-claimed plaintext size, or -1 when
	// unknown (streamed). Quota reserves DeclaredSize when known and the
	// per-file maximum otherwise.
	DeclaredSize int64
	// TTLMs overrides DefaultTTLMs when > 0.
	TTLMs int64
}

var scopeIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// ValidScopeID reports whether id is safe to use as a tenant path segment.
func ValidScopeID(id string) bool { return scopeIDRe.MatchString(id) }

// SanitizeFilename strips any directory components and control bytes and
// caps length at the DDL bound (255). Empty results become "upload".
func SanitizeFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == "/" {
		return "upload"
	}
	if len(out) > 255 {
		out = out[:255]
	}
	return out
}

func chunkAAD(orgID, projectID, fileID string, index int64, final bool) []byte {
	fin := "0"
	if final {
		fin = "1"
	}
	return []byte("tanpopo:v1:stage:" + orgID + ":" + projectID + ":" + fileID + ":chunk:" + itoa(index) + ":final=" + fin)
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
