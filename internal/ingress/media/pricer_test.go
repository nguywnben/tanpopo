// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package media_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	"github.com/nguywnben/tanpopo/internal/ingress/media"
	"github.com/nguywnben/tanpopo/internal/pkg/fixedpoint"
)

type fakeDeployments struct{ conn string }

func (f fakeDeployments) ResolveDeployment(_, _ string) (string, string, bool) {
	return "dep_test01", f.conn, true
}

type fakeRateCards struct{ tiers []pricing.RateTierV3 }

func (f fakeRateCards) ResolveEffective(_ context.Context, _, _ string) (string, []pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	return "rcv_test01", f.tiers, pricing.PostureNone, nil
}

func (f fakeRateCards) GetVersion(_ context.Context, _, _ string) ([]pricing.RateTierV3, pricing.ZeroCostPosture, error) {
	return f.tiers, pricing.PostureNone, nil
}

func tier(unit pricing.UnitKind, rate, denom uint64) pricing.RateTierV3 {
	return pricing.RateTierV3{
		UnitKind: unit, ServiceTier: pricing.TierStandard,
		RatePicos: fixedpoint.FromUint64(rate), Denominator: denom,
	}
}

func TestSnapshotPricerEstimatesAndCosts(t *testing.T) {
	p := &media.SnapshotPricer{
		Deployments: fakeDeployments{conn: "conn_test01"},
		RateCards: fakeRateCards{tiers: []pricing.RateTierV3{
			tier(pricing.UnitImageCount, 40_000_000, 1),
			tier(pricing.UnitImageMPx, 4_000_000, 1_000_000),
			tier(pricing.UnitVideoMs, 100_000, 1_000),
			tier(pricing.UnitTTSChar, 15, 1),
			tier(pricing.UnitAudioInMs, 6_000_000, 60_000),
			tier(pricing.UnitOCRPage, 2_000_000, 1),
			tier(pricing.UnitInputToken, 1_000_000, 1_000_000),
		}},
	}
	scope := fullScope()
	ctx := context.Background()

	versionID, connID, hold, err := p.EstimateImage(ctx, scope, "img-model", 2, 2_097_152)
	if err != nil {
		t.Fatal(err)
	}
	if versionID != "rcv_test01" || connID != "conn_test01" {
		t.Fatalf("version/conn = %s/%s", versionID, connID)
	}
	// Ceiling-micros hold: count leg 80 micros, pixel leg ceil(4_000_000*2_097_152/1e6)=8389 micros.
	if hold.String() != "89000000" {
		t.Fatalf("image hold = %s picos, want 89 micros in picos", hold)
	}
	cost, err := p.ImageCost(ctx, scope, versionID, 2, 2_097_152)
	if err != nil {
		t.Fatal(err)
	}
	if cost.String() != "88388608" {
		t.Fatalf("image cost = %s, want exact 88388608", cost)
	}

	if _, _, vhold, err := p.EstimateVideo(ctx, scope, "vid-model", 8000); err != nil || vhold.String() != "1000000" {
		t.Fatalf("video hold = %v %s, want 1 micro (ceil of 800k picos) in picos", err, vhold)
	}
	vcost, err := p.VideoCost(ctx, scope, "vid-model", "conn_test01", 8000)
	if err != nil || vcost.String() != "800000" {
		t.Fatalf("video cost = %v %s", err, vcost)
	}
	if _, err := p.VideoCost(ctx, scope, "vid-model", "conn_other", 8000); err == nil {
		t.Fatal("video cost on mismatched connection must fail")
	}

	if _, _, thold, err := p.EstimateTTS(ctx, scope, "tts-model", 2400); err != nil || thold.String() != "1000000" {
		t.Fatalf("tts hold = %v %s, want 1 micro (ceil of 36k picos)", err, thold)
	}

	if _, _, ahold, err := p.EstimateAudio(ctx, scope, "whisper", 900_000); err != nil || ahold.String() != "90000000" {
		t.Fatalf("audio hold = %v %s, want 90 micros", err, ahold)
	}

	// OCR single-meter convention: base+annotation both at OCR_PAGE tier.
	_, _, ohold, err := p.EstimateOCR(ctx, scope, "ocr-model", 12, 12)
	if err != nil {
		t.Fatal(err)
	}
	if ohold.String() != "48000000" {
		t.Fatalf("ocr hold = %s, want 48 micros (base+annotation legs)", ohold)
	}
	ocost, err := p.OCRCost(ctx, scope, "rcv_test01", 12, 12)
	if err != nil || ocost.String() != "48000000" {
		t.Fatalf("ocr cost = %v %s, want exact 48000000 (12 pages * (2M base + 2M annotation))", err, ocost)
	}
}

func TestSnapshotPricerMissingTierFailsClosed(t *testing.T) {
	p := &media.SnapshotPricer{
		Deployments: fakeDeployments{conn: "conn_test01"},
		RateCards: fakeRateCards{tiers: []pricing.RateTierV3{
			tier(pricing.UnitInputToken, 1_000_000, 1_000_000),
		}},
	}
	if _, _, _, err := p.EstimateVideo(context.Background(), fullScope(), "vid-model", 1000); !errors.Is(err, pricing.ErrModalityRateMissing) {
		t.Fatalf("err = %v, want ErrModalityRateMissing", err)
	}
}
