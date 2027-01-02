// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/pkg/idgen"
	"github.com/nguywnben/tanpopo/internal/pkg/jcs"
	"github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0063 / FEAT-018 anti-poisoning quarantine queue over
// catalog_price_quarantines (BRULE-007 >25% swing / unexpected-zero
// staging, BRULE-048 deduplicated FinOps notification, BRULE-006
// precedence preservation). Live traffic keeps settling on the
// pinned active version while a candidate is pending.

// PriceQuarantine is one catalog_price_quarantines row enriched
// with its model slug and max-swing tier pair for display.
type PriceQuarantine struct {
	ID                    string
	OrgID                 *string
	DeploymentID          *string
	PackID                *string
	ActiveVersionID       string
	CandidateRatesJCS     string
	MaxDeltaBps           int64
	Reason                string
	State                 string
	ReviewedByPrincipalID *string
	CreatedAtMs           int64
	ReviewedAtMs          *int64
	CanonicalModelID      string
	PreviousRatePicoStr   string
	CandidateRatePicoStr  string
}

// Quarantine states (DDL CHECK domain).
const (
	QuarantinePending  = "PENDING_FINOPS_REVIEW"
	QuarantineApproved = "APPROVED_PROMOTED"
	QuarantineRejected = "REJECTED_PINNED"
)

// QuarantineDecisions accepted by DecidePriceQuarantine.
const (
	QuarantineDecisionApprove = "approve"
	QuarantineDecisionReject  = "reject"
)

type candidateRatesDoc struct {
	CandidateTiers []pricing.RateTierV3 `json:"candidate_tiers"`
	PreviousTiers  []pricing.RateTierV3 `json:"previous_tiers"`
	MaxDeltaBps    int64                `json:"max_delta_bps"`
	ZeroFlip       bool                 `json:"zero_flip"`
	// StagedVersionID is the staged (never-effective) global
	// candidate version minted at import (SA F2); drift advisory
	// surfaces it while the quarantine is pending.
	StagedVersionID string `json:"staged_version_id,omitempty"`
}

// candidateRatesJCS renders the staged candidate document stored
// in catalog_price_quarantines.candidate_rates_jcs.
func candidateRatesJCS(candidate []pricing.RateTierV3, previous []pricing.RateTierV3, maxBps int64, zeroFlip bool, stagedVersionID string) (string, error) {
	canon, err := jcs.CanonicalizeValue(candidateRatesDoc{
		CandidateTiers:  pricing.SortedTiers(candidate),
		PreviousTiers:   pricing.SortedTiers(previous),
		MaxDeltaBps:     maxBps,
		ZeroFlip:        zeroFlip,
		StagedVersionID: stagedVersionID,
	})
	if err != nil {
		return "", err
	}
	return string(canon), nil
}

func parseCandidateRates(s string) (candidate []pricing.RateTierV3, previous []pricing.RateTierV3, maxBps int64, zeroFlip bool, stagedVersionID string, err error) {
	var doc candidateRatesDoc
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		return nil, nil, 0, false, "", fmt.Errorf("%w: corrupt candidate_rates_jcs: %v", ErrInvalidRateCard, err)
	}
	return doc.CandidateTiers, doc.PreviousTiers, doc.MaxDeltaBps, doc.ZeroFlip, doc.StagedVersionID, nil
}

// ratesDigest is the stable identity of a tier set used for
// rejected-candidate exclusion and quarantine dedup.
func ratesDigest(tiers []pricing.RateTierV3) (string, error) {
	canon, err := jcs.CanonicalizeValue(map[string]any{"tiers": pricing.SortedTiers(tiers)})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

func (r *Repository) rejectedCandidateDigestsTx(ctx context.Context, q dbQuerier, orgID string, deploymentID string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, port.Rebind(r.dialect,
		`SELECT candidate_rates_jcs FROM catalog_price_quarantines
		 WHERE org_id = ? AND deployment_id = ? AND state = 'REJECTED_PINNED'`), orgID, deploymentID)
	if err != nil {
		return nil, mapDBError(err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]bool)
	for rows.Next() {
		var stored string
		if err := rows.Scan(&stored); err != nil {
			return nil, mapDBError(err)
		}
		candidate, _, _, _, _, perr := parseCandidateRates(stored)
		if perr != nil {
			return nil, perr
		}
		d, derr := ratesDigest(candidate)
		if derr != nil {
			return nil, derr
		}
		out[d] = true
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError(err)
	}
	return out, nil
}

