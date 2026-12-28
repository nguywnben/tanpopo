// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http_test

import (
	"encoding/json"
	"strings"
	"testing"

	storageport "github.com/nguywnben/tanpopo/internal/storage/port"
)

// TP-IMP-0084-FINDING-001 regression (PAND-177): the staged
// authenticators must attach the authenticated Virtual Key identity
// as the request AuditActor so staging audit events carry the real
// per-request actor instead of an empty ActorID (which the
// production DB logger rejects) or the system fallback.
func TestTPIMP0081StagedAuditActorIsRequestVirtualKey(t *testing.T) {
	h := setupIngressHarness(t, 0)
	ts := tpimp0081Server(t, h)
	data := []byte("{\"custom_id\":\"a\",\"body\":{\"model\":\"acme/chat-1\",\"messages\":[]}}\n")
	code, body := tpimp0081Upload(t, h, ts.URL, data)
	if code != 200 {
		t.Fatalf("upload = %d body=%v", code, body)
	}
	fileID, _ := body["id"].(string)

	var found *storageport.AuditEvent
	for _, line := range strings.Split(strings.TrimSpace(h.audit.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var ev storageport.AuditEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.EventType == "staged_file.ready" && ev.TargetID == fileID {
			cp := ev
			found = &cp
		}
	}
	if found == nil {
		t.Fatalf("no staged_file.ready audit event for %s in sink buffer %q", fileID, h.audit.buf.String())
	}
	if found.ActorKind != "VIRTUAL_KEY" || found.ActorID != h.vkeyID {
		t.Fatalf("staged_file.ready actor = %s/%s, want VIRTUAL_KEY/%s (request vkey)", found.ActorKind, found.ActorID, h.vkeyID)
	}
}
