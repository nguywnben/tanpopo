// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package notification

import (
	"strings"
	"testing"
)

func TestAgentProfileCatalogCoversRequiredTools(t *testing.T) {
	for _, id := range []string{"claude-code", "cursor", "cline", "zed", "github-actions"} {
		profile, ok := AgentProfileByID(id)
		if !ok {
			t.Fatalf("missing verified profile %q", id)
		}
		if !profile.WIF && profile.EnvVar == "" {
			t.Fatalf("profile %q needs env var or WIF mode", id)
		}
	}
	// DEC-004: every shipped snippet must pass the compliance guard.
	for _, profile := range DefaultAgentProfiles() {
		snippet, err := RenderAgentSnippet(profile, "https://ai.acme.corp", "vk_tp_TESTKEY")
		if err != nil {
			t.Fatalf("render %s: %v", profile.ID, err)
		}
		if err := ValidateDEC004(snippet); err != nil {
			t.Fatalf("profile %s violates DEC-004: %v\n%s", profile.ID, err, snippet)
		}
	}
}

func TestClaudeCodeSnippetUsesNativeMessagesBase(t *testing.T) {
	profile, _ := AgentProfileByID("claude-code")
	snippet, err := RenderAgentSnippet(profile, "https://ai.acme.corp", "vk_tp_TESTKEY")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snippet, "ANTHROPIC_BASE_URL=https://ai.acme.corp") {
		t.Fatalf("claude-code base URL missing:\n%s", snippet)
	}
	if !strings.Contains(snippet, "ANTHROPIC_AUTH_TOKEN") {
		t.Fatalf("claude-code auth token env missing:\n%s", snippet)
	}
}

func TestGitHubActionsSnippetIsSecretless(t *testing.T) {
	profile, _ := AgentProfileByID("github-actions")
	snippet, err := RenderAgentSnippet(profile, "https://ai.acme.corp", "vk_tp_TESTKEY")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snippet, "vk_tp_TESTKEY") {
		t.Fatalf("WIF snippet must never embed a long-lived key:\n%s", snippet)
	}
	if !strings.Contains(snippet, "/v1/sts/token") {
		t.Fatalf("WIF exchange missing:\n%s", snippet)
	}
}

func TestDEC004GuardRejectsConsumerCookieAuth(t *testing.T) {
	bad := "export OPENAI_BASE_URL=https://chatgpt.com\nCookie: session_key=abc123\n"
	if err := ValidateDEC004(bad); err == nil {
		t.Fatalf("consumer cookie auth must be rejected (BRULE-003)")
	}
}

func TestAgentDoctorFindings(t *testing.T) {
	findings := DoctorConfig(DoctorInput{
		BaseURL: "https://ai.acme.corp/v1/v1",
		Files:   map[string]string{".claude/settings.json": `{"env":{"ANTHROPIC_BASE_URL":"https://ai.acme.corp/v1/v1"}}`},
	})
	hasDoubleV1 := false
	for _, f := range findings {
		if f.Code == "trailing_v1v1" && f.Severity == "error" {
			hasDoubleV1 = true
		}
	}
	if !hasDoubleV1 {
		t.Fatalf("doctor must flag trailing /v1/v1: %+v", findings)
	}
	findings = DoctorConfig(DoctorInput{
		BaseURL:   "https://ai.acme.corp",
		HasAPIKey: true,
		Files:     map[string]string{"config": "Cookie: session=xyz"},
	})
	hasConsumer := false
	for _, f := range findings {
		if f.Code == "consumer_auth" {
			hasConsumer = true
		}
	}
	if !hasConsumer {
		t.Fatalf("doctor must flag consumer cookie auth: %+v", findings)
	}
	findings = DoctorConfig(DoctorInput{
		BaseURL:   "https://ai.acme.corp",
		HasAPIKey: true,
		Files:     map[string]string{"config": "ANTHROPIC_BASE_URL=https://ai.acme.corp"},
	})
	for _, f := range findings {
		if f.Severity == "error" {
			t.Fatalf("healthy config must have no errors: %+v", findings)
		}
	}
}
