// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
)

// TextScanner inspects one outbound text payload pre-egress
// (BRULE-026). A non-nil error blocks the frame: nothing forwards.
type TextScanner interface {
	ScanText(ctx context.Context, data []byte) error
}

// UpstreamDialer opens the upstream leg for a governed session. It
// must dial exclusively through SSRF-guarded transport with blind-
// host credential brokering in production wiring; the returned Conn
// speaks RFC 6455 to the provider (OpenAI/Gemini Live/vLLM class).
// A nil dialer fails the upgrade closed (ErrUpstreamUnwired).
type UpstreamDialer interface {
	DialUpstream(ctx context.Context, scope Scope, sess *SessionRecord) (*Conn, error)
}

// AudioEstimator converts one binary audio frame into metered
// millis. Nil estimator meters zero millis (frame counts still
// tracked); production wiring supplies the codec-aware estimator.
type AudioEstimator func(payload []byte) (millis int64)

// ProxyConfig binds one governed pump run.
type ProxyConfig struct {
	Downstream *Conn
	Upstream   *Conn
	Scanner    TextScanner // nil = no in-boundary text DLP wired (frames forward unscanned only when policy allows; see handler admission)
	Estimator  AudioEstimator
	// Locked fields: when non-empty, client control frames attempting
	// to set them to different values are rejected pre-egress.
	LockedModel        string
	LockedInstructions string
	LockedTools        []string // nil = tools unlocked; non-nil (incl. empty) = locked set
	// OnViolation is invoked for each blocked downstream frame.
	OnViolation func(reason string)
	// OnAudio is invoked per metered audio frame direction.
	OnAudio func(inputMillis, outputMillis int64)
}

// PumpStats summarizes a finished governed pump run. Both pump
// goroutines update it concurrently; all access goes through mu.
type PumpStats struct {
	mu                sync.Mutex
	AudioInputMillis  int64
	AudioOutputMillis int64
	TextFramesIn      int64
	TextFramesOut     int64
	BinaryFramesIn    int64
	BinaryFramesOut   int64
	BlockedFrames     int64
	CloseCode         int
	CloseReason       string
}

func (s *PumpStats) addAudioIn(ms int64) {
	s.mu.Lock()
	s.AudioInputMillis += ms
	s.mu.Unlock()
}

func (s *PumpStats) addAudioOut(ms int64) {
	s.mu.Lock()
	s.AudioOutputMillis += ms
	s.mu.Unlock()
}

func (s *PumpStats) setClose(code int, reason string, onlyIfUnset bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if onlyIfUnset && s.CloseCode != 0 {
		return
	}
	s.CloseCode = code
	s.CloseReason = reason
}

// Pump runs the GOVERNED_BIDI_PROXY frame pipeline until either side
// closes, the context ends, or the registry severs the downstream
// conn. Downstream text/control frames are validated synchronously
// before one byte forwards upstream; upstream text is forwarded
// with UTF-8 rune-safe holdback of trailing partial sequences.
func Pump(ctx context.Context, cfg ProxyConfig) (*PumpStats, error) {
	if cfg.Downstream == nil || cfg.Upstream == nil {
		return nil, ErrInvalidInput
	}
	stats := &PumpStats{}
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			_ = cfg.Downstream.Close()
			_ = cfg.Upstream.Close()
		})
	}
	defer closeBoth()

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		errCh <- pumpDownstream(ctx, cfg, stats, closeBoth)
	}()
	go func() {
		defer wg.Done()
		errCh <- pumpUpstream(ctx, cfg, stats, closeBoth)
	}()
	go func() {
		wg.Wait()
		close(errCh)
	}()
	go func() {
		<-ctx.Done()
		closeBoth()
	}()

	var firstErr error
	for err := range errCh {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return stats, firstErr
}

func (cfg ProxyConfig) violate(stats *PumpStats, reason string) {
	stats.mu.Lock()
	stats.BlockedFrames++
	stats.mu.Unlock()
	if cfg.OnViolation != nil {
		cfg.OnViolation(reason)
	}
	_ = cfg.Downstream.WriteMessage(1, []byte(errorFrameJSON(reason)))
}

func errorFrameJSON(reason string) string {
	b, _ := json.Marshal(map[string]any{
		"type":    "error",
		"code":    "realtime_frame_rejected",
		"message": reason,
	})
	return string(b)
}