// evaluatePriceSwing compares candidate tiers against the active
// set by normalized per-unit price (rate/denominator, exact
// rational arithmetic via pricing.SwingBpsPerUnit): matched keys
// by BRULE-007 swing + zero-flip; active-only keys count as
// candidate-zero (meter removal); candidate-only keys with a
// positive rate quarantine as unbounded swings (F4 policy: a pack
// signer adding a brand-new meter at an arbitrary rate is the
// classic poison vector, so it needs FinOps approval like any
// other >25% move; zero-rate candidate-only tiers activate).
func evaluatePriceSwing(active []pricing.RateTierV3, candidate []pricing.RateTierV3) (maxBps int64, exceeded bool, zeroFlip bool) {
	candByKey := make(map[string]pricing.RateTierV3, len(candidate))
	for _, t := range candidate {
		candByKey[pricing.TierKey(t)] = t
	}
	activeKeys := make(map[string]bool, len(active))
	for _, a := range active {
		key := pricing.TierKey(a)
		activeKeys[key] = true
		cand, ok := candByKey[key]
		candRate := fixedpoint.ZeroPico
		candDenom := uint64(1)
		if ok {
			candRate = cand.RatePicos
			candDenom = cand.Denominator
		}
		bps, ex := pricing.SwingBpsPerUnit(a.RatePicos, a.Denominator, candRate, candDenom, pricing.DefaultQuarantineThresholdBps)
		if bps > maxBps {
			maxBps = bps
		}
		if ex {
			exceeded = true
		}
		if pricing.IsZeroFlip(a.RatePicos, candRate, pricing.PostureNone) {
			zeroFlip = true
		}
	}
	if len(active) > 0 {
		for _, cand := range candidate {
			if activeKeys[pricing.TierKey(cand)] || cand.RatePicos.IsZero() {
				continue
			}
			exceeded = true
			maxBps = pricing.MaxSwingBps
		}
	}
	return maxBps, exceeded, zeroFlip
}

// maxSwingTierPair returns the previous/candidate pico strings of
// the tier pair with the largest normalized per-unit swing, for
// quarantine display. Candidate-only positive tiers count as
// unbounded (previous "0").
func maxSwingTierPair(previous []pricing.RateTierV3, candidate []pricing.RateTierV3) (prevStr string, candStr string) {
	candByKey := make(map[string]pricing.RateTierV3, len(candidate))
	for _, t := range candidate {
		candByKey[pricing.TierKey(t)] = t
	}
	prevKeys := make(map[string]bool, len(previous))
	var bestBps int64 = -1
	for _, a := range previous {
		prevKeys[pricing.TierKey(a)] = true
		cand, ok := candByKey[pricing.TierKey(a)]
		candRate := fixedpoint.ZeroPico
		candDenom := uint64(1)
		candStrVal := "0"
		if ok {
			candRate = cand.RatePicos
			candDenom = cand.Denominator
			candStrVal = cand.RatePicos.String()
		}
		bps, _ := pricing.SwingBpsPerUnit(a.RatePicos, a.Denominator, candRate, candDenom, pricing.DefaultQuarantineThresholdBps)
		if bps > bestBps {
			bestBps = bps
			prevStr = a.RatePicos.String()
			candStr = candStrVal
		}
	}
	for _, cand := range candidate {
		if prevKeys[pricing.TierKey(cand)] || cand.RatePicos.IsZero() {
			continue
		}
		if pricing.MaxSwingBps > bestBps {
			bestBps = pricing.MaxSwingBps
			prevStr = "0"
			candStr = cand.RatePicos.String()
		}
	}
	if prevStr == "" {
		return "0", "0"
	}
	return prevStr, candStr
}

