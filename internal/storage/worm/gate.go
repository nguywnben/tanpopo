// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package worm

import (
	"context"
	"errors"
	"fmt"
)

// Enforcement modes from legal_hold_matters.enforcement_mode.
const (
	EnforcementAsyncVerified    = "ASYNC_VERIFIED"
	EnforcementFailClosedStrict = "FAIL_CLOSED_STRICT"
)

// GateDelivery is the AC-137-02 fail-closed delivery gate: under
// FAIL_CLOSED_STRICT, an unavailable WORM sink blocks completion
// delivery with ErrComplianceArchiveUnavailable (HTTP 503
// compliance_archive_unavailable). Under ASYNC_VERIFIED, delivery
// proceeds and archival is retried asynchronously by the caller
// (the sink error is still returned wrapped for observability when
// strict; async callers receive nil).
func GateDelivery(enforcementMode string, sinkErr error) error {
	if enforcementMode != EnforcementFailClosedStrict {
		return nil
	}
	if sinkErr != nil {
		return fmt.Errorf("%w: %w", ErrComplianceArchiveUnavailable, sinkErr)
	}
	return nil
}

// Probe checks sink liveness by listing matter head metadata. A nil
// port is unavailable in strict mode.
func Probe(ctx context.Context, port Port, orgID, matterID string) error {
	if port == nil {
		return fmt.Errorf("%w: worm port is not configured", ErrWormSinkUnavailable)
	}
	_, err := port.List(ctx, orgID, matterID)
	if err != nil {
		return err
	}
	return nil
}

// IsComplianceArchiveUnavailable reports the canonical gate error.
func IsComplianceArchiveUnavailable(err error) bool {
	return errors.Is(err, ErrComplianceArchiveUnavailable)
}
