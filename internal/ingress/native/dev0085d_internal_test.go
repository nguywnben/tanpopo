// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package native

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/nguywnben/tanpopo/internal/config/snapshot"
	"github.com/nguywnben/tanpopo/internal/extension/port"
	"github.com/nguywnben/tanpopo/internal/finops/ledger"
	"github.com/nguywnben/tanpopo/internal/finops/pricing"
	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
	"github.com/nguywnben/tanpopo/internal/storage/sqlite"
)

// DEV-0085-D item 3: the native budget reader consumes the integer-millis
// channel with saturation. Deprecated guest float seconds never re-enter
// finops through this reader.
func TestDEV0085DNativeAudioMillisToInt64(t *testing.T) {
	if got := audioMillisToInt64(0); got != 0 {
		t.Fatalf("0 millis must stay 0, got %d", got)
	}
	if got := audioMillisToInt64(42); got != 42 {
		t.Fatalf("42 millis must stay 42, got %d", got)
	}
	if got := audioMillisToInt64(math.MaxUint64); got != math.MaxInt64 {
		t.Fatalf("uint64 millis must saturate to MaxInt64, got %d", got)
	}
}

// TestDEV0085DNativeSettleUsesIntegerMillis is the settle-level probe:
// reverting settle() to float conversion (keeping the helper) must turn
// this test red, because settled total_cost_micros is compared against a
// pricing.Calculate oracle built from the integer-millis channel.
func TestDEV0085DNativeSettleUsesIntegerMillis(t *testing.T) {
	ctx := context.Background()
	nowFn := func() int64 { return 1_700_000_000_000 }
	st, err := sqlite.Open(ctx, sqlite.Config{DBPath: filepath.Join(t.TempDir(), "dev0085d.db"), NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.Tenancy().CreateOrganization(ctx, storageport.CreateOrgParams{
		ID:             "org_dev0085d",
		Slug:           "dev0085d",
		DisplayName:    "DEV-0085-D Probe",
		MinPluginTrust: storageport.MinTrustOfficialOnly,
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := ledger.NewService(ledger.Config{DB: st.RawDB(), NowMs: nowFn})
	if err != nil {
		t.Fatal(err)
	}

	pricingSnap := snapshot.PricingNanoUSD{
		AudioInputPerSecNanoUSD:  1_000_000,
		AudioOutputPerSecNanoUSD: 2_000_000,
	}
	target := &snapshot.ResolvedTarget{Deployment: &snapshot.ModelDeploymentView{
		ID:                 "dep-dev0085d",
		CanonicalModelSlug: "model-dev0085d",
		Pricing:            pricingSnap,
	}}
	rate := pricing.RateCardFromSnapshot(pricingSnap, "")

	settledTotal := func(t *testing.T, ledgerReqID string) int64 {
		t.Helper()
		var total int64
		err := st.RawDB().QueryRowContext(ctx, `SELECT total_cost_micros FROM usage_settlements WHERE request_id = ?`, ledgerReqID).Scan(&total)
		if err != nil {
			t.Fatalf("read settled total for %s: %v", ledgerReqID, err)
		}
		return total
	}
	newSession := func(ledgerReqID string) *nativeBudgetSession {
		return &nativeBudgetSession{
			svc:         svc,
			orgID:       "org_dev0085d",
			projectID:   "prj_01",
			envID:       "env_01",
			vkeyID:      "vky_01",
			reqID:       "req-" + ledgerReqID,
			ledgerReqID: ledgerReqID,
			media:       pricing.MediaUsage{AudioInputMillis: 777, AudioOutputMillis: 444},
		}
	}
	oracle := func(t *testing.T, inMs, outMs int64) int64 {
		t.Helper()
		res, err := pricing.Calculate(rate, pricing.UsageInput{
			InputTokens:          1000,
			OutputTokens:         500,
			Media:                pricing.MediaUsage{AudioInputMillis: inMs, AudioOutputMillis: outMs},
			UpstreamUsagePresent: true,
			UpstreamAccuracy:     pricing.AccuracyExact,
		})
		if err != nil {
			t.Fatalf("oracle Calculate(%d,%d): %v", inMs, outMs, err)
		}
		return res.TotalMicroUSD
	}

	// Millis precedence: divergent floats (99s/88s) must be ignored.
	s1 := newSession("ltr-dev0085d-millis")
	_, err = s1.settle(ctx, target, "model-dev0085d", port.NormalizedUsage{
		InputTokens:  1000,
		OutputTokens: 500,
		Accuracy:     port.UsageAccuracyExact,
		MediaUsage:   &port.MediaUsage{AudioInputMillis: 1500, AudioOutputMillis: 500, AudioInputSeconds: 99.0, AudioOutputSeconds: 88.0},
	}, 0, false)
	if err != nil {
		t.Fatalf("settle millis case: %v", err)
	}
	if got, want := settledTotal(t, "ltr-dev0085d-millis"), oracle(t, 1500, 500); got != want {
		t.Fatalf("settled total must price integer millis 1500/500 (%d), got %d", want, got)
	}
	if floatWant := oracle(t, 99000, 88000); settledTotal(t, "ltr-dev0085d-millis") == floatWant {
		t.Fatal("settled total must not price float seconds 99000/88000")
	}

	// Float-only guest (legacy undeclared ABI): request-declared fallback
	// on both channels, never float-derived millis.
	s2 := newSession("ltr-dev0085d-floatonly")
	_, err = s2.settle(ctx, target, "model-dev0085d", port.NormalizedUsage{
		InputTokens:  1000,
		OutputTokens: 500,
		Accuracy:     port.UsageAccuracyExact,
		MediaUsage:   &port.MediaUsage{AudioInputSeconds: 1.5, AudioOutputSeconds: 2.5},
	}, 0, false)
	if err != nil {
		t.Fatalf("settle float-only case: %v", err)
	}
	if got, want := settledTotal(t, "ltr-dev0085d-floatonly"), oracle(t, 777, 444); got != want {
		t.Fatalf("float-only settle must fall back to request-declared 777/444 (%d), got %d", want, got)
	}
}
