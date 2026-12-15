package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLocalShortChat(t *testing.T) {
	s := baseSettings()
	s.Prompt.Glossary = defaultGlossary()
	// There is deliberately no model installed or running for this test.
	s.Local.Port = 1
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	for text, want := range map[string]string{"hf": "玩得开心", "hF!": "玩得开心！", "  HF  ": "玩得开心", "gl hf": "祝大家好运，玩得开心", "glhf": "祝大家好运，玩得开心", "ggs": "打得不错", "СпС": "谢谢", "[D4]": "[D4]", "???": "???", "42": "42"} {
		got, e := b.Translate(t.Context(), text, false)
		if e != nil || got != want || b.child != nil {
			t.Errorf("%q -> %q (%v)", text, got, e)
		}
	}
	if got, e := b.Translate(t.Context(), "hf!", true); e != nil || got != "Have fun!" {
		t.Fatal("input translation English shortcut", got, e)
	}
	if got := localPrompt("подожди меня на точке B", "zh", s.Prompt); !strings.Contains(got, "точке 翻译成 据点") {
		t.Fatal("missing inflected word")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Translate(ctx, "hf", false); err == nil {
		t.Fatal("ignored cancellation")
	}
	for _, text := range []string{"HFPlayer", "shelf", "user_hf", "@hf", "hf guys", "he"} {
		if _, ok := shortChat(text, s.Prompt); ok {
			t.Error("wrong short translation", text)
		}
	}
	if got := expandChat("hf guys, dont ping @hf or hf_99", PromptOptions{}); got != "have fun guys, don't ping @hf or hf_99" {
		t.Error(got)
	}
	if got := glossaryMatches("hfplayer wf_hf", "zh", nil, true); len(got) != 0 {
		t.Fatal("substring match", got)
	}
	if got := glossaryMatches("hf!", "ru", nil, true); len(got) != 0 {
		t.Fatal("wrong direction", got)
	}
	s.Prompt.Glossary = append(s.Prompt.Glossary, GlossaryEntry{"HF", "玩得愉快"})
	if got, _ := shortChat("hf!", s.Prompt); got != "玩得愉快！" {
		t.Error(got)
	}
	if got := expandChat("hf guys", s.Prompt); got != "hf guys" {
		t.Fatal("custom term lost")
	}
	if !strings.Contains(localPrompt("hf guys", "zh", s.Prompt), "HF 翻译成 玩得愉快") {
		t.Fatal("custom term absent")
	}
}

func TestLocalEchoRecovery(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, "ok")
			return
		}
		if r.URL.Path != "/completion" {
			t.Error(r.URL.Path)
			return
		}
		var pay struct{ Prompt string }
		if e := json.NewDecoder(r.Body).Decode(&pay); e != nil {
			t.Error(e)
		}
		n := calls.Add(1)
		if n%2 == 0 && strings.Contains(pay.Prompt, "玩家聊天") {
			t.Error("retry still contains preamble")
		}
		switch n {
		case 1:
			json.NewEncoder(w).Encode(packet{"content": "《战争雷霆》玩家聊天，保留否定、数字和坐标。"})
		case 2:
			json.NewEncoder(w).Encode(packet{"content": "  好险！  "})
		case 3:
			json.NewEncoder(w).Encode(packet{"content": "半句话", "stop_type": "limit"})
		default:
			json.NewEncoder(w).Encode(packet{"content": strings.Repeat("错误内容", 60)})
		}
	}))
	defer srv.Close()
	s := baseSettings()
	s.Local.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	if got, err := b.Translate(t.Context(), "that was close", false); err != nil || got != "好险！" {
		t.Errorf("retry failed: %s %v", got, err)
	}
	if got, err := b.Translate(t.Context(), "wait a minute", false); err != nil || got != "wait a minute" {
		t.Errorf("fallback failed: %s %v", got, err)
	}
	if got, err := b.Translate(t.Context(), "再等等", true); err == nil || got != "" {
		t.Error("unsafe outgoing translation")
	}
	if calls.Load() != 6 {
		t.Fatal("wrong retry count", calls.Load())
	}
}

func TestDeepSeekTLSFailure(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var requests atomic.Int32
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			requests.Add(1)
			c.Close()
		}
	}()
	s := baseSettings()
	s.Local.Enabled = false
	s.API.BaseURL = "https://" + listener.Addr().String()
	s.API.APIKeyProtected, err = encodeAPIKey("mock-only")
	if err != nil {
		t.Fatal(err)
	}
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	if _, err = b.Translate(t.Context(), "hf", false); err == nil || !strings.Contains(err.Error(), "握手") || requests.Load() != 1 {
		t.Fatalf("TLS error classification: %v (%d)", err, requests.Load())
	}
}
