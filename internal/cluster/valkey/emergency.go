// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package valkey

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// EmergencyChannel is the cluster-wide containment broadcast channel
// (TP-IMP-0053/FND-008, BR-058-02). Publishing happens immediately after
// the containment transaction commits; peer pods also converge through
// the DB-epoch fallback (snapshot watcher + kill-switch RefreshFromDB),
// so a lost broadcast degrades to the poll cadence, never to incorrect
// state.
const EmergencyChannel = "tanpopo:emergency:v1"

// EmergencyAction values for EmergencyMessage.Action.
const (
	EmergencyActionTrigger = "TRIGGER"
	EmergencyActionClear   = "CLEAR"
)

// EmergencyMessage is the JSON payload published on EmergencyChannel.
type EmergencyMessage struct {
	Action        string `json:"action"`
	KillSwitchID  string `json:"kill_switch_id"`
	Level         string `json:"level"`
	TargetID      string `json:"target_id"`
	OrgID         string `json:"org_id,omitempty"`
	TriggeredAtMs int64  `json:"triggered_at_ms,omitempty"`
}

func (m EmergencyMessage) validate() error {
	if m.Action != EmergencyActionTrigger && m.Action != EmergencyActionClear {
		return fmt.Errorf("%w: emergency action %q is invalid", ErrInvalidKeyComponent, m.Action)
	}
	if strings.TrimSpace(m.KillSwitchID) == "" || strings.TrimSpace(m.Level) == "" || strings.TrimSpace(m.TargetID) == "" {
		return fmt.Errorf("%w: emergency message requires kill_switch_id, level, and target_id", ErrInvalidKeyComponent)
	}
	return nil
}

// PublishEmergency broadcasts one containment event to all cluster pods.
func PublishEmergency(ctx context.Context, c *Client, m EmergencyMessage) error {
	if c == nil {
		return fmt.Errorf("%w: nil Valkey client", ErrInvalidKeyComponent)
	}
	if err := m.validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("valkey: marshal emergency message: %w", err)
	}
	return c.Publish(ctx, EmergencyChannel, string(payload))
}

// SubscribeEmergency streams containment events until ctx is canceled.
// Malformed payloads are dropped (fail-closed to the DB-epoch fallback):
// a peer must never sever streams from an unparseable broadcast.
func SubscribeEmergency(ctx context.Context, c *Client, handler func(EmergencyMessage)) error {
	if c == nil || handler == nil {
		return fmt.Errorf("%w: nil client or handler", ErrInvalidKeyComponent)
	}
	return c.Subscribe(ctx, EmergencyChannel, func(payload string) {
		var m EmergencyMessage
		if err := json.Unmarshal([]byte(payload), &m); err != nil {
			return
		}
		if err := m.validate(); err != nil {
			return
		}
		handler(m)
	})
}
