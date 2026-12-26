// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// TP-IMP-0078 (FEAT-135, ADR-CAND-24/27, LC-10): per-subject HMAC
// pseudonymisation (psu_*) and non-blanket GDPR Art. 17
// salt-shredding erasure.
//
// Pseudonym formula (spec 07 §4.2):
//
//	psu_<32hex> = "psu_" + hex(HMAC_SHA256(subject_salt, canonical_subject_id))[0:32]
//
// The 32-byte per-(org, project, subject) salt is wrapped under the
// Project DEK (subject_salt record kind) in subject_privacy_salts;
// blind lookup uses the vault locator HMAC so raw identifiers are
// never persisted. Erasure follows the ADR-CAND-27 3-step commit:
// (1) check LC-12 coverage per (org, project) slice, (2) append
// SUBJECT_SALT_ERASED to TombstoneWitnessPort + WitnessTipAnchorPort
// (Verifier.Publish), (3) delete the salt row and shred the subject's
// HPKE capsules in one org-scoped transaction, returning an
// Ed25519-signed ErasureReceipt. Audit/settlement rows are never
// mutated: VerifyAuditChain and Uint128Pico totals are unaffected
// (AC-135-01). Held slices defer with the canonical scoped-retention
// error while unrelated subjects shred immediately (AC-135-02).
package privacy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguywnben/tanpopo/internal/security/tombstone"
	"github.com/nguywnben/tanpopo/internal/security/vault"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

var (
	// ErrSubjectNotFound indicates no salt row resolves the reference.
	ErrSubjectNotFound = errors.New("privacy: subject not found")
	// ErrSubjectErasedTombstoned blocks resurrection after erasure
	// (AC-135-03 post-restore enforcement).
	ErrSubjectErasedTombstoned = errors.New("privacy: subject erasure tombstone enforced")
	// ErrWitnessNotConfigured fails erasure closed when the witness
	// journal/signer are not wired.
	ErrWitnessNotConfigured = errors.New("privacy: tombstone witness not configured")
	// ErrHoldsNotConfigured fails erasure closed when the LC-12 hold
	// checker is not wired (coverage must be proven before shredding).
	ErrHoldsNotConfigured = errors.New("privacy: legal hold checker not configured")
)

// SubjectService owns psu_* minting and salt-shredding erasure.
type SubjectService struct {
	DB            *sql.DB
	Dialect       port.Dialect
	Vault         *vault.Store
	Witness       *tombstone.Verifier
	WitnessSigner *tombstone.Signer
	Holds         *LegalHoldService
	NowMs         func() int64
}

func (s *SubjectService) nowMs() int64 {
	if s != nil && s.NowMs != nil {
		return s.NowMs()
	}
	return time.Now().UTC().UnixMilli()
}

func (s *SubjectService) rebind(q string) string {
	d := s.Dialect
	if d == "" {
		d = port.DialectSQLite
	}
	return port.Rebind(d, q)
}