// stageQuarantineTx inserts (or dedups) a pending quarantine and
// its deduplicated FinOps notification inside the caller's tx.
// Returns (quarantineID, created).
func (r *Repository) stageQuarantineTx(ctx context.Context, tx *sql.Tx, orgID string, deploymentID string, slug string, packRowID string, activeVersionID string, candidateJCS string, maxBps int64, zeroFlip bool, now int64) (string, bool, error) {
	var existingID string
	qerr := tx.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT id FROM catalog_price_quarantines
		 WHERE org_id = ? AND deployment_id = ? AND active_rate_card_version_id = ?
		   AND state = 'PENDING_FINOPS_REVIEW' AND candidate_rates_jcs = ?`),
		orgID, deploymentID, activeVersionID, candidateJCS).Scan(&existingID)
	if qerr == nil {
		return existingID, false, nil
	}
	if !errors.Is(qerr, sql.ErrNoRows) {
		return "", false, mapDBError(qerr)
	}
	qid, err := idgen.New(idgen.PrefixPriceQuarantine)
	if err != nil {
		return "", false, err
	}
	reason := fmt.Sprintf("price swing %d bps exceeds 2500 bps threshold", maxBps)
	if zeroFlip {
		reason = "unexpected zero commercial rate (zero-flip without attestation)"
	}
	var packArg any
	if strings.TrimSpace(packRowID) != "" {
		packArg = packRowID
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
		INSERT INTO catalog_price_quarantines (
			id, org_id, deployment_id, pack_id, active_rate_card_version_id,
			candidate_rates_jcs, max_delta_bps, quarantine_reason, state,
			reviewed_by_principal_id, created_at_ms, reviewed_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'PENDING_FINOPS_REVIEW', NULL, ?, NULL)`),
		qid, orgID, deploymentID, packArg, activeVersionID, candidateJCS, int(maxBps), reason, now,
	); err != nil {
		return "", false, mapWriteDBError(err)
	}
	if err := r.insertQuarantineNotificationTx(ctx, tx, orgID, deploymentID, slug, qid, maxBps, zeroFlip, now); err != nil {
		return "", false, err
	}
	orgPtr := orgID
	if err := r.appendChangelogTx(ctx, tx, &orgPtr, "catalog_price_quarantine", qid, port.MutationUpsert, false, now); err != nil {
		return "", false, err
	}
	if err := r.emitAuditTx(ctx, tx, &orgPtr, "catalog.price_quarantined", "catalog_price_quarantine", qid, map[string]any{
		"deployment_id": deploymentID, "canonical_model_id": slug,
		"max_delta_bps": maxBps, "zero_flip": zeroFlip,
		"active_rate_card_version_id": activeVersionID,
	}, now); err != nil {
		return "", false, err
	}
	return qid, true, nil
}

// insertQuarantineNotificationTx upserts the BRULE-048
// deduplicated inbox row keyed by (org_id, domain_event_id).
func (r *Repository) insertQuarantineNotificationTx(ctx context.Context, tx *sql.Tx, orgID string, deploymentID string, slug string, quarantineID string, maxBps int64, zeroFlip bool, now int64) error {
	domainEventID := "catalog_price_quarantine:" + quarantineID
	var existingID string
	qerr := tx.QueryRowContext(ctx, port.Rebind(r.dialect,
		`SELECT id FROM notifications_inbox WHERE org_id = ? AND domain_event_id = ?`),
		orgID, domainEventID).Scan(&existingID)
	if qerr == nil {
		_, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
			`UPDATE notifications_inbox SET occurrence_count = occurrence_count + 1, last_seen_at_ms = ? WHERE org_id = ? AND id = ?`),
			now, orgID, existingID)
		if err != nil {
			return mapWriteDBError(err)
		}
		return nil
	}
	if !errors.Is(qerr, sql.ErrNoRows) {
		return mapDBError(qerr)
	}
	nid, err := idgen.New(idgen.PrefixNotification)
	if err != nil {
		return err
	}
	severity := "WARNING"
	if zeroFlip {
		severity = "HIGH"
	}
	params, err := jcs.CanonicalizeValue(map[string]any{
		"quarantine_id": quarantineID, "deployment_id": deploymentID,
		"canonical_model_id": slug, "swing_bps": maxBps, "zero_flip": zeroFlip,
	})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, port.Rebind(r.dialect, `
		INSERT INTO notifications_inbox (
			id, org_id, project_id, domain_event_id, correlation_key, severity,
			category, required_permission, i18n_title_key, i18n_body_key,
			redacted_params_jcs, deep_link_path, occurrence_count, state,
			snoozed_until_ms, first_seen_at_ms, last_seen_at_ms
		) VALUES (?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 'UNREAD', NULL, ?, ?)`),
		nid, orgID, domainEventID, "deployment:"+deploymentID, severity,
		"catalog_pricing", "model:write",
		"models.pricing.quarantine.title", "models.pricing.quarantine.body",
		string(params), "/models?tab=pricing&quarantine="+quarantineID, now, now,
	); err != nil {
		return mapWriteDBError(err)
	}
	return nil
}

