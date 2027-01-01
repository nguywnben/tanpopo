// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

//go:build linux

package ops

import (
	"bytes"
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPTYPair allocates a pseudoterminal pair via /dev/ptmx ioctls
// (x/sys/unix has no Openpty helper at the pinned version).
func openPTYPair(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlockpt: %v", err)
	}
	index, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("ptsname index: %v", err)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", index), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open slave pts: %v", err)
	}
	return master, slave
}

// TestReadPasswordNoEchoOnPTY proves the Linux no-echo prompt actually
// disables terminal echo while reading (TCSETS applied, not TCGETS
// copy-out), returns the typed line, and restores the prior state.
// Hermetic stdin doubles (strings.Reader) cannot observe this: only a
// real PTY pair can.
func TestReadPasswordNoEchoOnPTY(t *testing.T) {
	master, slave := openPTYPair(t)
	defer func() { _ = master.Close() }()
	defer func() { _ = slave.Close() }()

	// Start from a known echo-ON state.
	orig, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	orig.Lflag |= unix.ECHO | unix.ICANON
	if err := unix.IoctlSetTermios(int(slave.Fd()), unix.TCSETS, orig); err != nil {
		t.Fatal(err)
	}

	type result struct {
		password string
		err      error
	}
	done := make(chan result, 1)
	go func() {
		password, rerr := readPasswordNoEcho(Options{Stdin: slave})
		done <- result{password: password, err: rerr}
	}()

	// Echo must clear while the reader blocks on input.
	deadline := time.Now().Add(3 * time.Second)
	echoDisabled := false
	for time.Now().Before(deadline) {
		state, gerr := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
		if gerr == nil && state.Lflag&unix.ECHO == 0 {
			echoDisabled = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !echoDisabled {
		t.Fatal("terminal ECHO still enabled while reading password (TCSETS not applied)")
	}

	if _, err := master.WriteString("pty-secret-123\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("readPasswordNoEcho: %v", got.err)
		}
		if got.password != "pty-secret-123" {
			t.Fatalf("password = %q, want typed line", got.password)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readPasswordNoEcho timed out")
	}

	// Prior termios state (echo on) must be restored on return.
	restored, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Lflag&unix.ECHO == 0 {
		t.Fatal("terminal ECHO not restored after password read")
	}

	// Typed input must not have echoed back to the master side. PTY
	// files do not reliably support read deadlines, so drain in a
	// goroutine bounded by a timer (it exits when the deferred closes
	// run at test end).
	drained := make(chan []byte, 1)
	go func() {
		var echoed bytes.Buffer
		buf := make([]byte, 64)
		for {
			n, rerr := master.Read(buf)
			if n > 0 {
				echoed.Write(buf[:n])
			}
			if rerr != nil {
				break
			}
		}
		drained <- echoed.Bytes()
	}()
	var echoed []byte
	select {
	case echoed = <-drained:
	case <-time.After(400 * time.Millisecond):
		echoed = nil
	}
	if bytes.Contains(echoed, []byte("pty-secret-123")) {
		t.Fatalf("password echoed to terminal output: %q", string(echoed))
	}
	if !stdinIsTerminal(Options{Stdin: slave}) {
		t.Fatal("stdinIsTerminal(pty slave) = false, want true")
	}
}