func (s *SubjectService) withOrgTx(ctx context.Context, orgID string, fn func(q holdQuerier) error) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("%w: database is not configured", ErrLegalHoldInvalidInput)
	}
	if s.Dialect != port.DialectPostgres {
		return fn(s.DB)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("privacy: begin subject tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := port.SetOrgRLSTx(ctx, tx, port.DialectPostgres, orgID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.migration_tx', 'on', true)`); err != nil {
		return fmt.Errorf("privacy: set migration tx context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// PseudonymForHMAC derives the psu_* reference from salt + canonical ID.
func PseudonymForHMAC(salt []byte, canonicalSubjectID string) string {
	mac := hmac.New(sha256.New, salt)
	_, _ = mac.Write([]byte(canonicalSubjectID))
	return "psu_" + hex.EncodeToString(mac.Sum(nil))[0:32]
}

type saltRow struct {
	OrgID     string
	ProjectID string
	Pseudonym string
	CreatedMs int64
}

func (s *SubjectService) lookupHMAC(ctx context.Context, orgID, projectID, canonicalID string) (string, error) {
	if s.Vault == nil {
		return "", fmt.Errorf("%w: vault is not configured", ErrLegalHoldInvalidInput)
	}
	if _, err := s.Vault.EnsureProjectDEK(ctx, orgID, projectID); err != nil {
		return "", fmt.Errorf("privacy: ensure project DEK: %w", err)
	}
	return s.Vault.ProjectSubjectLocatorHMAC(ctx, orgID, projectID, canonicalID)
}

func scanSaltRow(row interface{ Scan(dest ...any) error }) (saltRow, error) {
	var r saltRow
	err := row.Scan(&r.OrgID, &r.ProjectID, &r.Pseudonym, &r.CreatedMs)
	return r, err
}

const saltSelectCols = `SELECT org_id, project_id, subject_pseudonym, created_at_ms FROM subject_privacy_salts`

// Pseudonymize resolves or mints the psu_* reference for a canonical
// subject identifier in one (org, project) scope.
func (s *SubjectService) Pseudonymize(ctx context.Context, orgID, projectID, canonicalSubjectID string) (string, error) {
	if strings.TrimSpace(canonicalSubjectID) == "" {
		return "", fmt.Errorf("%w: canonical subject id is required", ErrLegalHoldInvalidInput)
	}
	lookup, err := s.lookupHMAC(ctx, orgID, projectID, canonicalSubjectID)
	if err != nil {
		return "", err
	}
	var existing string
	found := false
	qerr := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		row := q.QueryRowContext(ctx, s.rebind(saltSelectCols+` WHERE org_id = ? AND project_id = ? AND subject_lookup_hmac = ?`), orgID, projectID, lookup)
		var r saltRow
		if serr := row.Scan(&r.OrgID, &r.ProjectID, &r.Pseudonym, &r.CreatedMs); serr != nil {
			if errors.Is(serr, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("privacy: lookup subject salt: %w", serr)
		}
		existing = r.Pseudonym
		found = true
		return nil
	})
	if qerr != nil {
		return "", qerr
	}
	if found {
		return existing, nil
	}
	salt := make([]byte, 32)
	if _, rerr := rand.Read(salt); rerr != nil {
		return "", fmt.Errorf("privacy: mint subject salt: %w", rerr)
	}
	defer clear(salt)
	pseudonym := PseudonymForHMAC(salt, canonicalSubjectID)
	nonce, ct, serr := s.Vault.SealProjectBlob(ctx, orgID, projectID, vault.RecordKindSubjectSalt, pseudonym, salt)
	if serr != nil {
		return "", fmt.Errorf("privacy: wrap subject salt: %w", serr)
	}
	wrapped := append(append([]byte(nil), nonce...), ct...)
	now := s.nowMs()
	ierr := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		_, xerr := q.ExecContext(ctx, s.rebind(`
			INSERT INTO subject_privacy_salts (org_id, project_id, subject_pseudonym, subject_lookup_hmac, aead_alg, wrapped_subject_salt, created_at_ms)
			VALUES (?, ?, ?, ?, 'AES-256-GCM-RANDNONCE', ?, ?)`), orgID, projectID, pseudonym, lookup, wrapped, now)
		if xerr != nil {
			return fmt.Errorf("privacy: insert subject salt: %w", xerr)
		}
		return nil
	})
	if ierr != nil {
		// Concurrent mint race: the lookup row may now exist.
		if again, ok, lerr := s.LookupPseudonym(ctx, orgID, projectID, canonicalSubjectID); lerr == nil && ok {
			return again, nil
		}
		return "", ierr
	}
	return pseudonym, nil
}

// LookupPseudonym resolves a canonical ID without minting.
func (s *SubjectService) LookupPseudonym(ctx context.Context, orgID, projectID, canonicalSubjectID string) (string, bool, error) {
	lookup, err := s.lookupHMAC(ctx, orgID, projectID, canonicalSubjectID)
	if err != nil {
		return "", false, err
	}
	var out string
	found := false
	qerr := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
		row := q.QueryRowContext(ctx, s.rebind(`SELECT subject_pseudonym FROM subject_privacy_salts WHERE org_id = ? AND project_id = ? AND subject_lookup_hmac = ?`), orgID, projectID, lookup)
		var psu string
		if serr := row.Scan(&psu); serr != nil {
			if errors.Is(serr, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("privacy: lookup subject salt: %w", serr)
		}
		out = psu
		found = true
		return nil
	})
	return out, found, qerr
}

