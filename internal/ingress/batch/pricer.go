// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package batch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
	"github.com/nguywnben/tanpopo/internal/provider/catalog"
)

// DeploymentResolver resolves a canonical model slug to its deployment
// (deterministic first-by-id selection) for pinning + pricing.
type DeploymentResolver interface {
	ResolveDeployment(orgID, modelSlug string) (deploymentID, connectionID string, ok bool)
}

// RateCardResolver abstracts catalog rate-card reads (frozen-version
// semantics, BRULE-006).
type RateCardResolver interface {
	ResolveEffective(ctx context.Context, orgID, deploymentID string) (versionID string, tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, err error)
	GetVersion(ctx context.Context, orgID, versionID string) (tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, err error)
}

// SnapshotPricer is the production Pricer: snapshot deployment lookup +
// catalog v3 rate cards (TierBatch with TierStandard fallback), integer
// pico math only.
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

// NewSnapshotPricer wires the production pricer from snapshot + catalog.
func NewSnapshotPricer(mgr *snapshot.Manager, repo *catalog.Repository) (*SnapshotPricer, error) {
	if mgr == nil || repo == nil {
		return nil, fmt.Errorf("%w: snapshot manager and catalog repository are required", ErrInvalidInput)
	}
	return &SnapshotPricer{
		Deployments: snapshotDeployments{mgr: mgr},
		RateCards:   catalogCards{repo: repo},
	}, nil
}

// EstimateItem returns the frozen version + pinned connection + the
// conservative BRULE-019 hold (ceiling per dimension, >=1 micro when
// any positive rate applies) in picos.
func (p *SnapshotPricer) EstimateItem(ctx context.Context, scope Scope, model string, itemBody []byte) (string, string, fixedpoint.Uint128Pico, error) {
	depID, connID, ok := p.Deployments.ResolveDeployment(scope.OrgID, model)
	if !ok {
		return "", "", fixedpoint.Uint128Pico{}, fmt.Errorf("no deployment for model %q in org", model)
	}
	versionID, tiers, posture, err := p.RateCards.ResolveEffective(ctx, scope.OrgID, depID)
	if err != nil {
		return "", "", fixedpoint.Uint128Pico{}, err
	}
	estIn := pricing.EstimateTokensFromUTF8Bytes(int64(len(itemBody)))
	estOut := estimateOutputTokens(itemBody, estIn)
	req := pricing.ConditionalCostRequest{
		ContextTokens: estIn, InputTokens: uint64(max64(estIn, 0)), OutputTokens: uint64(max64(estOut, 0)),
	}
	micros, _, herr := holdMicros(tiers, posture, req)
	if herr != nil {
		return "", "", fixedpoint.Uint128Pico{}, herr
	}
	picos, perr := fixedpoint.FromUint64(uint64(micros)).MulU64(fixedpoint.PicosPerMicro)
	if perr != nil {
		return "", "", fixedpoint.Uint128Pico{}, perr
	}
	return versionID, connID, picos, nil
}