// processDeploymentPackEntry evaluates one inheriting deployment
// against a pack candidate (SA F2 staged design): the candidate
// global version is staged never-effective, so it is invisible to
// resolution until the import-level promotion gate activates it or
// FinOps approves per-deployment promotion. Outcomes: drift
// (sticky pinned), beneath_live, promoted (clean org-scoped
// Layer-3 minted + pointer moved), quarantined (staged, pointer
// held), activated (already-effective global aligned), shadowed,
// clean_no_active (no predecessor; global gate decides).
func (r *Repository) processDeploymentPackEntry(ctx context.Context, orgID string, deploymentID string, logicalID string, slug string, targetVersionID string, targetEffective bool, entry PackModelEntry, packRowID string, effectiveFrom int64, now int64) (string, string, error) {
	var outcome string
	var outcomeQID string
	evalMs := effectiveFrom
	if now > evalMs {
		evalMs = now
	}
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		candidates, pinnedID, err := r.fetchEffectiveCandidatesTx(ctx, tx, orgID, deploymentID, logicalID, evalMs)
		if err != nil {
			return err
		}
		var prevList []*RateCardVersion
		for _, c := range candidates {
			if c.ID != targetVersionID {
				prevList = append(prevList, c)
			}
		}
		prevWinner := pickWinner(prevList, pinnedID)
		if prevWinner == nil && effectiveFrom > 0 {
			// An already-activated global target superseded its
			// predecessor at effectiveFrom; the predecessor is
			// only visible just before that instant.
			prevCandidates, _, ferr := r.fetchEffectiveCandidatesTx(ctx, tx, orgID, deploymentID, logicalID, effectiveFrom-1)
			if ferr != nil {
				return ferr
			}
			var prevOnly []*RateCardVersion
			for _, c := range prevCandidates {
				if c.ID != targetVersionID {
					prevOnly = append(prevOnly, c)
				}
			}
			prevWinner = pickWinner(prevOnly, pinnedID)
		}
		if prevWinner != nil && prevWinner.PrecedenceLayer == pricing.LayerStickyEnterpriseOverride {
			outcome = "drift"
			return nil
		}
		if prevWinner != nil && prevWinner.PrecedenceLayer == pricing.LayerLiveProviderDiscovery {
			outcome = "beneath_live"
			return nil
		}
		triggered := false
		var maxBps int64
		var zeroFlip bool
		if prevWinner != nil {
			var exceeded bool
			maxBps, exceeded, zeroFlip = evaluatePriceSwing(prevWinner.PricingTiers(), entry.RateTiers)
			triggered = exceeded || zeroFlip
		}
		if triggered {
			// CR R1: a candidate FinOps already rejected for this
			// deployment must not resurrect on re-import. Consult
			// the rejected-digest set before staging; a hit keeps
			// the pinned predecessor shadowed with no new rows.
			rejected, rerr := r.rejectedCandidateDigestsTx(ctx, tx, orgID, deploymentID)
			if rerr != nil {
				return rerr
			}
			candDigest, derr := ratesDigest(entry.RateTiers)
			if derr != nil {
				return derr
			}
			if rejected[candDigest] {
				outcome = "shadowed"
				return nil
			}
			candJCS, err := candidateRatesJCS(entry.RateTiers, prevWinner.PricingTiers(), maxBps, zeroFlip, targetVersionID)
			if err != nil {
				return err
			}
			qid, _, serr := r.stageQuarantineTx(ctx, tx, orgID, deploymentID, slug, packRowID, prevWinner.ID, candJCS, maxBps, zeroFlip, now)
			if serr != nil {
				return serr
			}
			outcome = "quarantined"
			outcomeQID = qid
			return nil
		}
		if targetEffective {
			fullWinner := pickWinner(candidates, pinnedID)
			if fullWinner == nil || fullWinner.ID != targetVersionID {
				outcome = "shadowed"
				return nil
			}
			if err := r.setDeploymentActivePointerTx(ctx, tx, orgID, deploymentID, &targetVersionID); err != nil {
				return err
			}
			orgPtr := orgID
			if err := r.appendChangelogTx(ctx, tx, &orgPtr, "model_deployment", deploymentID, port.MutationUpsert, false, now); err != nil {
				return err
			}
			outcome = "activated"
			return nil
		}
		if prevWinner == nil {
			outcome = "clean_no_active"
			return nil
		}
		// Clean against this deployment's active version: promote
		// an org-scoped Layer-3 version for this deployment only.
		// The global candidate stays staged until the import-level
		// gate confirms no deployment quarantined.
		orgPtr := orgID
		newID, ierr := r.insertVersionTx(ctx, tx, &orgPtr, &deploymentID, &logicalID,
			pricing.LayerSignedModelPack, pricing.PostureNone, nil, effectiveFrom, nil, entry.RateTiers, now)
		if ierr != nil {
			return ierr
		}
		if err := r.appendChangelogTx(ctx, tx, &orgPtr, "rate_card_version", newID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		if err := r.setDeploymentActivePointerTx(ctx, tx, orgID, deploymentID, &newID); err != nil {
			return err
		}
		if err := r.appendChangelogTx(ctx, tx, &orgPtr, "model_deployment", deploymentID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		outcome = "promoted"
		return nil
	}); err != nil {
		return "", "", err
	}
	return outcome, outcomeQID, nil
}

