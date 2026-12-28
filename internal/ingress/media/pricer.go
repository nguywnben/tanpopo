// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media

import (
	"context"
	"fmt"
	"sort"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
)

// DeploymentResolver resolves a canonical model slug to its
// deployment (deterministic first-by-id selection) for pinning +
// pricing. Mirrors the batch/realtime SnapshotPricer contract.
type DeploymentResolver interface {
	ResolveDeployment(orgID, modelSlug string) (deploymentID, connectionID string, ok bool)
}

// RateCardResolver abstracts catalog rate-card reads.
type RateCardResolver interface {
	ResolveEffective(ctx context.Context, orgID, deploymentID string) (versionID string, tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, err error)
	GetVersion(ctx context.Context, orgID, versionID string) (tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, err error)
}

// SnapshotPricer is the production Pricer: snapshot deployment
// lookup + catalog v3 rate cards (TierStandard), integer pico math
// only via the pricing/media composition helpers.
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
	d := snapshotDeployments{mgr: mgr}
	return &SnapshotPricer{
		Deployments: d,
		RateCards:   catalogCards{repo: repo},
	}, nil
}

func (p *SnapshotPricer) estimate(ctx context.Context, scope Scope, model string, usage []pricing.TierUsage) (string, string, fixedpoint.Uint128Pico, error) {
	depID, connID, ok := p.Deployments.ResolveDeployment(scope.OrgID, model)
	if !ok {
		return "", "", fixedpoint.Uint128Pico{}, fmt.Errorf("no deployment for model %q in org", model)
	}
	versionID, tiers, posture, err := p.RateCards.ResolveEffective(ctx, scope.OrgID, depID)
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	hold, err := pricing.MediaHoldPicos(tiers, posture, usage)
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	return versionID, connID, hold, nil
}

func (p *SnapshotPricer) cost(ctx context.Context, scope Scope, versionID string, usage []pricing.TierUsage) (fixedpoint.Uint128Pico, error) {
	tiers, posture, err := p.RateCards.GetVersion(ctx, scope.OrgID, versionID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, err
	}
	return pricing.CostForVersion(tiers, posture, usage)
}

func (p *SnapshotPricer) EstimateImage(ctx context.Context, scope Scope, model string, count, pixels uint64) (string, string, fixedpoint.Uint128Pico, error) {
	return p.estimate(ctx, scope, model, []pricing.TierUsage{
		{UnitKind: pricing.UnitImageCount, ServiceTier: pricing.TierStandard, ContextTokens: int64(pixels), Units: count},
		{UnitKind: pricing.UnitImageMPx, ServiceTier: pricing.TierStandard, ContextTokens: int64(pixels), Units: pixels},
	})
}

func (p *SnapshotPricer) ImageCost(ctx context.Context, scope Scope, versionID string, count, pixels uint64) (fixedpoint.Uint128Pico, error) {
	tiers, posture, err := p.RateCards.GetVersion(ctx, scope.OrgID, versionID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, err
	}
	return pricing.ImageCostPicos(tiers, posture, count, pixels)
}

func (p *SnapshotPricer) EstimateVideo(ctx context.Context, scope Scope, model string, durationMs int64) (string, string, fixedpoint.Uint128Pico, error) {
	return p.estimate(ctx, scope, model, []pricing.TierUsage{
		{UnitKind: pricing.UnitVideoMs, ServiceTier: pricing.TierStandard, ContextTokens: durationMs, Units: uint64(max64(durationMs, 0))},
	})
}

func (p *SnapshotPricer) VideoCost(ctx context.Context, scope Scope, model, connectionID string, renderedMs int64) (fixedpoint.Uint128Pico, error) {
	depID, resolvedConn, ok := p.Deployments.ResolveDeployment(scope.OrgID, model)
	if !ok {
		return fixedpoint.Uint128Pico{}, fmt.Errorf("no deployment for model %q in org", model)
	}
	if connectionID != "" && resolvedConn != connectionID {
		return fixedpoint.Uint128Pico{}, fmt.Errorf("model %q no longer resolves to job connection %q", model, connectionID)
	}
	_, tiers, posture, err := p.RateCards.ResolveEffective(ctx, scope.OrgID, depID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, err
	}
	return pricing.VideoCostPicos(tiers, posture, uint64(max64(renderedMs, 0)))
}

func (p *SnapshotPricer) EstimateTTS(ctx context.Context, scope Scope, model string, chars uint64) (string, string, fixedpoint.Uint128Pico, error) {
	return p.estimate(ctx, scope, model, []pricing.TierUsage{
		{UnitKind: pricing.UnitTTSChar, ServiceTier: pricing.TierStandard, ContextTokens: int64(chars), Units: chars},
	})
}

