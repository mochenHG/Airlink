package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxn/win"
)

type fakeChat struct {
	copied                                       string
	version                                      uint32
	pressed                                      [][2]int
	busy, blocked, wrongApp, lostFocus, rejected bool
}

func (f *fakeChat) copy(_ win.HWND, text string) (uint32, bool) {
	if f.busy {
		return 0, false
	}
	f.version++
	f.copied = text
	return f.version, true
}
func (f *fakeChat) clipboardVersion() uint32 { return f.version }
func (f *fakeChat) focusGame(_ win.HWND, _ win.HWND, _ uint32, name string) bool {
	return !f.wrongApp && name == "aces.exe"
}
func (f *fakeChat) inGame(_ win.HWND, _ uint32) bool { return !f.lostFocus }
func (f *fakeChat) keysFree(int) bool                { return !f.blocked }
func (f *fakeChat) press(vk, mods int) bool {
	if f.rejected {
		return false
	}
	f.pressed = append(f.pressed, [2]int{vk, mods})
	return true
}

func TestForwardChatSequence(t *testing.T) {
	s := baseSettings()
	if s.Behavior.SendAfterCopy || s.Hotkeys.ChatVK != win.VK_RETURN {
		t.Fatal("unsafe defaults")
	}
	s.Behavior.SendAfterCopy = true
	s.Hotkeys.ChatVK = 'T'
	s.Hotkeys.ChatMods = 4
	for _, test := range []struct {
		name     string
		stopAt   int
		expected [][2]int
	}{
		{"success", 9, [][2]int{{'T', 4}, {'V', 2}, {win.VK_RETURN, 0}}},
		{"wrong app", 0, nil},
		{"stale clipboard", 1, nil},
		{"focus lost", 2, [][2]int{{'T', 4}}},
		{"held modifier", 3, [][2]int{{'T', 4}, {'V', 2}}},
		{"input denied", 4, [][2]int{{'T', 4}}},
		{"timeout", 5, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := &fakeChat{}
			box := inputBox{target: 123, pid: 345, delivery: f}
			now := time.Now()
			v, _ := f.copy(0, "Привет!")
			q := quickForward{at: now, deadline: now.Add(2 * time.Second), version: v}
			var done, ok bool
			for i := 0; i < 6 && !done; i++ {
				switch test.stopAt {
				case 0:
					f.wrongApp = true
				case 1:
					if i == 1 {
						f.version++
					}
				case 2:
					if i == 2 {
						f.lostFocus = true
					}
				case 3:
					if i == 3 {
						f.blocked = true
					}
				case 4:
					if i == 2 {
						f.rejected = true
					}
				case 5:
					now = now.Add(3 * time.Second)
				}
				done, ok = q.advance(f, now, &box, s)
				now = now.Add(250 * time.Millisecond)
			}
			if !done || ok != (test.stopAt == 9) || f.copied != "Привет!" || !slices.Equal(f.pressed, test.expected) {
				t.Fatalf("done %t ok %t events %v", done, ok, f.pressed)
			}
		})
	}
}
func TestForwardSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(path, []byte(`{"behavior":{"simulateInput":true},"overlay":{"fontFamily":"Microsoft YaHei UI"},"warThunder":{"recentCount":432}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings(path)
	if err != nil || s.Behavior.SendAfterCopy || s.Overlay.FontFamily != "PingFang SC" || s.Hotkeys.ChatVK != 13 || s.WarThunder.RecentCount != 432 {
		t.Fatal("migration")
	}
	s.Behavior.SendAfterCopy = true
	s.Overlay.FontFamily = "Microsoft YaHei UI"
	s.Hotkeys.ChatVK = 'T'
	s.Hotkeys.ChatMods = 4
	if s.checkForward() != nil || saveSettings(path, s) != nil {
		t.Fatal("expected valid game shortcut")
	}
	got, err := loadSettings(path)
	if err != nil || got.Hotkeys != s.Hotkeys || got.Behavior != s.Behavior || got.Overlay.FontFamily != s.Overlay.FontFamily {
		t.Fatal("settings round trip")
	}
	for _, key := range [][2]int{{win.VK_F5, 0}, {win.VK_F8, 0}, {win.VK_F4, 1}, {'V', 2}, {win.VK_LWIN, 0}} {
		s.Hotkeys.ChatVK, s.Hotkeys.ChatMods = key[0], key[1]
		if s.checkForward() == nil {
			t.Errorf("invalid shortcut accepted %v", key)
		}
	}
	b := NewBackend(s, t.TempDir())
	defer b.Close()
	if b.settings.WarThunder.RecentCount != 432 {
		t.Fatal("old recent message limit retained")
	}
}

func TestCustomEndpointAndGlossary(t *testing.T) {
	s := baseSettings()
	if s.API.BaseURL != defaultCloudURL {
		t.Fatal("default URL")
	}
	for raw, want := range map[string]string{
		"https://example.invalid/v1/":                                   "https://example.invalid/v1/chat/completions",
		"https://example.invalid/tenant/v1/chat/completions/?version=x": "https://example.invalid/tenant/v1/chat/completions?version=x",
		"https://example.invalid/root?version=x":                        "https://example.invalid/root/chat/completions?version=x",
		"https://user@example.invalid/":                                 "", "/relative": "", "file:///bad": "",
	} {
		s.API.BaseURL = raw
		endpoint, err := s.cloudURL()
		if (err == nil) != (want != "") || (err == nil && endpoint.String() != want) || s.API.officialDeepSeek() {
			t.Fatalf("bad route %q", raw)
		}
	}
	s.Prompt.Glossary = []GlossaryEntry{{"zog", "custom-value"}, {"nono", "unmatched-value"}}
	cloud := func() string { return cloudTextMessages(s, "zog", false)[0]["content"].(string) }
	if !strings.Contains(cloud(), "custom-value") || strings.Contains(cloud(), "unmatched-value") {
		t.Fatal("dynamic match")
	}
	if strings.Contains(cloudImageMessages(s, []byte{1})[0]["content"].(string), "custom-value") {
		t.Fatal("image included glossary")
	}
	s.Prompt.GlossaryDisabled = true
	if strings.Contains(cloud(), "custom-value") || strings.Contains(localPayload("zog", "zh", s.Prompt)["prompt"].(string), "custom-value") {
		t.Fatal("disabled glossary leaked")
	}
	if len(s.Prompt.Glossary) != 2 {
		t.Fatal("destructive switch")
	}
	t.Log("Native faces", pingFang())
}
