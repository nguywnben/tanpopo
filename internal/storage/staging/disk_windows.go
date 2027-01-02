// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build windows

package staging

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// volumeSpace returns (freeBytes, totalBytes) for the volume holding dir.
func volumeSpace(dir string) (int64, int64, error) {
	wide, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	var available, total uint64
	if err := windows.GetDiskFreeSpaceEx(wide, &available, &total, nil); err != nil {
		return 0, 0, err
	}
	return int64(available), int64(total), nil
}