func (p *SnapshotPricer) TTSCost(ctx context.Context, scope Scope, versionID string, chars uint64) (fixedpoint.Uint128Pico, error) {
	tiers, posture, err := p.RateCards.GetVersion(ctx, scope.OrgID, versionID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, err
	}
	return pricing.TTSCostPicos(tiers, posture, chars)
}

func (p *SnapshotPricer) EstimateAudio(ctx context.Context, scope Scope, model string, durationMs int64) (string, string, fixedpoint.Uint128Pico, error) {
	return p.estimate(ctx, scope, model, []pricing.TierUsage{
		{UnitKind: pricing.UnitAudioInMs, ServiceTier: pricing.TierStandard, ContextTokens: durationMs, Units: uint64(max64(durationMs, 0))},
	})
}

func (p *SnapshotPricer) AudioCost(ctx context.Context, scope Scope, versionID string, durationMs int64) (fixedpoint.Uint128Pico, error) {
	tiers, posture, err := p.RateCards.GetVersion(ctx, scope.OrgID, versionID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, err
	}
	return pricing.AudioInCostPicos(tiers, posture, uint64(max64(durationMs, 0)))
}

func (p *SnapshotPricer) ocrTiers(tiers []pricing.RateTierV3, pages uint64) (pricing.RateTierV3, pricing.RateTierV3, error) {
	// Rate-card v3 carries a single OCR_PAGE meter (TP-IMP-0063):
	// the annotation surcharge prices annotated pages at an
	// additional OCR_PAGE unit (DEV-0083-B). The exact two-rate
	// formula lives in pricing.OCRCostPicos.
	base, err := pricing.SelectTier(tiers, pricing.UnitOCRPage, pricing.TierStandard, int64(pages))
	if err != nil {
		return pricing.RateTierV3{}, pricing.RateTierV3{}, err
	}
	return base, base, nil
}

func (p *SnapshotPricer) EstimateOCR(ctx context.Context, scope Scope, model string, pages, annotatedPages uint64) (string, string, fixedpoint.Uint128Pico, error) {
	depID, connID, ok := p.Deployments.ResolveDeployment(scope.OrgID, model)
	if !ok {
		return "", "", fixedpoint.Uint128Pico{}, fmt.Errorf("no deployment for model %q in org", model)
	}
	versionID, tiers, posture, err := p.RateCards.ResolveEffective(ctx, scope.OrgID, depID)
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	_, ann, terr := p.ocrTiers(tiers, pages)
	if terr != nil {
		return "", "", fixedpoint.Uint128Pico{}, terr
	}
	if pricing.IsUnpriced(tiers, posture) {
		return "", "", fixedpoint.Uint128Pico{}, pricing.ErrModelPricingUnconfigured
	}
	var hold fixedpoint.Uint128Pico
	if pricing.IsZeroCostAttested(tiers, posture) {
		return versionID, connID, hold, nil
	}
	baseHold, herr := pricing.MediaHoldPicos(tiers, posture, []pricing.TierUsage{
		{UnitKind: pricing.UnitOCRPage, ServiceTier: pricing.TierStandard, ContextTokens: int64(pages), Units: pages},
	})
	if herr != nil {
		return "", "", fixedpoint.Uint128Pico{}, herr
	}
	hold = baseHold
	if annotatedPages > 0 {
		// Ceiling the annotation leg to micros like every hold dim.
		annMicros, merr := pricing.CeilMicros(ann, annotatedPages)
		if merr != nil {
			return "", "", fixedpoint.Uint128Pico{}, merr
		}
		annHold, aerr := fixedpoint.FromUint64(uint64(annMicros)).MulU64(fixedpoint.PicosPerMicro)
		if aerr != nil {
			return "", "", fixedpoint.Uint128Pico{}, aerr
		}
		hold, aerr = hold.Add(annHold)
		if aerr != nil {
			return "", "", fixedpoint.Uint128Pico{}, aerr
		}
	}
	return versionID, connID, hold, nil
}

func (p *SnapshotPricer) OCRCost(ctx context.Context, scope Scope, versionID string, pages, annotatedPages uint64) (fixedpoint.Uint128Pico, error) {
	tiers, posture, err := p.RateCards.GetVersion(ctx, scope.OrgID, versionID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, err
	}
	if pricing.IsUnpriced(tiers, posture) {
		return fixedpoint.Uint128Pico{}, pricing.ErrModelPricingUnconfigured
	}
	if pricing.IsZeroCostAttested(tiers, posture) {
		return fixedpoint.Uint128Pico{}, nil
	}
	base, ann, terr := p.ocrTiers(tiers, pages)
	if terr != nil {
		return fixedpoint.Uint128Pico{}, terr
	}
	return pricing.OCRCostPicos(base, ann, pages, annotatedPages)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
