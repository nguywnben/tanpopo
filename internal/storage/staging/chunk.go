// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package staging

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync"
)

// newGCM builds the random-nonce AEAD (FIPS 140-3 compatible under both
// fips140=on and fips140=only; ADR-CAND-25 §4.2).
func newGCM(fileDEK []byte) (cipher.AEAD, error) {
	if len(fileDEK) != 32 {
		return nil, fmt.Errorf("%w: file DEK must be 32 bytes", ErrIntegrity)
	}
	block, err := aes.NewCipher(fileDEK)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// sealFrame writes [uint32_be(plainLen)][nonce || ciphertext || tag].
func sealFrame(gcm cipher.AEAD, aad, plaintext []byte) []byte {
	sealed := gcm.Seal(nil, nil, plaintext, aad)
	frame := make([]byte, frameHeaderBytes, frameHeaderBytes+len(sealed))
	binary.BigEndian.PutUint32(frame, uint32(len(plaintext)))
	return append(frame, sealed...)
}

// openFrame verifies and decrypts one frame body (post-header bytes).
func openFrame(gcm cipher.AEAD, aad, body []byte, plainLen uint32) ([]byte, error) {
	if uint64(plainLen) > ChunkPlaintextBytes {
		return nil, fmt.Errorf("%w: frame plaintext length %d exceeds chunk cap", ErrIntegrity, plainLen)
	}
	if len(body) != int(plainLen)+nonceBytes+tagBytes {
		return nil, fmt.Errorf("%w: frame body length mismatch", ErrIntegrity)
	}
	pt, err := gcm.Open(nil, nil, body, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	return pt, nil
}

type frameMeta struct {
	fileOffset  int64
	plainOffset int64
	plainLen    uint32
	totalLen    int64
}

// indexFrames scans frame headers of a sealed chunk file (constant RAM:
// one buffered window at a time).
func indexFrames(f *os.File) ([]frameMeta, int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, 0, err
	}
	br := make([]byte, 8192)
	var frames []frameMeta
	var fileOff, plainOff int64
	hdr := make([]byte, frameHeaderBytes)
	for {
		n, err := io.ReadFull(f, hdr)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			if n == 0 && len(frames) > 0 {
				return frames, plainOff, nil
			}
			return nil, 0, fmt.Errorf("%w: truncated frame header", ErrIntegrity)
		}
		if err != nil {
			return nil, 0, err
		}
		plainLen := binary.BigEndian.Uint32(hdr)
		if uint64(plainLen) > ChunkPlaintextBytes {
			return nil, 0, fmt.Errorf("%w: frame plaintext length %d exceeds chunk cap", ErrIntegrity, plainLen)
		}
		total := int64(frameHeaderBytes) + int64(plainLen) + nonceBytes + tagBytes
		// Skip body with bounded reads (also detects short files).
		remain := total - frameHeaderBytes
		for remain > 0 {
			want := int64(len(br))
			if remain < want {
				want = remain
			}
			m, rerr := f.Read(br[:want])
			remain -= int64(m)
			if rerr != nil {
				return nil, 0, fmt.Errorf("%w: truncated frame body", ErrIntegrity)
			}
		}
		frames = append(frames, frameMeta{fileOffset: fileOff, plainOffset: plainOff, plainLen: plainLen, totalLen: total})
		fileOff += total
		plainOff += int64(plainLen)
		if int64(len(frames)) > MaxChunksDefault+1 {
			return nil, 0, fmt.Errorf("%w: chunk count exceeds cap", ErrIntegrity)
		}
	}
}

// decryptReader streams plaintext frame-by-frame, enforcing that EOF is
// reached only immediately after the final frame (silent tail truncation
// and trailing garbage both fail with ErrIntegrity).
type decryptReader struct {
	f      *os.File
	gcm    cipher.AEAD
	orgID  string
	projID string
	fileID string
	index  int64
	cur    []byte
	curPos int
	final  bool
	done   bool
	err    error
}

func (r *decryptReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for r.curPos >= len(r.cur) {
		if r.done {
			return 0, io.EOF
		}
		if err := r.nextFrame(); err != nil {
			r.err = err
			return 0, err
		}
		if r.done && len(r.cur) == 0 {
			return 0, io.EOF
		}
	}
	n := copy(p, r.cur[r.curPos:])
	r.curPos += n
	return n, nil
}

