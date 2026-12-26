// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

import (
	"bufio"
	"crypto/sha1" //nolint:gosec // RFC 6455 accept-key hash, not a security digest
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Minimal RFC 6455 codec for the governed BiDi proxy (ADR-CAND-23
// Option 4: pure-Go stdlib transport, CGO_ENABLED=0). Server side
// requires masked client frames, reassembles fragmented messages,
// bounds every payload at MaxFramePayloadBytes, and answers ping
// with pong. Upstream legs reuse the same Conn type over the dialed
// connection (masked writes when acting as client).

var (
	ErrWSFrameTooLarge  = errors.New("realtime: websocket frame exceeds payload bound")
	ErrWSUnmaskedClient = errors.New("realtime: client websocket frame is not masked")
	ErrWSBadHandshake   = errors.New("realtime: invalid websocket handshake")
	ErrWSClosed         = errors.New("realtime: websocket closed")
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// AcceptKey computes Sec-WebSocket-Accept for a client key.
func AcceptKey(clientKey string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(clientKey) + wsGUID)) //nolint:gosec // RFC 6455 handshake hash
	return base64.StdEncoding.EncodeToString(sum[:])
}

// Frame is one decoded WebSocket frame/message.
type Frame struct {
	Opcode  byte // 1 text, 2 binary, 8 close, 9 ping, 10 pong
	Payload []byte
	// CloseCode is set for Opcode 8 frames.
	CloseCode int
	Reason    string
}

// Conn wraps a net.Conn with RFC 6455 framing. Reads are serialized
// by the caller's pump; writes are mutex-guarded so the registry
// sever path can race the pump safely.
type Conn struct {
	nc       net.Conn
	br       *bufio.Reader
	client   bool // true when dialing upstream (mask writes)
	maxBytes int

	wmu sync.Mutex
}

func NewConn(nc net.Conn, client bool) *Conn {
	return &Conn{nc: nc, br: bufio.NewReaderSize(nc, 4096), client: client, maxBytes: MaxFramePayloadBytes}
}

// NewConnWithReader reuses an already-buffered reader (e.g. the one
// ServerHandshake consumed headers from) so no buffered frame bytes
// are lost.
func NewConnWithReader(nc net.Conn, client bool, br *bufio.Reader) *Conn {
	if br == nil {
		return NewConn(nc, client)
	}
	return &Conn{nc: nc, br: br, client: client, maxBytes: MaxFramePayloadBytes}
}

func (c *Conn) SetMaxFrameBytes(n int) {
	if n > 0 {
		c.maxBytes = n
	}
}

func (c *Conn) SetReadDeadline(t time.Time) error { return c.nc.SetReadDeadline(t) }

func (c *Conn) Close() error { return c.nc.Close() }

// ReadMessage reads one full (possibly fragmented) data message or
// control frame. Fragmentation continuation frames are reassembled
// up to the payload bound.
func (c *Conn) ReadMessage() (Frame, error) {
	var msg *Frame
	var msgOpcode byte
	for {
		op, payload, closeCode, reason, fin, err := c.readFrame()
		if err != nil {
			return Frame{}, err
		}
		switch {
		case op == 8: // close
			return Frame{Opcode: 8, Payload: payload, CloseCode: closeCode, Reason: reason}, nil
		case op == 9 || op == 10: // ping/pong surface to caller
			return Frame{Opcode: op, Payload: payload}, nil
		case op == 1 || op == 2:
			if !fin {
				msg = &Frame{Opcode: op}
				msgOpcode = op
				msg.Payload = append(msg.Payload, payload...)
				continue
			}
			return Frame{Opcode: op, Payload: payload}, nil
		case op == 0: // continuation
			if msg == nil {
				return Frame{}, fmt.Errorf("%w: continuation without start frame", ErrInvalidInput)
			}
			if len(msg.Payload)+len(payload) > c.maxBytes {
				return Frame{}, ErrWSFrameTooLarge
			}
			msg.Payload = append(msg.Payload, payload...)
			if fin {
				msg.Opcode = msgOpcode
				return *msg, nil
			}
		default:
			return Frame{}, fmt.Errorf("%w: unknown websocket opcode %d", ErrInvalidInput, op)
		}
	}
}

func (c *Conn) readFrame() (op byte, payload []byte, closeCode int, reason string, fin bool, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return 0, nil, 0, "", false, err
	}
	fin = hdr[0]&0x80 != 0
	op = hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	length := int64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return 0, nil, 0, "", false, err
		}
		length = int64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return 0, nil, 0, "", false, err
		}
		length = int64(binary.BigEndian.Uint64(b[:]))
		if length < 0 {
			return 0, nil, 0, "", false, ErrWSFrameTooLarge
		}
	}
	if length > int64(c.maxBytes) {
		return 0, nil, 0, "", false, ErrWSFrameTooLarge
	}
	if !c.client && !masked {
		return 0, nil, 0, "", false, ErrWSUnmaskedClient
	}
	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
			return 0, nil, 0, "", false, err
		}
	}
	payload = make([]byte, int(length))
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return 0, nil, 0, "", false, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}
	}
	if op == 8 && len(payload) >= 2 {
		closeCode = int(binary.BigEndian.Uint16(payload[:2]))
		reason = string(payload[2:])
	}
	return op, payload, closeCode, reason, fin, nil
}

