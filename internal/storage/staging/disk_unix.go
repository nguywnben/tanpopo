// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build linux || darwin

package staging

import "golang.org/x/sys/unix"

// volumeSpace returns (freeBytes, totalBytes) for the volume holding dir.
func volumeSpace(dir string) (int64, int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return 0, 0, err
	}
	bsize := uint64(stat.Bsize)
	return int64(uint64(stat.Bavail) * bsize), int64(uint64(stat.Blocks) * bsize), nil
}