const priceQuarantineColumns = `q.id, q.org_id, q.deployment_id, q.pack_id,
	q.active_rate_card_version_id, CAST(q.candidate_rates_jcs AS TEXT), q.max_delta_bps,
	q.quarantine_reason, q.state, q.reviewed_by_principal_id, q.created_at_ms, q.reviewed_at_ms`

func scanPriceQuarantine(row versionScanner) (*PriceQuarantine, error) {
	var (
		q          PriceQuarantine
		orgAny     any
		depAny     any
		packAny    any
		reviewedBy any
		reviewedAt sql.NullInt64
	)
	if err := row.Scan(
		&q.ID, &orgAny, &depAny, &packAny, &q.ActiveVersionID,
		&q.CandidateRatesJCS, &q.MaxDeltaBps, &q.Reason, &q.State,
		&reviewedBy, &q.CreatedAtMs, &reviewedAt,
	); err != nil {
		return nil, err
	}
	q.OrgID = strPtrAny(orgAny)
	q.DeploymentID = strPtrAny(depAny)
	q.PackID = strPtrAny(packAny)
	q.ReviewedByPrincipalID = strPtrAny(reviewedBy)
	if reviewedAt.Valid {
		v := reviewedAt.Int64
		q.ReviewedAtMs = &v
	}
	return &q, nil
}

func (r *Repository) fillQuarantineDisplayTx(ctx context.Context, q dbQuerier, rows []*PriceQuarantine) error {
	for _, item := range rows {
		candidate, previous, _, _, _, err := parseCandidateRates(item.CandidateRatesJCS)
		if err != nil {
			return err
		}
		item.PreviousRatePicoStr, item.CandidateRatePicoStr = maxSwingTierPair(previous, candidate)
		if item.DeploymentID != nil && item.CanonicalModelID == "" {
			var slug string
			qerr := q.QueryRowContext(ctx, port.Rebind(r.dialect,
				`SELECT lm.canonical_slug FROM model_deployments d
				 JOIN logical_models lm ON lm.id = d.logical_model_id WHERE d.id = ?`),
				*item.DeploymentID).Scan(&slug)
			if qerr == nil {
				item.CanonicalModelID = slug
			} else if !errors.Is(qerr, sql.ErrNoRows) {
				return mapDBError(qerr)
			}
		}
	}
	return nil
}

