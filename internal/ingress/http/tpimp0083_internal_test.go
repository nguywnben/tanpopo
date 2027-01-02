// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package http

import (
	"testing"

	"github.com/nguywnben/tanpopo/internal/ingress/media"
)

func TestModalityGrantsForRoutes(t *testing.T) {
	// Wildcard key: every independent grant present.
	all := modalityGrantsForRoutes([]string{"*"})
	for _, g := range media.AllGrants {
		if !all[g] {
			t.Errorf("wildcard missing grant %s", g)
		}
	}
	// Transcription-only key (AC-128-05 shape): only the STT grant.
	stt := modalityGrantsForRoutes([]string{"/v1/audio/transcriptions"})
	if !stt[media.GrantAudioTranscription] {
		t.Error("transcription route must grant audio_transcription_stt")
	}
	for _, g := range []string{
		media.GrantImageGeneration, media.GrantImageEdit, media.GrantVideoGeneration,
		media.GrantAudioSpeechTTS, media.GrantDocumentOCR,
	} {
		if stt[g] {
			t.Errorf("transcription-only key unexpectedly granted %s", g)
		}
	}
	// Translations share the transcription grant.
	tr := modalityGrantsForRoutes([]string{"/v1/audio/translations"})
	if !tr[media.GrantAudioTranscription] {
		t.Error("translations route must grant audio_transcription_stt")
	}
	// Empty allowlist fails closed: no grants.
	none := modalityGrantsForRoutes(nil)
	for _, g := range media.AllGrants {
		if none[g] {
			t.Errorf("empty allowlist granted %s (must fail closed)", g)
		}
	}
	// /v1/* wildcard admits every media route.
	v1 := modalityGrantsForRoutes([]string{"/v1/*"})
	for _, g := range media.AllGrants {
		if !v1[g] {
			t.Errorf("/v1/* missing grant %s", g)
		}
	}
}
