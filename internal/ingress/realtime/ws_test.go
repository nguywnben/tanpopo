// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime_test

import (
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/nguywnben/tanpopo/internal/ingress/realtime"
	"github.com/nguywnben/tanpopo/internal/testkit/netguard"
	"os"
)

func TestMain(m *testing.M) { os.Exit(netguard.MustRunHermeticMain(m)) }

func TestAcceptKeyRFC6455Vector(t *testing.T) {
	// RFC 6455 §1.3 worked example.
	got := realtime.AcceptKey("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got != want {
		t.Fatalf("AcceptKey = %q, want %q", got, want)
	}
}

func pipePair(t *testing.T) (client, server *realtime.Conn) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return realtime.NewConn(a, true), realtime.NewConn(b, false)
}

func TestWSFrameRoundTripMaskedClient(t *testing.T) {
	client, server := pipePair(t)
	done := make(chan error, 1)
	go func() { done <- client.WriteMessage(1, []byte("hello realtime")) }()
	frame, err := server.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 1 || string(frame.Payload) != "hello realtime" {
		t.Fatalf("frame = %d %q", frame.Opcode, frame.Payload)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Server reply is unmasked and readable by the client side.
	go func() { done <- server.WriteMessage(2, []byte{0x01, 0x02}) }()
	frame, err = client.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 2 || len(frame.Payload) != 2 {
		t.Fatalf("reply frame = %d %v", frame.Opcode, frame.Payload)
	}
	_ = <-done
}

func TestWSUnmaskedClientFrameRejected(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	server := realtime.NewConn(b, false)
	go func() {
		// Unmasked text frame "hi": FIN|text, len 2, no mask key.
		_, _ = a.Write([]byte{0x81, 0x02, 'h', 'i'})
	}()
	_ = a.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := server.ReadMessage(); !errors.Is(err, realtime.ErrWSUnmaskedClient) {
		t.Fatalf("err = %v, want ErrWSUnmaskedClient", err)
	}
}

func TestWSOversizeFrameRejected(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	server := realtime.NewConn(b, false)
	go func() {
		// Masked binary frame declaring 70000 bytes (> 64 KiB bound).
		var hdr [10]byte
		hdr[0] = 0x82
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:], 70000)
		_, _ = a.Write(hdr[:])
		_, _ = a.Write([]byte{0, 0, 0, 0})
	}()
	if _, err := server.ReadMessage(); !errors.Is(err, realtime.ErrWSFrameTooLarge) {
		t.Fatalf("err = %v, want ErrWSFrameTooLarge", err)
	}
}

func TestWSFragmentedMessageReassembled(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	server := realtime.NewConn(b, false)
	masked := func(fin bool, op byte, payload string) []byte {
		hdr0 := op
		if fin {
			hdr0 |= 0x80
		}
		out := []byte{hdr0, 0x80 | byte(len(payload)), 0, 0, 0, 0}
		return append(out, payload...)
	}
	go func() {
		_, _ = a.Write(masked(false, 1, "hel"))
		_, _ = a.Write(masked(true, 0, "lo"))
	}()
	frame, err := server.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 1 || string(frame.Payload) != "hello" {
		t.Fatalf("frame = %d %q, want reassembled hello", frame.Opcode, frame.Payload)
	}
}

func TestWSCloseFrameSurfacesCode(t *testing.T) {
	client, server := pipePair(t)
	go func() { _ = client.WriteMessage(8, []byte{0x11, 0x59}) }() // 4441? -> use 1000 below via raw
	frame, err := server.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 8 {
		t.Fatalf("opcode = %d, want close", frame.Opcode)
	}
	if frame.CloseCode != 0x1159 {
		t.Fatalf("close code = %d", frame.CloseCode)
	}
}

func TestWSPingInterleavedInFragmentKeepsReassembly(t *testing.T) {
	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	server := realtime.NewConn(b, false)
	masked := func(fin bool, op byte, payload string) []byte {
		hdr0 := op
		if fin {
			hdr0 |= 0x80
		}
		out := []byte{hdr0, 0x80 | byte(len(payload)), 0, 0, 0, 0}
		return append(out, payload...)
	}
	go func() {
		_, _ = a.Write(masked(false, 1, "hel"))
		_, _ = a.Write(masked(true, 9, "p!")) // ping between fragments (RFC 6455 §5.4)
		_, _ = a.Write(masked(true, 0, "lo"))
	}()
	ping, err := server.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if ping.Opcode != 9 || string(ping.Payload) != "p!" {
		t.Fatalf("ping frame = %d %q", ping.Opcode, ping.Payload)
	}
	frame, err := server.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if frame.Opcode != 1 || string(frame.Payload) != "hello" {
		t.Fatalf("reassembled = %d %q, want hello after interleaved ping", frame.Opcode, frame.Payload)
	}
}
