// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package bundle

import (
	"context"

	"github.com/nguywnben/tanpopo/internal/extension/registry"
)

// VerifyOptions configures offline cryptographic validation of a .tpbundle archive.
type VerifyOptions = registry.VerifyOptions

// VerifyResult reports verified bundle metadata, digests, and extension packages.
type VerifyResult = registry.VerifyResult

// VerifyBundle executes strict zero-network signature, digest, .tpkg safety, and feed
// freshness verification on a .tpbundle archive, returning ExitContract (22) on failure.
// The verification core lives in internal/extension/registry (TP-IMP-0089 tiering).
func VerifyBundle(ctx context.Context, opts VerifyOptions) (*VerifyResult, error) {
	return registry.VerifyBundle(ctx, opts)
}