// lockedMutation reports whether a client control payload attempts
// to override a locked field. Returns the field name when blocked.
func lockedMutation(cfg ProxyConfig, payload []byte) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil {
		return "" // non-JSON text: DLP scanner still applies
	}
	// session.update nests fields under "session" for OpenAI-style
	// clients; check both top level and the nested object.
	candidates := []map[string]json.RawMessage{obj}
	for _, nestKey := range []string{"session", "setup", "config"} {
		if raw, ok := obj[nestKey]; ok {
			var nested map[string]json.RawMessage
			if json.Unmarshal(raw, &nested) == nil {
				candidates = append(candidates, nested)
			}
		}
	}
	// Any frame carrying a locked field is treated as a control
	// attempt regardless of its type label (fail closed).
	for _, c := range candidates {
		if cfg.LockedModel != "" {
			if v, ok := getStr2(c, "model"); ok && v != cfg.LockedModel {
				return "model"
			}
		}
		if cfg.LockedInstructions != "" {
			if v, ok := getStr2(c, "instructions"); ok && v != cfg.LockedInstructions {
				return "instructions"
			}
		}
		if cfg.LockedTools != nil {
			if raw, ok := c["tools"]; ok {
				if !toolsEqual(raw, cfg.LockedTools) {
					return "tools"
				}
			}
		}
	}
	return ""
}

func getStr2(m map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := m[key]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", true
	}
	return s, true
}

func toolsEqual(raw json.RawMessage, locked []string) bool {
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil {
		return false
	}
	if len(arr) != len(locked) {
		return false
	}
	seen := map[string]bool{}
	for _, item := range arr {
		var obj map[string]json.RawMessage
		var name string
		if json.Unmarshal(item, &obj) == nil {
			if n, ok := getStr2(obj, "name"); ok {
				name = n
			}
		} else if json.Unmarshal(item, &name) != nil {
			return false
		}
		seen[name] = true
	}
	for _, want := range locked {
		if !seen[want] {
			return false
		}
	}
	return true
}

func pumpDownstream(ctx context.Context, cfg ProxyConfig, stats *PumpStats, closeBoth func()) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		frame, err := cfg.Downstream.ReadMessage()
		if err != nil {
			return err
		}
		switch frame.Opcode {
		case 8:
			stats.setClose(frame.CloseCode, frame.Reason, false)
			_ = cfg.Upstream.WriteMessage(8, frame.Payload)
			closeBoth()
			return nil
		case 9: // ping -> pong upstream not required; answer downstream
			_ = cfg.Downstream.WriteMessage(10, frame.Payload)
		case 10:
			// pong: ignore
		case 1: // text / control
			stats.mu.Lock()
			stats.TextFramesIn++
			stats.mu.Unlock()
			if field := lockedMutation(cfg, frame.Payload); field != "" {
				cfg.violate(stats, "session mutation of locked field "+field+" rejected")
				continue
			}
			if cfg.Scanner != nil {
				if serr := cfg.Scanner.ScanText(ctx, frame.Payload); serr != nil {
					cfg.violate(stats, "text frame blocked by pre-egress DLP")
					continue
				}
			}
			if err := cfg.Upstream.WriteMessage(1, frame.Payload); err != nil {
				return err
			}
		case 2: // binary audio in
			stats.mu.Lock()
			stats.BinaryFramesIn++
			stats.mu.Unlock()
			ms := int64(0)
			if cfg.Estimator != nil {
				ms = cfg.Estimator(frame.Payload)
			}
			if ms > 0 {
				stats.addAudioIn(ms)
				if cfg.OnAudio != nil {
					cfg.OnAudio(ms, 0)
				}
			}
			if err := cfg.Upstream.WriteMessage(2, frame.Payload); err != nil {
				return err
			}
		}
	}
}

func pumpUpstream(ctx context.Context, cfg ProxyConfig, stats *PumpStats, closeBoth func()) error {
	var hold []byte
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		frame, err := cfg.Upstream.ReadMessage()
		if err != nil {
			return err
		}
		switch frame.Opcode {
		case 8:
			stats.setClose(frame.CloseCode, frame.Reason, true)
			_ = cfg.Downstream.WriteMessage(8, frame.Payload)
			closeBoth()
			return nil
		case 9:
			_ = cfg.Upstream.WriteMessage(10, frame.Payload)
		case 10:
		case 1: // text/transcript with rune-safe holdback
			stats.mu.Lock()
			stats.TextFramesOut++
			stats.mu.Unlock()
			payload := append(append([]byte{}, hold...), frame.Payload...)
			tail := utf8TailLen(payload)
			hold = append([]byte{}, payload[len(payload)-tail:]...)
			send := payload[:len(payload)-tail]
			if len(send) > 0 {
				if err := cfg.Downstream.WriteMessage(1, send); err != nil {
					return err
				}
			}
		case 2: // binary audio out
			stats.mu.Lock()
			stats.BinaryFramesOut++
			stats.mu.Unlock()
			ms := int64(0)
			if cfg.Estimator != nil {
				ms = cfg.Estimator(frame.Payload)
			}
			if ms > 0 {
				stats.addAudioOut(ms)
				if cfg.OnAudio != nil {
					cfg.OnAudio(0, ms)
				}
			}
			if err := cfg.Downstream.WriteMessage(2, frame.Payload); err != nil {
				return err
			}
		}
	}
}

var errPumpClosed = errors.New("realtime: pump closed")
