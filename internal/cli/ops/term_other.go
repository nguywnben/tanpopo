// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build !linux && !darwin

package ops

import "errors"

// readPasswordNoEcho fails closed on platforms without a no-echo terminal
// reader; callers direct the operator to --password-stdin.
func readPasswordNoEcho(opts Options) (string, error) {
	return "", errors.New("no-echo terminal prompt unavailable on this platform")
}