// resolveRows finds every salt row matching a psu_* reference or a
// canonical subject identifier (orgFilter "" means all orgs).
func (s *SubjectService) resolveRows(ctx context.Context, orgFilter, subjectRef string) ([]saltRow, error) {
	if strings.TrimSpace(subjectRef) == "" {
		return nil, fmt.Errorf("%w: subject reference is required", ErrLegalHoldInvalidInput)
	}
	if strings.HasPrefix(subjectRef, "psu_") {
		var rows []saltRow
		// Rows may span orgs; read per distinct org from the index.
		orgs := []string{orgFilter}
		if orgFilter == "" {
			got, err := s.distinctOrgsForPseudonym(ctx, subjectRef)
			if err != nil {
				return nil, err
			}
			orgs = got
		}
		for _, orgID := range orgs {
			if orgID == "" {
				continue
			}
			err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
				found, qerr := s.querySaltRows(ctx, q, s.rebind(saltSelectCols+` WHERE org_id = ? AND subject_pseudonym = ?`), orgID, subjectRef)
				rows = append(rows, found...)
				return qerr
			})
			if err != nil {
				return nil, err
			}
		}
		return rows, nil
	}
	// Canonical identifier: enumerate scoped (org, project) pairs that
	// hold salt rows, then blind-lookup in each.
	type scopePair struct{ orgID, projectID string }
	var pairs []scopePair
	seenPairs := map[string]bool{}
	orgs := []string{orgFilter}
	if orgFilter == "" {
		got, err := s.distinctOrgsWithSalts(ctx)
		if err != nil {
			return nil, err
		}
		orgs = got
	}
	for _, orgID := range orgs {
		if orgID == "" {
			continue
		}
		err := s.withOrgTx(ctx, orgID, func(q holdQuerier) error {
			rows, qerr := q.QueryContext(ctx, s.rebind(`SELECT DISTINCT project_id FROM subject_privacy_salts WHERE org_id = ?`), orgID)
			if qerr != nil {
				return qerr
			}
			defer rows.Close()
			for rows.Next() {
				var p string
				if serr := rows.Scan(&p); serr != nil {
					return serr
				}
				key := orgID + "\x00" + p
				if !seenPairs[key] {
					seenPairs[key] = true
					pairs = append(pairs, scopePair{orgID, p})
				}
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
	}
	var out []saltRow
	for _, pr := range pairs {
		psu, ok, err := s.LookupPseudonym(ctx, pr.orgID, pr.projectID, subjectRef)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		err = s.withOrgTx(ctx, pr.orgID, func(q holdQuerier) error {
			found, qerr := s.querySaltRows(ctx, q, s.rebind(saltSelectCols+` WHERE org_id = ? AND project_id = ? AND subject_pseudonym = ?`), pr.orgID, pr.projectID, psu)
			out = append(out, found...)
			return qerr
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *SubjectService) querySaltRows(ctx context.Context, q holdQuerier, query string, args ...any) ([]saltRow, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("privacy: query subject salts: %w", err)
	}
	defer rows.Close()
	var out []saltRow
	for rows.Next() {
		r, serr := scanSaltRow(rows)
		if serr != nil {
			return nil, fmt.Errorf("privacy: scan subject salt: %w", serr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SubjectService) distinctOrgsWithSalts(ctx context.Context) ([]string, error) {
	// Pooled read: distinct org enumeration is connection-level
	// metadata (SQLite path; PG callers pass orgFilter).
	if s.Dialect == port.DialectPostgres {
		return nil, fmt.Errorf("%w: org enumeration requires an org filter on PostgreSQL", ErrLegalHoldInvalidInput)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT org_id FROM subject_privacy_salts ORDER BY org_id`)
	if err != nil {
		return nil, fmt.Errorf("privacy: list salt orgs: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var o string
		if serr := rows.Scan(&o); serr != nil {
			return nil, serr
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *SubjectService) distinctOrgsForPseudonym(ctx context.Context, pseudonym string) ([]string, error) {
	if s.Dialect == port.DialectPostgres {
		return nil, fmt.Errorf("%w: org enumeration requires an org filter on PostgreSQL", ErrLegalHoldInvalidInput)
	}
	rows, err := s.DB.QueryContext(ctx, s.rebind(`SELECT DISTINCT org_id FROM subject_privacy_salts WHERE subject_pseudonym = ?`), pseudonym)
	if err != nil {
		return nil, fmt.Errorf("privacy: list salt orgs: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var o string
		if serr := rows.Scan(&o); serr != nil {
			return nil, serr
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ErasedProject records one completed per-project shred.
type ErasedProject struct {
	OrgID     string
	ProjectID string
	Pseudonym string
	Receipt   tombstone.ErasureReceipt
}

// DeferredSlice records one hold-deferred (org, project) slice.
type DeferredSlice struct {
	OrgID     string
	ProjectID string
	Pseudonym string
	MatterID  string
}

// ErasureResult aggregates per-slice outcomes (AC-135-01/02).
type ErasureResult struct {
	Erased              []ErasedProject
	Deferred            []DeferredSlice
	ElapsedMs           int64
	AllDeferredMatterID string
}

// EraseSubject shreds every non-held salt slice for the subject.
// Returns the result plus *LegalHoldScopedError when every slice is
// held (handler maps to 409 citing the matter); partial deferrals
// return the result with Deferred populated and a nil error.
func (s *SubjectService) EraseSubject(ctx context.Context, orgFilter, subjectRef string) (ErasureResult, error) {
	start := time.Now()
	if s.Witness == nil || s.WitnessSigner == nil || len(s.WitnessSigner.PrivateKey) == 0 {
		return ErasureResult{}, ErrWitnessNotConfigured
	}
	if s.Holds == nil {
		return ErasureResult{}, ErrHoldsNotConfigured
	}
	rows, err := s.resolveRows(ctx, orgFilter, subjectRef)
	if err != nil {
		return ErasureResult{}, err
	}
	if len(rows) == 0 {
		return ErasureResult{}, ErrSubjectNotFound
	}
	holdsByOrg := map[string][]Matter{}
	result := ErasureResult{}
	for _, r := range rows {
		holds, ok := holdsByOrg[r.OrgID]
		if !ok {
			holds, err = s.Holds.ActiveHolds(ctx, r.OrgID)
			if err != nil {
				return result, err
			}
			holdsByOrg[r.OrgID] = holds
		}
		if matterID, held := CoveredByActiveHold(holds, r.ProjectID, r.Pseudonym, "", r.CreatedMs); held {
			result.Deferred = append(result.Deferred, DeferredSlice{
				OrgID: r.OrgID, ProjectID: r.ProjectID, Pseudonym: r.Pseudonym, MatterID: matterID,
			})
			continue
		}
		receipt, perr := s.shredSlice(ctx, r, holds)
		if perr != nil {
			return result, perr
		}
		result.Erased = append(result.Erased, ErasedProject{
			OrgID: r.OrgID, ProjectID: r.ProjectID, Pseudonym: r.Pseudonym, Receipt: receipt,
		})
	}
	result.ElapsedMs = time.Since(start).Milliseconds()
	if len(result.Erased) == 0 && len(result.Deferred) > 0 {
		result.AllDeferredMatterID = result.Deferred[0].MatterID
		return result, &LegalHoldScopedError{MatterID: result.AllDeferredMatterID}
	}
	return result, nil
}

func (s *SubjectService) shredSlice(ctx context.Context, r saltRow, holds []Matter) (tombstone.ErasureReceipt, error) {
	// Step 2: witness append (idempotent via journal scan).
	entries, err := s.Witness.Journal.Entries(ctx)
	if err != nil {
		return tombstone.ErasureReceipt{}, fmt.Errorf("privacy: read witness journal: %w", err)
	}
	entry, found := tombstone.FindSubjectErasure(entries, r.OrgID, r.ProjectID, r.Pseudonym)
	if !found {
		payload := tombstone.SubjectErasurePayload(r.OrgID, r.ProjectID, r.Pseudonym)
		entry, err = s.Witness.Publish(ctx, tombstone.KindSubjectSaltErased, payload, *s.WitnessSigner, nil, nil)
		if err != nil {
			return tombstone.ErasureReceipt{}, fmt.Errorf("privacy: publish subject erasure witness: %w", err)
		}
	}
	receipt, err := tombstone.SignErasureReceipt(*s.WitnessSigner, tombstone.ErasureReceipt{
		OrgID: r.OrgID, ProjectID: r.ProjectID, SubjectPseudonym: r.Pseudonym,
		WitnessSeq: entry.Seq, WitnessEntrySHA: entry.EntrySHA256, OccurredAtMs: entry.OccurredAtMs,
		Scope: "salt+capsules_shredded; project-dek thread/cache payloads retained pending DEV-0078-B follow-up",
	})
	if err != nil {
		return tombstone.ErasureReceipt{}, err
	}
	// Step 3: salt delete + capsule shred in one org transaction.
	err = s.withOrgTx(ctx, r.OrgID, func(q holdQuerier) error {
		if _, xerr := q.ExecContext(ctx, s.rebind(`DELETE FROM subject_privacy_salts WHERE org_id = ? AND project_id = ? AND subject_pseudonym = ?`), r.OrgID, r.ProjectID, r.Pseudonym); xerr != nil {
			return fmt.Errorf("privacy: delete subject salt: %w", xerr)
		}
		crows, qerr := q.QueryContext(ctx, s.rebind(`SELECT id, created_at_ms FROM hpke_debug_capsules WHERE org_id = ? AND project_id = ? AND subject_pseudonym = ?`), r.OrgID, r.ProjectID, r.Pseudonym)
		if qerr != nil {
			return fmt.Errorf("privacy: list subject capsules: %w", qerr)
		}
		type capRef struct {
			id      string
			created int64
		}
		var caps []capRef
		for crows.Next() {
			var c capRef
			if serr := crows.Scan(&c.id, &c.created); serr != nil {
				_ = crows.Close()
				return serr
			}
			caps = append(caps, c)
		}
		if err := crows.Err(); err != nil {
			_ = crows.Close()
			return err
		}
		_ = crows.Close()
		for _, c := range caps {
			if _, held := CoveredByActiveHold(holds, r.ProjectID, r.Pseudonym, "DEBUG_CAPSULES", c.created); held {
				continue
			}
			if _, xerr := q.ExecContext(ctx, s.rebind(`
				UPDATE hpke_debug_capsules
				SET hpke_enc_blob = ?, sealed_payload_blob = ?, state = 'SHREDDED'
				WHERE org_id = ? AND project_id = ? AND id = ?`), []byte{}, []byte{}, r.OrgID, r.ProjectID, c.id); xerr != nil {
				return fmt.Errorf("privacy: shred subject capsule: %w", xerr)
			}
		}
		return nil
	})
	if err != nil {
		return tombstone.ErasureReceipt{}, err
	}
	return receipt, nil
}

// EnforcePseudonymNotErased fails when the witness journal records a
// SUBJECT_SALT_ERASED entry for the pseudonym (AC-135-03 restore
// reconciliation: call before serving a restored snapshot slice).
func (s *SubjectService) EnforcePseudonymNotErased(ctx context.Context, orgID, projectID, pseudonym string) error {
	if s.Witness == nil {
		return ErrWitnessNotConfigured
	}
	entries, err := s.Witness.Journal.Entries(ctx)
	if err != nil {
		return fmt.Errorf("privacy: read witness journal: %w", err)
	}
	if _, found := tombstone.FindSubjectErasure(entries, orgID, projectID, pseudonym); found {
		return ErrSubjectErasedTombstoned
	}
	return nil
}

// EnforceCanonicalNotErased resolves the pseudonym (restored salt row
// may exist) and enforces the tombstone before readiness.
func (s *SubjectService) EnforceCanonicalNotErased(ctx context.Context, orgID, projectID, canonicalSubjectID string) error {
	psu, ok, err := s.LookupPseudonym(ctx, orgID, projectID, canonicalSubjectID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return s.EnforcePseudonymNotErased(ctx, orgID, projectID, psu)
}
