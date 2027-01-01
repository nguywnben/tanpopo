// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build darwin

package ops

import (
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// readPasswordNoEcho reads one line from the terminal with echo disabled,
// restoring the previous termios state before returning. Callers gate on
// stdinIsTerminal; errors fail closed to --password-stdin.
func readPasswordNoEcho(opts Options) (string, error) {
	file, ok := initStdin(opts).(*os.File)
	if !ok {
		return "", errors.New("stdin is not a terminal")
	}
	fd := int(file.Fd())
	oldState, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return "", err
	}
	newState := *oldState
	newState.Lflag &^= unix.ECHO
	newState.Lflag |= unix.ICANON | unix.ISIG
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, &newState); err != nil {
		return "", err
	}
	defer func() { _ = unix.IoctlSetTermios(fd, unix.TIOCSETA, oldState) }()
	var buf []byte
	one := make([]byte, 1)
	for {
		n, rerr := file.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				break
			}
			buf = append(buf, one[0])
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && len(buf) > 0 {
				break
			}
			return "", rerr
		}
	}
	return strings.TrimRight(string(buf), "\r"), nil
}
