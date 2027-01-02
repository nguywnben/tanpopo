// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build !linux && !darwin && !windows

package staging

import "errors"

var errVolumeSpaceUnsupported = errors.New("staging: volume space unsupported on this platform")

// volumeSpace fails closed on platforms without a pure-Go statfs binding.
func volumeSpace(string) (int64, int64, error) {
	return 0, 0, errVolumeSpaceUnsupported
}
