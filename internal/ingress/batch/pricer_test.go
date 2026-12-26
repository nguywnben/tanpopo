// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package batch

import (
	"context"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

type stubDeployments struct {
	depID, connID string
	ok            bool
}

func (s stubDeployments) ResolveDeployment(string, string) (string, string, bool) {
	return s.depID, s.connID, s.ok
}

type stubCards struct {
	effVersion string
	effTiers   []pricing.RateTierV3
	effErr     error
	verTiers   []pricing.RateTierV3
}

func (c stubCards) ResolveEffective(context.Context, string, string) (string, []pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	return c.effVersion, c.effTiers, pricing.PostureNone, c.effErr
}

func (c stubCards) GetVersion(context.Context, string, string) ([]pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	return c.verTiers, pricing.PostureNone, nil
}

func tier(unit pricing.UnitKind, svc pricing.ServiceTier, picosPerUnit uint64) pricing.RateTierV3 {
	return pricing.RateTierV3{
		UnitKind: unit, ServiceTier: svc,
		RatePicos: fixedpoint.FromUint64(picosPerUnit), Denominator: 1,
	}
}

func TestSnapshotPricerEstimateBatchTierAndStandardFallback(t *testing.T) {
	ctx := context.Background()
	scope := Scope{OrgID: "org_1", ProjectID: "prj_1", EnvID: "env_1"}
	body := make([]byte, 400)
	batchTiers := []pricing.RateTierV3{
		tier(pricing.UnitInputToken, pricing.TierBatch, 2_000_000),
		tier(pricing.UnitOutputToken, pricing.TierBatch, 2_000_000),
	}
	stdTiers := []pricing.RateTierV3{
		tier(pricing.UnitInputToken, pricing.TierStandard, 3_000_000),
		tier(pricing.UnitOutputToken, pricing.TierStandard, 3_000_000),
	}
	estIn := pricing.EstimateTokensFromUTF8Bytes(400)
	wantBatchPicos := fixedpoint.FromUint64(uint64(2*estIn*2) * fixedpoint.PicosPerMicro)
	wantStdPicos := fixedpoint.FromUint64(uint64(3*estIn*2) * fixedpoint.PicosPerMicro)

	p := &SnapshotPricer{
		Deployments: stubDeployments{depID: "dep_1", connID: "conn_1", ok: true},
		RateCards:   stubCards{effVersion: "rcv_batch", effTiers: batchTiers},
	}
	versionID, connID, picos, err := p.EstimateItem(ctx, scope, "model-x", body)
	if err != nil {
		t.Fatal(err)
	}
	if versionID != "rcv_batch" || connID != "conn_1" || picos.Cmp(wantBatchPicos) != 0 {
		t.Fatalf("batch estimate = %q/%q/%s, want rcv_batch/conn_1/%s", versionID, connID, picos, wantBatchPicos)
	}

	p.RateCards = stubCards{effVersion: "rcv_std", effTiers: stdTiers}
	versionID, _, picos, err = p.EstimateItem(ctx, scope, "model-x", body)
	if err != nil {
		t.Fatal(err)
	}
	if versionID != "rcv_std" || picos.Cmp(wantStdPicos) != 0 {
		t.Fatalf("standard fallback = %q/%s, want rcv_std/%s", versionID, picos, wantStdPicos)
	}

	p.RateCards = stubCards{effVersion: "rcv_none", effTiers: nil}
	if _, _, _, err := p.EstimateItem(ctx, scope, "model-x", body); err == nil {
		t.Fatal("unpriced estimate accepted, want fail-closed error")
	}
}

func TestSnapshotPricerItemCostExactPicos(t *testing.T) {
	ctx := context.Background()
	scope := Scope{OrgID: "org_1", ProjectID: "prj_1", EnvID: "env_1"}
	tiers := []pricing.RateTierV3{
		tier(pricing.UnitInputToken, pricing.TierBatch, 2_000_000),
		tier(pricing.UnitOutputToken, pricing.TierBatch, 2_000_000),
	}
	p := &SnapshotPricer{
		Deployments: stubDeployments{ok: true},
		RateCards:   stubCards{verTiers: tiers},
	}
	cost, fellBack, err := p.ItemCost(ctx, scope, "rcv_batch", "model-x", Usage{InputTokens: 100, OutputTokens: 50})
	if fellBack {
		t.Fatal("batch tiers present, fellBack = true, want false")
	}
	if err != nil {
		t.Fatal(err)
	}
	// 150 tokens * 2 micros/token = 300 micros = 300,000,000 picos.
	want := fixedpoint.FromUint64(300_000_000)
	if cost.Cmp(want) != 0 {
		t.Fatalf("cost = %s, want %s", cost, want)
	}
}

func TestEstimateOutputTokensPrecedence(t *testing.T) {
	if got := estimateOutputTokens([]byte(`{"body":{"model":"m","max_completion_tokens":77}}`), 10); got != 77 {
		t.Fatalf("nested max_completion_tokens = %d, want 77", got)
	}
	if got := estimateOutputTokens([]byte(`{"params":{"model":"m","max_tokens":33}}`), 10); got != 33 {
		t.Fatalf("anthropic max_tokens = %d, want 33", got)
	}
	if got := estimateOutputTokens([]byte(`{"body":{"model":"m"}}`), 42); got != 42 {
		t.Fatalf("default 1:1 estimate = %d, want 42", got)
	}
}