func (r *Repository) loadQuarantineTx(ctx context.Context, q dbQuerier, orgID string, id string) (*PriceQuarantine, error) {
	query := `SELECT ` + priceQuarantineColumns + ` FROM catalog_price_quarantines q WHERE q.id = ?`
	args := []any{id}
	if strings.TrimSpace(orgID) != "" {
		query += ` AND q.org_id = ?`
		args = append(args, orgID)
	}
	item, err := scanPriceQuarantine(q.QueryRowContext(ctx, port.Rebind(r.dialect, query), args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %q", ErrQuarantineNotFound, id)
	}
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := r.fillQuarantineDisplayTx(ctx, q, []*PriceQuarantine{item}); err != nil {
		return nil, err
	}
	return item, nil
}

// ListPriceQuarantinesFilter scopes ListPriceQuarantines.
type ListPriceQuarantinesFilter struct {
	State          string
	Limit          int
	AfterCreatedMs int64
	AfterID        string
	// AllowedDeploymentIDs restricts rows for project-bound actors
	// (CR R2): nil means unrestricted; a non-nil slice (possibly
	// empty) limits to quarantines on those deployments.
	AllowedDeploymentIDs []string
}

// ListPriceQuarantines returns one keyset page newest-first.
func (r *Repository) ListPriceQuarantines(ctx context.Context, orgID string, f ListPriceQuarantinesFilter) ([]*PriceQuarantine, bool, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var out []*PriceQuarantine
	var hasMore bool
	err := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		query := `SELECT ` + priceQuarantineColumns + ` FROM catalog_price_quarantines q WHERE 1=1`
		args := []any{}
		if strings.TrimSpace(orgID) != "" {
			query += ` AND q.org_id = ?`
			args = append(args, orgID)
		}
		if f.State != "" {
			query += ` AND q.state = ?`
			args = append(args, f.State)
		}
		if f.AllowedDeploymentIDs != nil {
			if len(f.AllowedDeploymentIDs) == 0 {
				query += ` AND 1 = 0`
			} else {
				placeholders := make([]string, len(f.AllowedDeploymentIDs))
				for i, depID := range f.AllowedDeploymentIDs {
					placeholders[i] = "?"
					args = append(args, depID)
				}
				query += ` AND q.deployment_id IN (` + strings.Join(placeholders, ",") + `)`
			}
		}
		if f.AfterID != "" {
			query += ` AND (q.created_at_ms < ? OR (q.created_at_ms = ? AND q.id < ?))`
			args = append(args, f.AfterCreatedMs, f.AfterCreatedMs, f.AfterID)
		}
		query += ` ORDER BY q.created_at_ms DESC, q.id DESC LIMIT ?`
		args = append(args, limit+1)
		rows, qerr := q.QueryContext(ctx, port.Rebind(r.dialect, query), args...)
		if qerr != nil {
			return mapDBError(qerr)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			item, serr := scanPriceQuarantine(rows)
			if serr != nil {
				return mapDBError(serr)
			}
			out = append(out, item)
		}
		if err := rows.Err(); err != nil {
			return mapDBError(err)
		}
		if len(out) > limit {
			hasMore = true
			out = out[:limit]
		}
		return r.fillQuarantineDisplayTx(ctx, q, out)
	})
	if err != nil {
		return nil, false, err
	}
	return out, hasMore, nil
}

