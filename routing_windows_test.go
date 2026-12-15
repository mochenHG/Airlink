package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The chat server, API and a trap for unwanted llama requests all share
// one loopback port. Never read the user's saved settings or credentials.
func mockCloud(t *testing.T, handler http.HandlerFunc) Settings {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	s := baseSettings()
	s.Local.Enabled = false
	s.Local.Port = server.Listener.Addr().(*net.TCPAddr).Port
	s.WarThunder.BaseURL = server.URL
	s.API.BaseURL = server.URL + "/v1/"
	key, err := encodeAPIKey("synthetic-key")
	if err != nil {
		t.Fatal(err)
	}
	s.API.APIKeyProtected = key
	return s
}

func waitCloudChat(t *testing.T, b *Backend, condition func(ChatSnapshot) bool) ChatSnapshot {
	t.Helper()
	end := time.Now().Add(4 * time.Second)
	for time.Now().Before(end) {
		state := b.Snapshot()
		if condition(state) {
			return state
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("chat update timed out: %+v", b.Snapshot())
	return ChatSnapshot{}
}

func TestDeepSeekChatRouting(t *testing.T) {
	for _, pretranslate := range []bool{true, false} {
		t.Run(fmt.Sprintf("pretranslate=%t", pretranslate), func(t *testing.T) {
			var polls, requests atomic.Int32
			s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/gamechat":
					if r.Method != "GET" || r.Header.Get("Authorization") != "" {
						t.Error("credentials leaked to gamechat")
					}
					polls.Add(1)
					io.WriteString(w, `[{"id":31,"mode":"Team","sender":"Player_812","msg":"hf!"},{"id":32,"msg":"今天玩得真开心"},{"id":33,"msg":"Cover me!"}]`)
				case "/v1/chat/completions":
					requests.Add(1)
					var p struct {
						Model    string
						Messages []struct{ Role, Content string }
						Stream   bool
						Thinking json.RawMessage
					}
					if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-key" || r.Header.Get("Content-Type") != "application/json" {
						t.Error("invalid text request")
					}
					if err := json.NewDecoder(r.Body).Decode(&p); err != nil || len(p.Messages) != 2 {
						t.Error("expected system and text content", err)
						return
					}
					sys, user := p.Messages[0], p.Messages[1]
					if p.Model != "test-model" || p.Stream || p.Thinking != nil || user.Role != "user" || user.Content != "hf!" || sys.Role != "system" ||
						!strings.Contains(sys.Content, "目标语言：中文") || !strings.Contains(sys.Content, "玩得愉快") || strings.Contains(sys.Content, "Player_812") || strings.Contains(sys.Content, "未命中的术语") {
						t.Errorf("wrong incoming prompt %+v", p)
					}
					io.WriteString(w, `{"choices":[{"message":{"reasoning_content":"do not show this","content":"  玩得愉快！  "}}]}`)
				default:
					t.Errorf("unexpected local model request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			s.API.Model = "test-model"
			s.Prompt.OutputMode = "bilingual"
			s.Prompt.Glossary = []GlossaryEntry{{"hf", "玩得愉快"}, {"other", "未命中的术语"}}
			s.WarThunder.Pretranslate = pretranslate
			b := NewBackend(s, t.TempDir())
			defer b.Close()
			b.Start(nil)
			if !pretranslate {
				b.Refresh()
			}
			first := waitCloudChat(t, b, func(s ChatSnapshot) bool { return len(s.Lines) == 2 && !s.Pending })
			line := first.Lines[0]
			if !first.Connected || first.Error != "" || line.Sender != "Player_812" || line.Mode != "Team" || line.Text != "玩得愉快！" || line.Original != "hf!" || first.Lines[1].Text != "今天玩得真开心" {
				t.Fatal(first)
			}
			b.Refresh()
			if !pretranslate {
				waitCloudChat(t, b, func(s ChatSnapshot) bool { return polls.Load() >= 2 && !s.Pending })
			}
			if requests.Load() != 1 || b.child != nil {
				t.Fatal("expected one cached cloud request and no local process")
			}
		})
	}
}

func TestDeepSeekInputsAndProbe(t *testing.T) {
	var calls atomic.Int32
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Error("unexpected endpoint")
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		switch calls.Add(1) {
		case 1:
			if !strings.Contains(raw, "目标语言：英语") || !strings.Contains(raw, "等我一下") || strings.Contains(raw, "image_url") {
				t.Error("wrong outgoing direction")
			}
		case 2:
			if !strings.Contains(raw, "目标语言：中文") || !strings.Contains(raw, "Wait for me") || strings.Contains(raw, "image_url") {
				t.Error("wrong OCR line direction")
			}
		case 3:
			if !strings.Contains(raw, "data:image/png;base64,AQID") || !strings.Contains(raw, "image_url") {
				t.Error("image lost")
			}
		case 4:
			if strings.Contains(raw, "system") || !strings.Contains(raw, "OK") {
				t.Error("probe mixed with translation prompt")
			}
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"result"}}]}`)
	})
	s.WarThunder.Enabled = false
	s.API.BaseURL += "chat/completions"
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	if _, err := b.Translate(t.Context(), "等我一下", true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Translate(t.Context(), "Wait for me", false); err != nil {
		t.Fatal(err)
	}
	if _, err := b.TranslateImage(t.Context(), []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if err := b.Test(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 4 {
		t.Fatal("missing cloud request")
	}
	cfg := APIOptions{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-v4-pro"}
	if !cfg.requiresOCR() {
		t.Error("text-only model requires OCR")
	}
	cfg.Model = "deepseek-flash"
	if cfg.requiresOCR() {
		t.Error("vision model should receive PNG")
	}
}

func TestDeepSeekFailureNoFallback(t *testing.T) {
	var calls atomic.Int32
	s := mockCloud(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gamechat":
			io.WriteString(w, `[{"id":1,"msg":"Hello there!"}]`)
		case "/v1/chat/completions":
			switch calls.Add(1) {
			case 1:
				w.WriteHeader(http.StatusUnauthorized)
				io.WriteString(w, `{"error":{"message":"Rejected synthetic-key"}}`)
			case 2:
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":{"message":"Invalid model synthetic-key"}}`)
			case 3:
				io.WriteString(w, `{"choices":[{"finish_reason":"length","message":{"content":"partial"}}]}`)
			case 4:
				io.WriteString(w, `{"choices":[{"message":{"content":"你好！"}}]}`)
			default:
				t.Error("unexpected retry")
			}
		default:
			t.Errorf("cloud error triggered local fallback: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	s.WarThunder.Pretranslate = false
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	b.Start(nil)
	b.Refresh()
	snap := waitCloudChat(t, b, func(s ChatSnapshot) bool { return s.Error != "" && !s.Pending })
	if !strings.Contains(snap.Error, "401") || strings.Contains(snap.Error, "synthetic-key") || len(snap.Lines) > 0 {
		t.Fatal(snap)
	}
	if err := b.Test(t.Context()); err == nil || !strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "synthetic-key") {
		t.Fatal("expected safe model error", err)
	}
	if out, err := b.Translate(t.Context(), "Wait", false); out != "" || err == nil {
		t.Fatal("truncated result accepted")
	}
	b.Refresh()
	recovered := waitCloudChat(t, b, func(s ChatSnapshot) bool { return s.Error == "" && !s.Pending && len(s.Lines) == 1 })
	if recovered.Lines[0].Text != "你好！" || calls.Load() != 4 || b.child != nil {
		t.Fatal("failed to retry the original message", recovered)
	}
	s.API.APIKeyProtected = ""
	missing := NewBackend(s, t.TempDir())
	defer missing.Close()
	if _, err := missing.Translate(t.Context(), "hello", false); err == nil || !strings.Contains(err.Error(), "API Key") || calls.Load() != 4 {
		t.Fatal("missing credentials should fail locally")
	}
}
