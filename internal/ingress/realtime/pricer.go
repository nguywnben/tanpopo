// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

import (
	"context"
	"fmt"
	"sort"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
)

// Audio token-equivalence convention (sizing only): realtime audio
// meters at 10 tokens per second per direction (100ms per token),
// the conservative envelope both flagship realtime APIs publish for
// audio tokens. Estimates price the worst-case window; settlement
// prices exact metered millis through the same convention.
const audioMillisPerToken = 100

// InitialTrancheMs is the initial SESSION_ESCROW window priced at
// admission: a rolling 5-minute worst-case audio/token tranche
// (ADR-CAND-23 §4.2), renewed thereafter in 30s tranches.
const InitialTrancheMs int64 = 5 * 60 * 1000

func audioTokens(millis int64) uint64 {
	if millis <= 0 {
		return 0
	}
	return uint64((millis + audioMillisPerToken - 1) / audioMillisPerToken)
}

// DeploymentResolver resolves a canonical model slug to its
// deployment (deterministic first-by-id selection) for pinning +
// pricing. Mirrors the batch SnapshotPricer contract.
type DeploymentResolver interface {
	ResolveDeployment(orgID, modelSlug string) (deploymentID, connectionID string, ok bool)
}

// RateCardResolver abstracts catalog rate-card reads.
type RateCardResolver interface {
	ResolveEffective(ctx context.Context, orgID, deploymentID string) (versionID string, tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, err error)
	GetVersion(ctx context.Context, orgID, versionID string) (tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, err error)
}

// SnapshotPricer is the production Pricer: snapshot deployment lookup
// + catalog v3 rate cards (TierStandard), integer pico math only.
type SnapshotPricer struct {
	Deployments DeploymentResolver
	RateCards   RateCardResolver
}

type snapshotDeployments struct{ mgr *snapshot.Manager }

func (d snapshotDeployments) ResolveDeployment(orgID, modelSlug string) (string, string, bool) {
	snap := d.mgr.Current()
	if snap == nil {
		return "", "", false
	}
	deps := snap.LookupDeploymentsForSlug(orgID, modelSlug)
	if len(deps) == 0 {
		return "", "", false
	}
	sort.Slice(deps, func(i, j int) bool { return deps[i].ID < deps[j].ID })
	return deps[0].ID, deps[0].ConnectionID, true
}

type catalogCards struct{ repo *catalog.Repository }

func (c catalogCards) ResolveEffective(ctx context.Context, orgID, deploymentID string) (string, []pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	resolved, err := c.repo.ResolveEffectiveRateCard(ctx, orgID, deploymentID, 0)
	if err != nil {
		return "", nil, "", err
	}
	if resolved == nil || resolved.Version == nil {
		return "", nil, "", fmt.Errorf("no effective rate card version")
	}
	return resolved.Version.ID, resolved.Version.PricingTiers(), pricing.ZeroCostPosture(resolved.Version.ZeroCostPosture), nil
}

func (c catalogCards) GetVersion(ctx context.Context, orgID, versionID string) ([]pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	v, err := c.repo.GetRateCardVersion(ctx, orgID, versionID)
	if err != nil {
		return nil, "", err
	}
	if v == nil {
		return nil, "", fmt.Errorf("rate card version %q not found", versionID)
	}
	return v.PricingTiers(), pricing.ZeroCostPosture(v.ZeroCostPosture), nil
}

// NewSnapshotPricer wires the production pricer from snapshot +
// catalog.
func NewSnapshotPricer(mgr *snapshot.Manager, repo *catalog.Repository) (*SnapshotPricer, error) {
	if mgr == nil || repo == nil {
		return nil, fmt.Errorf("%w: snapshot manager and catalog repository are required", ErrInvalidInput)
	}
	return &SnapshotPricer{
		Deployments: snapshotDeployments{mgr: mgr},
		RateCards:   catalogCards{repo: repo},
	}, nil
}