// ItemCost prices actual usage at the frozen version (exact picos),
// dimension by dimension: each dimension prefers TierBatch and falls
// back to TierStandard only when no batch tier covers it (CR R7 — a
// missing batch tier on one dimension must not reprice the others at
// standard rates). usedFallback reports any dimension that fell back;
// Finalize then books ESTIMATED rather than ACTUAL accuracy.
func (p *SnapshotPricer) ItemCost(ctx context.Context, scope Scope, rateCardVersionID, model string, usage Usage) (fixedpoint.Uint128Pico, bool, error) {
	tiers, posture, err := p.RateCards.GetVersion(ctx, scope.OrgID, rateCardVersionID)
	if err != nil {
		return fixedpoint.Uint128Pico{}, false, err
	}
	if pricing.IsUnpriced(tiers, posture) {
		return fixedpoint.Uint128Pico{}, false, pricing.ErrModelPricingUnconfigured
	}
	if pricing.IsZeroCostAttested(tiers, posture) {
		return fixedpoint.Uint128Pico{}, false, nil
	}
	dims := []struct {
		unit  pricing.UnitKind
		units uint64
	}{
		{pricing.UnitInputToken, uint64(max64(usage.InputTokens, 0))},
		{pricing.UnitOutputToken, uint64(max64(usage.OutputTokens, 0))},
		{pricing.UnitReasoningToken, uint64(max64(usage.ReasoningTokens, 0))},
	}
	var total fixedpoint.Uint128Pico
	fellBack := false
	for _, d := range dims {
		if d.units == 0 {
			continue
		}
		tier, fb, serr := selectTierPerDim(tiers, d.unit, usage.InputTokens)
		if serr != nil {
			return fixedpoint.Uint128Pico{}, false, serr
		}
		fellBack = fellBack || fb
		cost, cerr := pricing.TierCostPicos(tier, d.units)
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
	return total, fellBack, nil
}

// selectTierPerDim prefers the batch tier for one dimension and falls
// back to standard only for that dimension.
func selectTierPerDim(tiers []pricing.RateTierV3, unit pricing.UnitKind, contextTokens int64) (pricing.RateTierV3, bool, error) {
	tier, err := pricing.SelectTier(tiers, unit, pricing.TierBatch, contextTokens)
	if err == nil {
		return tier, false, nil
	}
	if !errors.Is(err, pricing.ErrModalityRateMissing) {
		return pricing.RateTierV3{}, false, err
	}
	tier, serr := pricing.SelectTier(tiers, unit, pricing.TierStandard, contextTokens)
	if serr != nil {
		return pricing.RateTierV3{}, false, serr
	}
	return tier, true, nil
}

// holdMicros computes the conservative BRULE-019 hold with the same
// per-dimension batch→standard fallback (ceiling per dimension).
func holdMicros(tiers []pricing.RateTierV3, posture pricing.ZeroCostPosture, req pricing.ConditionalCostRequest) (int64, bool, error) {
	if pricing.IsUnpriced(tiers, posture) {
		return 0, false, pricing.ErrModelPricingUnconfigured
	}
	if pricing.IsZeroCostAttested(tiers, posture) {
		return 0, false, nil
	}
	ceiling := req.ContextTokens
	dims := []struct {
		unit  pricing.UnitKind
		units uint64
	}{
		{pricing.UnitInputToken, req.InputTokens},
		{pricing.UnitOutputToken, req.OutputTokens},
		{pricing.UnitReasoningToken, req.ReasoningTokens},
	}
	var total uint64
	fellBack := false
	for _, d := range dims {
		if d.units == 0 {
			continue
		}
		tier, fb, serr := selectTierPerDim(tiers, d.unit, ceiling)
		if serr != nil {
			return 0, false, serr
		}
		fellBack = fellBack || fb
		micros, cerr := fixedpoint.MulDivCeilMicros(tier.RatePicos, d.units, tier.Denominator)
		if cerr != nil {
			return 0, false, cerr
		}
		total += micros
		if total > uint64(1<<63-1) {
			return 0, false, fixedpoint.ErrMonetaryBoundExceeded
		}
	}
	return int64(total), fellBack, nil
}

// estimateOutputTokens reads max_tokens / max_completion_tokens from
// the item body (OpenAI body.* or Anthropic params.*), defaulting to a
// conservative 1:1 output/input estimate.
func estimateOutputTokens(itemBody []byte, estIn int64) int64 {
	var obj map[string]json.RawMessage
	if json.Unmarshal(itemBody, &obj) != nil {
		return estIn
	}
	getInt := func(m map[string]json.RawMessage, keys ...string) int64 {
		for _, k := range keys {
			if raw, ok := m[k]; ok {
				var v int64
				if json.Unmarshal(raw, &v) == nil && v > 0 {
					return v
				}
			}
		}
		return 0
	}
	if v := getInt(obj, "max_output_tokens", "max_completion_tokens", "max_tokens"); v > 0 {
		return v
	}
	for _, nestedKey := range []string{"body", "params"} {
		raw, ok := obj[nestedKey]
		if !ok {
			continue
		}
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) == nil {
			if v := getInt(nested, "max_output_tokens", "max_completion_tokens", "max_tokens"); v > 0 {
				return v
			}
		}
	}
	if estIn < 1 {
		return 1
	}
	return estIn
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
