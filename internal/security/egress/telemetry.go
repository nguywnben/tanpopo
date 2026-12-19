// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package egress

import (
	"errors"
	"sync/atomic"
)

// Bounded SSRF rejection stages (RR-022 / FND-016). Stage values are a closed
// enum so telemetry never carries high-cardinality URL or IP labels.
const (
	// SSRFStageDialControl counts socket-level rejections raised by
	// SSRFGuardDialer.checkConnectIP / Control at connect time.
	SSRFStageDialControl = "dial_control"
	// SSRFStagePreDial counts control-plane pre-dial rejections raised by
	// ValidateStaticEndpointURL before any socket is opened.
	SSRFStagePreDial = "pre_dial"
)

// Canonical metric name emitted for SSRF rejections. Frozen FEAT-049 text
// names a sibling series (tanpopo_egress_ssrf_blocked_total{stage,surface,
// reason}); this unit deliberately mints only the AC-012-02/RR-022 series
// (tanpopo_egress_ssrf_rejected_total{stage}) so the two are not confused
// later — blocked_total remains unminted until a unit owns its labels.
const MetricSSRFRejectedTotal = "tanpopo_egress_ssrf_rejected_total"

var (
	ssrfRejectedDialControl atomic.Uint64
	ssrfRejectedPreDial     atomic.Uint64
)

// OnSSRFRejection, when set by the composition root, observes every counted
// SSRF rejection with a bounded stage label. It must never block or panic;
// failures to observe telemetry must not weaken the rejection itself.
var OnSSRFRejection func(stage string)

// RecordSSRFRejection increments the in-process SSRF rejection counter for a
// bounded stage and notifies the optional composition-root hook.
func RecordSSRFRejection(stage string) {
	switch stage {
	case SSRFStageDialControl:
		ssrfRejectedDialControl.Add(1)
	case SSRFStagePreDial:
		ssrfRejectedPreDial.Add(1)
	default:
		return
	}
	if hook := OnSSRFRejection; hook != nil {
		hook(stage)
	}
}

// SSRFRejectedTotal returns the cumulative rejection count for a bounded
// stage, or 0 for an unknown stage.
func SSRFRejectedTotal(stage string) uint64 {
	switch stage {
	case SSRFStageDialControl:
		return ssrfRejectedDialControl.Load()
	case SSRFStagePreDial:
		return ssrfRejectedPreDial.Load()
	default:
		return 0
	}
}

// IsSSRFRejection reports whether err is a canonical SSRF egress rejection
// that should be counted by pre-dial control-plane validation.
func IsSSRFRejection(err error) bool {
	return errors.Is(err, ErrPrivateIPBlocked) ||
		errors.Is(err, ErrMetadataBlocked) ||
		errors.Is(err, ErrHostDenied) ||
		errors.Is(err, ErrPortDenied)
}