// holdPicosCeil prices a token window at ceiling micros per dimension.
// Tier selection keys both dimensions on input tokens (the context
// bracket), mirroring the batch pricer precedent; catalogs bracket
// tiers by context size for every dimension.
// (BRULE-019 conservative hold), floored at 1 micro so SESSION_ESCROW
// rows always carry a positive reservation.
func holdPicosCeil(tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, inTokens, outTokens uint64) (fixedpoint.Uint128Pico, error) {
	if pricing.IsUnpriced(tiers, posture) {
		return fixedpoint.Uint128Pico{}, pricing.ErrModelPricingUnconfigured
	}
	if pricing.IsZeroCostAttested(tiers, posture) {
		return fixedpoint.FromUint64(fixedpoint.PicosPerMicro), nil
	}
	var totalMicros uint64
	for _, d := range []struct {
		unit pricing.UnitKind
		n    uint64
	}{
		{pricing.UnitInputToken, inTokens},
		{pricing.UnitOutputToken, outTokens},
	} {
		if d.n == 0 {
			continue
		}
		tier, err := pricing.SelectTier(tiers, d.unit, pricing.TierStandard, int64(inTokens))
		if err != nil {
			return fixedpoint.Uint128Pico{}, err
		}
		micros, cerr := fixedpoint.MulDivCeilMicros(tier.RatePicos, d.n, tier.Denominator)
		if cerr != nil {
			return fixedpoint.Uint128Pico{}, cerr
		}
		totalMicros += uint64(micros)
		if totalMicros > uint64(1<<63-1) {
			return fixedpoint.Uint128Pico{}, fmt.Errorf("%w: session hold overflow", ErrInvalidInput)
		}
	}
	if totalMicros == 0 {
		totalMicros = 1
	}
	return fixedpoint.FromUint64(totalMicros).MulU64(fixedpoint.PicosPerMicro)
}

// EstimateSession resolves the pinned connection and prices the
// initial 5-minute SESSION_ESCROW tranche plus one rolling 30s
// tranche (worst-case bidirectional audio window each).
func (p *SnapshotPricer) EstimateSession(ctx context.Context, scope Scope, model, mode string, maxDurationMs int64) (string, fixedpoint.Uint128Pico, fixedpoint.Uint128Pico, error) {
	_ = mode
	depID, connID, ok := p.Deployments.ResolveDeployment(scope.OrgID, model)
	if !ok {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, fmt.Errorf("no deployment for model %q in org", model)
	}
	_, tiers, posture, err := p.RateCards.ResolveEffective(ctx, scope.OrgID, depID)
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	initialWindowMs := InitialTrancheMs
	if maxDurationMs > 0 && maxDurationMs < initialWindowMs {
		initialWindowMs = maxDurationMs
	}
	initial, err := holdPicosCeil(tiers, posture, audioTokens(initialWindowMs), audioTokens(initialWindowMs))
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	tranche, err := holdPicosCeil(tiers, posture, audioTokens(TrancheRenewalMs), audioTokens(TrancheRenewalMs))
	if err != nil {
		return "", fixedpoint.Uint128Pico{}, fixedpoint.Uint128Pico{}, err
	}
	return connID, initial, tranche, nil
}

// SessionCost prices exact metered audio millis at TierStandard
// exact picos. The fallback bool is always false (standard is the
// only realtime tier); service records ESTIMATED only when a caller
// supplies fallback-priced incurred values.
func (p *SnapshotPricer) SessionCost(ctx context.Context, scope Scope, model string, audioInputMs, audioOutputMs int64) (fixedpoint.Uint128Pico, bool, error) {
	depID, _, ok := p.Deployments.ResolveDeployment(scope.OrgID, model)
	if !ok {
		return fixedpoint.Uint128Pico{}, false, fmt.Errorf("no deployment for model %q in org", model)
	}
	_, tiers, posture, err := p.RateCards.ResolveEffective(ctx, scope.OrgID, depID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, false, err
	}
	if pricing.IsUnpriced(tiers, posture) {
		return fixedpoint.Uint128Pico{}, false, pricing.ErrModelPricingUnconfigured
	}
	if pricing.IsZeroCostAttested(tiers, posture) {
		return fixedpoint.Uint128Pico{}, false, nil
	}
	inTok, outTok := audioTokens(audioInputMs), audioTokens(audioOutputMs)
	var total fixedpoint.Uint128Pico
	for _, d := range []struct {
		unit pricing.UnitKind
		n    uint64
	}{
		{pricing.UnitInputToken, inTok},
		{pricing.UnitOutputToken, outTok},
	} {
		if d.n == 0 {
			continue
		}
		tier, err := pricing.SelectTier(tiers, d.unit, pricing.TierStandard, int64(inTok))
		if err != nil {
			return fixedpoint.Uint128Pico{}, false, err
		}
		cost, cerr := pricing.TierCostPicos(tier, d.n)
		if cerr != nil {
			return fixedpoint.Uint128Pico{}, false, cerr
		}
		total, cerr = total.Add(cost)
		if cerr != nil {
			return fixedpoint.Uint128Pico{}, false, cerr
		}
	}
	if err := total.ValidatePersistable(); err != nil {
		return fixedpoint.Uint128Pico{}, false, err
	}
	return total, false, nil
}