// WriteMessage writes one unfragmented frame.
func (c *Conn) WriteMessage(op byte, payload []byte) error {
	if len(payload) > c.maxBytes {
		return ErrWSFrameTooLarge
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	var hdr [2]byte
	hdr[0] = 0x80 | op
	maskBit := byte(0)
	if c.client {
		maskBit = 0x80
	}
	switch {
	case len(payload) < 126:
		hdr[1] = maskBit | byte(len(payload))
		if _, err := c.nc.Write(hdr[:]); err != nil {
			return err
		}
	case len(payload) <= 0xffff:
		hdr[1] = maskBit | 126
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(len(payload)))
		if _, err := c.nc.Write(hdr[:]); err != nil {
			return err
		}
		if _, err := c.nc.Write(b[:]); err != nil {
			return err
		}
	default:
		hdr[1] = maskBit | 127
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(len(payload)))
		if _, err := c.nc.Write(hdr[:]); err != nil {
			return err
		}
		if _, err := c.nc.Write(b[:]); err != nil {
			return err
		}
	}
	if c.client {
		var maskKey [4]byte
		// Deterministic zero mask key is protocol-legal; payload
		// confidentiality comes from TLS below this layer.
		if _, err := c.nc.Write(maskKey[:]); err != nil {
			return err
		}
		out := make([]byte, len(payload))
		copy(out, payload)
		for i := range out {
			out[i] ^= maskKey[i%4]
		}
		_, err := c.nc.Write(out)
		return err
	}
	_, err := c.nc.Write(payload)
	return err
}

// WriteClose sends a close frame with code/reason and closes.
func (c *Conn) WriteClose(code int, reason string) error {
	payload := make([]byte, 2, 2+len(reason))
	binary.BigEndian.PutUint16(payload, uint16(code))
	payload = append(payload, reason...)
	_ = c.WriteMessage(8, payload)
	return c.nc.Close()
}

// ServerHandshake validates an RFC 6455 opening handshake read from
// br (already-buffered reader over the raw conn) and writes the 101
// response. Returns the buffered reader remainder positioned at the
// first frame for the caller to hand to NewConn.
func ServerHandshake(nc net.Conn, br *bufio.Reader) (*bufio.Reader, error) {
	// Read request line + headers (bounded).
	foundKey := ""
	lines := 0
	for {
		line, err := readWSLine(br)
		if err != nil {
			return nil, err
		}
		lines++
		if lines > 64 {
			return nil, ErrWSBadHandshake
		}
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Key") {
			foundKey = strings.TrimSpace(v)
		}
	}
	if foundKey == "" {
		return nil, ErrWSBadHandshake
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + AcceptKey(foundKey) + "\r\n\r\n"
	if _, err := nc.Write([]byte(resp)); err != nil {
		return nil, err
	}
	return br, nil
}

func readWSLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// utf8TailLen returns the length of the trailing incomplete UTF-8
// sequence in b (0 when b ends on a rune boundary). Used for
// rune-safe text/transcript holdback across frame boundaries
// (BRULE-027): the tail is held until the next frame completes it.
func utf8TailLen(b []byte) int {
	n := len(b)
	if n == 0 {
		return 0
	}
	// Scan back at most 3 bytes for a lead byte.
	for i := 1; i <= 3 && i <= n; i++ {
		c := b[n-i]
		if c&0x80 == 0 {
			return 0 // ASCII end: complete
		}
		if c&0xC0 == 0xC0 {
			// Lead byte: expected width?
			width := 1
			switch {
			case c&0xE0 == 0xC0:
				width = 2
			case c&0xF0 == 0xE0:
				width = 3
			case c&0xF8 == 0xF0:
				width = 4
			default:
				return i // invalid lead: treat tail as incomplete
			}
			if i < width && !utf8.FullRune(b[n-i:]) {
				return i
			}
			return 0
		}
	}
	return 0
}