// GetPriceQuarantine loads one quarantine row.
func (r *Repository) GetPriceQuarantine(ctx context.Context, orgID string, id string) (*PriceQuarantine, error) {
	var out *PriceQuarantine
	err := r.readTxForOrg(ctx, orgID, func(q dbQuerier) error {
		item, err := r.loadQuarantineTx(ctx, q, orgID, id)
		if err != nil {
			return err
		}
		out = item
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DecidePriceQuarantine approves (promotes the candidate as an
// org-scoped Layer-3 version) or rejects (pins the active version)
// a pending quarantine under a state CAS.
func (r *Repository) DecidePriceQuarantine(ctx context.Context, orgID string, quarantineID string, decision string, reviewerID *string) (*PriceQuarantine, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, fmt.Errorf("%w: tenant org is required", ErrInvalidRateCard)
	}
	if decision != QuarantineDecisionApprove && decision != QuarantineDecisionReject {
		return nil, fmt.Errorf("%w: decision must be approve or reject", ErrInvalidRateCard)
	}
	now := r.nowMs()
	if err := r.withOrgTx(ctx, orgID, func(tx *sql.Tx) error {
		cur, err := r.loadQuarantineTx(ctx, tx, orgID, quarantineID)
		if err != nil {
			return err
		}
		if cur.State != QuarantinePending {
			return ErrQuarantineAlreadyResolved
		}
		if decision == QuarantineDecisionApprove {
			candidate, _, _, _, _, perr := parseCandidateRates(cur.CandidateRatesJCS)
			if perr != nil {
				return perr
			}
			if cur.DeploymentID == nil {
				return fmt.Errorf("%w: quarantine has no deployment", ErrInvalidRateCard)
			}
			// SA F6 + CR R3: re-validate on approve; an all-zero
			// approval records COMMERCIAL_ZERO_RATE (the FinOps
			// approval is the attestation) so settlement at zero
			// succeeds instead of failing closed as unpriced.
			posture := pricing.PostureNone
			allZero := len(candidate) > 0
			for _, t := range candidate {
				if !t.RatePicos.IsZero() {
					allZero = false
					break
				}
			}
			if allZero {
				posture = pricing.PostureCommercialZero
			}
			if verr := pricing.ValidateRateTiers(candidate, posture); verr != nil {
				return verr
			}
			logicalID, lerr := r.deploymentLogicalTx(ctx, tx, orgID, *cur.DeploymentID)
			if lerr != nil {
				return lerr
			}
			orgPtr := orgID
			newID, ierr := r.insertVersionTx(ctx, tx, &orgPtr, cur.DeploymentID, &logicalID,
				pricing.LayerSignedModelPack, posture, nil, now, reviewerID, candidate, now)
			if ierr != nil {
				return ierr
			}
			if err := r.appendChangelogTx(ctx, tx, &orgPtr, "rate_card_version", newID, port.MutationUpsert, false, now); err != nil {
				return err
			}
			if err := r.setDeploymentActivePointerTx(ctx, tx, orgID, *cur.DeploymentID, &newID); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
				`UPDATE catalog_price_quarantines SET state = 'APPROVED_PROMOTED', reviewed_by_principal_id = ?, reviewed_at_ms = ?
				 WHERE id = ? AND org_id = ? AND state = 'PENDING_FINOPS_REVIEW'`),
				nullAnyString(reviewerID), now, quarantineID, orgID)
			if err != nil {
				return mapWriteDBError(err)
			}
			if aff, _ := res.RowsAffected(); aff == 0 {
				return ErrQuarantineAlreadyResolved
			}
			orgPtr2 := orgID
			if err := r.appendChangelogTx(ctx, tx, &orgPtr2, "catalog_price_quarantine", quarantineID, port.MutationUpsert, false, now); err != nil {
				return err
			}
			return r.emitAuditTx(ctx, tx, &orgPtr2, "catalog.quarantine_approved", "catalog_price_quarantine", quarantineID, map[string]any{
				"promoted_rate_card_version_id": newID,
			}, now)
		}
		res, err := tx.ExecContext(ctx, port.Rebind(r.dialect,
			`UPDATE catalog_price_quarantines SET state = 'REJECTED_PINNED', reviewed_by_principal_id = ?, reviewed_at_ms = ?
			 WHERE id = ? AND org_id = ? AND state = 'PENDING_FINOPS_REVIEW'`),
			nullAnyString(reviewerID), now, quarantineID, orgID)
		if err != nil {
			return mapWriteDBError(err)
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			return ErrQuarantineAlreadyResolved
		}
		orgPtr := orgID
		if err := r.appendChangelogTx(ctx, tx, &orgPtr, "catalog_price_quarantine", quarantineID, port.MutationUpsert, false, now); err != nil {
			return err
		}
		return r.emitAuditTx(ctx, tx, &orgPtr, "catalog.quarantine_rejected", "catalog_price_quarantine", quarantineID, map[string]any{
			"active_rate_card_version_id": cur.ActiveVersionID,
		}, now)
	}); err != nil {
		return nil, err
	}
	return r.GetPriceQuarantine(ctx, orgID, quarantineID)
}
