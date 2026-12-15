package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Saving through the panel replaces the chat session even if 8111 stays selected.
// Disable polling to exercise only local UI state, without any network requests.
func TestPanelSwitchTranslationEngine(t *testing.T) {
	dir := t.TempDir()
	s := baseSettings()
	s.WarThunder.Pretranslate = false
	s.normalize()
	a := &desktop{demo: true, s: s, path: filepath.Join(dir, "settings.json"), local: dir, backend: NewBackend(s, dir)}
	defer func() { a.backend.Close() }()
	key := "synthetic-test-key"
	for _, local := range []bool{false, true, false} {
		old := a.backend
		old.snapshot = ChatSnapshot{Connected: true, Lines: []ChatLine{{ID: 1, Text: "cached"}}}
		a.hud.open = true
		a.hud.last = old.Snapshot()
		a.input.result = "old result"
		testCtx, cancel := context.WithCancel(t.Context())
		a.panel.testCancel = cancel
		s.Local.Enabled = local
		req := request{Action: "save", Settings: s}
		if a.s.API.APIKeyProtected == "" {
			req.APIKey = &key
		}
		a.handle(req)
		if testCtx.Err() == nil {
			cancel()
			t.Fatal("old connection test still running")
		}
		if old == a.backend || a.hud.open || len(a.hud.last.Lines) > 0 || a.input.result != "" || len(a.backend.Snapshot().Lines) > 0 {
			t.Fatal("previous engine's translations still visible")
		}
		select {
		case <-a.engineReady:
		case <-time.After(3 * time.Second):
			t.Fatal("old engine failed to close")
		}
		if old.ctx.Err() == nil {
			t.Fatal("old session was not cancelled")
		}
		got, err := loadSettings(a.path)
		if err != nil {
			t.Fatal(err)
		}
		if !got.WarThunder.Enabled || got.Local.Enabled != local || a.backend.settings.Local.Enabled != local || decodeAPIKey(got.API.APIKeyProtected) != key {
			t.Fatal("engine settings, stored key or 8111 did not survive save")
		}
		label := s.API.Model
		if local {
			label = "Hy-MT2-1.8B"
		}
		a.input.hint(got)
		if got.f8Model() != label || !strings.Contains(a.input.status, label) {
			t.Fatal("incorrect chat/input engine labels")
		}
	}
}

func TestPanelOriginalModeLabels(t *testing.T) {
	s := baseSettings()
	s.Local.Enabled = false
	s.Prompt.OutputMode = "ocr"
	if s.f8Model() != "原文" {
		t.Fatal("untranslated 8111 messages should be marked as originals")
	}
	s.WarThunder.Enabled = false
	s.API.Model = "deepseek-v4-pro"
	if s.f8Model() != "OCR" {
		t.Fatal("recognition-only mode should not label a text-only cloud model")
	}
	s.Prompt.OutputMode = "translated"
	if s.f8Model() != s.API.Model {
		t.Fatal("local OCR should not override cloud translation")
	}
}