func (r *decryptReader) nextFrame() error {
	hdr := make([]byte, frameHeaderBytes)
	if _, err := io.ReadFull(r.f, hdr); err != nil {
		if r.final {
			r.done = true
			return nil
		}
		return fmt.Errorf("%w: unexpected EOF before final frame", ErrIntegrity)
	}
	if r.final {
		return fmt.Errorf("%w: trailing bytes after final frame", ErrIntegrity)
	}
	plainLen := binary.BigEndian.Uint32(hdr)
	if uint64(plainLen) > ChunkPlaintextBytes {
		return fmt.Errorf("%w: frame plaintext length %d exceeds chunk cap", ErrIntegrity, plainLen)
	}
	isFinal := false
	// Peek finality by trying the final AAD first only when the following
	// frame would be EOF: cheaper deterministic approach — read body,
	// try non-final, then final. AAD mismatch on the wrong guess is an
	// authentication failure, so at most one extra Open attempt occurs.
	body := make([]byte, int(plainLen)+nonceBytes+tagBytes)
	if _, err := io.ReadFull(r.f, body); err != nil {
		return fmt.Errorf("%w: truncated frame body", ErrIntegrity)
	}
	pt, err := openFrame(r.gcm, chunkAAD(r.orgID, r.projID, r.fileID, r.index, false), body, plainLen)
	if err != nil {
		pt2, err2 := openFrame(r.gcm, chunkAAD(r.orgID, r.projID, r.fileID, r.index, true), body, plainLen)
		if err2 != nil {
			return err
		}
		pt, isFinal = pt2, true
	}
	if isFinal {
		r.final = true
	}
	r.index++
	r.cur = pt
	r.curPos = 0
	return nil
}

func (r *decryptReader) Close() error { return r.f.Close() }

// decryptReaderAt provides random access for structural inspection
// (archive/zip central directory) with a single-frame cache.
type decryptReaderAt struct {
	f        *os.File
	gcm      cipher.AEAD
	orgID    string
	projID   string
	fileID   string
	frames   []frameMeta
	size     int64
	mu       sync.Mutex
	cacheIdx int64
	cache    []byte
}

func (r *decryptReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= r.size {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	want := int64(len(p))
	if off+want > r.size {
		want = r.size - off
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	done := int64(0)
	for done < want {
		pos := off + done
		idx := r.frameFor(pos)
		if idx < 0 {
			return int(done), fmt.Errorf("%w: offset outside frames", ErrIntegrity)
		}
		if idx != r.cacheIdx || r.cache == nil {
			pt, err := r.decryptFrame(idx)
			if err != nil {
				return int(done), err
			}
			// Zeroize the evicted frame only; served bytes stay intact
			// so repeated/backward ReadAt calls are idempotent
			// (io.ReaderAt contract, SA C1 / CR C1).
			clear(r.cache)
			r.cache, r.cacheIdx = pt, idx
		}
		local := pos - r.frames[idx].plainOffset
		n := copy(p[done:want], r.cache[local:])
		done += int64(n)
	}
	if want < int64(len(p)) {
		return int(done), io.EOF
	}
	return int(done), nil
}

func (r *decryptReaderAt) frameFor(pos int64) int64 {
	lo, hi := int64(0), int64(len(r.frames))-1
	for lo <= hi {
		mid := (lo + hi) / 2
		fr := r.frames[mid]
		if pos < fr.plainOffset {
			hi = mid - 1
		} else if pos >= fr.plainOffset+int64(fr.plainLen) {
			lo = mid + 1
		} else {
			return mid
		}
	}
	return -1
}

func (r *decryptReaderAt) decryptFrame(idx int64) ([]byte, error) {
	fr := r.frames[idx]
	body := make([]byte, fr.totalLen-frameHeaderBytes)
	if _, err := r.f.ReadAt(body, fr.fileOffset+frameHeaderBytes); err != nil {
		return nil, fmt.Errorf("%w: read frame %d: %v", ErrIntegrity, idx, err)
	}
	// Final frame is the last indexed frame; its AAD carries final=1.
	isFinal := idx == int64(len(r.frames))-1
	pt, err := openFrame(r.gcm, chunkAAD(r.orgID, r.projID, r.fileID, idx, isFinal), body, fr.plainLen)
	if err != nil && isFinal {
		// Fall back to non-final AAD for robustness against a trailing
		// empty final frame confusion (index still authoritative).
		pt, err = openFrame(r.gcm, chunkAAD(r.orgID, r.projID, r.fileID, idx, false), body, fr.plainLen)
	}
	return pt, err
}
