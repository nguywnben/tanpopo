// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime_test

import (
	"context"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

type fakeDeployments struct{}

func (fakeDeployments) ResolveDeployment(_, _ string) (string, string, bool) {
	return "dpl_rt_01", "conn_rt_01", true
}

type fakeCards struct {
	posture pricing.ZeroCostPosture
	zero    bool
}

func (f fakeCards) tiers() []pricing.RateTierV3 {
	// 2 micro per token (denominator 1): RatePicos per unit/token.
	mk := func(unit pricing.UnitKind) pricing.RateTierV3 {
		rate := uint64(2 * fixedpoint.PicosPerMicro)
		if f.zero {
			rate = 0
		}
		return pricing.RateTierV3{
			UnitKind: unit, ServiceTier: pricing.TierStandard,
			RatePicos: fixedpoint.FromUint64(rate), Denominator: 1,
		}
	}
	return []pricing.RateTierV3{mk(pricing.UnitInputToken), mk(pricing.UnitOutputToken)}
}

func (f fakeCards) ResolveEffective(_ context.Context, _, _ string) (string, []pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	return "rcv_test000000000000000001", f.tiers(), f.posture, nil
}

func (f fakeCards) GetVersion(_ context.Context, _, _ string) ([]pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	return f.tiers(), f.posture, nil
}

func TestSnapshotPricerEstimateAndCost(t *testing.T) {
	p := &realtime.SnapshotPricer{Deployments: fakeDeployments{}, RateCards: fakeCards{}}
	scope := realtime.Scope{OrgID: "org_rt_01"}
	connID, initial, tranche, err := p.EstimateSession(context.Background(), scope, "rt-model", realtime.ModeGoverned, 1_800_000)
	if err != nil {
		t.Fatal(err)
	}
	if connID != "conn_rt_01" {
		t.Fatalf("conn = %q", connID)
	}
	// Initial: 300s window => 3000 tokens/dir * 2 micros * 2 dirs = 12000 micros.
	micros, _, ov := fixedpoint.SplitBigIntMicrosAndRem(initial)
	if ov || micros != 12_000 {
		t.Fatalf("initial = %d micros (ov=%v), want 12000", micros, ov)
	}
	// Tranche: 30s => 300 tokens/dir * 2 * 2 = 1200 micros.
	micros, _, _ = fixedpoint.SplitBigIntMicrosAndRem(tranche)
	if micros != 1_200 {
		t.Fatalf("tranche = %d micros, want 1200", micros)
	}
	// Exact cost: 10s in (100 tok) + 5s out (50 tok) at 2 micros/tok = 300 micros.
	cost, fallback, err := p.SessionCost(context.Background(), scope, "rt-model", 10_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if fallback {
		t.Fatal("standard tier must not report fallback")
	}
	micros, _, _ = fixedpoint.SplitBigIntMicrosAndRem(cost)
	if micros != 300 {
		t.Fatalf("cost = %d micros, want 300", micros)
	}
}

func TestSnapshotPricerZeroCostFloorAndUnpriced(t *testing.T) {
	scope := realtime.Scope{OrgID: "org_rt_01"}
	zero := &realtime.SnapshotPricer{
		Deployments: fakeDeployments{},
		RateCards:   fakeCards{posture: pricing.PostureSelfHostedZero, zero: true},
	}
	_, initial, tranche, err := zero.EstimateSession(context.Background(), scope, "rt-model", realtime.ModeGoverned, 60_000)
	if err != nil {
		t.Fatal(err)
	}
	oneMicro := uint64(fixedpoint.PicosPerMicro)
	if initial.Cmp(fixedpoint.FromUint64(oneMicro)) != 0 || tranche.Cmp(fixedpoint.FromUint64(oneMicro)) != 0 {
		t.Fatalf("zero-cost floor = %s/%s, want 1 micro each", initial, tranche)
	}
	unpriced := &realtime.SnapshotPricer{
		Deployments: fakeDeployments{},
		RateCards:   fakeCards{posture: pricing.PostureNone, zero: true},
	}
	if _, _, _, err := unpriced.EstimateSession(context.Background(), scope, "rt-model", realtime.ModeGoverned, 60_000); err == nil {
		t.Fatal("unpriced deployment must fail closed")
	}
}
