package main

import (
	"github.com/lxn/win"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// Opt in on an interactive Windows desktop. Only use a disposable profile.
// The timer callback runs inside this test's own UI message pump.
func TestTrayLifecycle(t *testing.T) {
	if os.Getenv("WT_TRAY_SMOKE") != "1" {
		t.Skip("interactive desktop required")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if win.FindWindow(u16(windowClass), nil) != 0 {
		t.Skip(appName + " is already running")
	}
	dir := t.TempDir()
	t.Setenv("AIRLINK_DATA", dir)
	s := baseSettings()
	s.WarThunder.Pretranslate = false
	useDefaults := os.Getenv("WT_TEST_DEFAULT_HOTKEYS") == "1"
	if !useDefaults {
		s.Hotkeys = HotkeyOptions{TranslateVK: 134, InputVK: 135, TranslateMods: 7, InputMods: 7}
	}
	if e := saveSettings(filepath.Join(dir, "settings.json"), s); e != nil {
		t.Fatal(e)
	}
	defer log.SetOutput(log.Writer())
	prev := app
	defer func() { app = prev }()
	var checked bool
	cb := syscall.NewCallback(func(_ win.HWND, _ uint32, timer uintptr, _ uint32) uintptr {
		win.KillTimer(0, timer)
		if app == nil || app.root == 0 || win.IsWindowVisible(app.root) || app.panel.view != nil || app.tray.HIcon == 0 {
			t.Error("unexpected tray state")
		} else {
			checked = true
			if win.UTF16PtrToString(&app.tray.SzTip[0]) != appName {
				t.Error("unexpected tray caption")
			}
			chat, input := app.keys[0], app.keys[1]
			if chat.vk != s.Hotkeys.TranslateVK || chat.mods != s.Hotkeys.TranslateMods ||
				input.vk != s.Hotkeys.InputVK || input.mods != s.Hotkeys.InputMods {
				t.Error("configured hotkeys did not survive startup")
			}
			if useDefaults && (!chat.registered || !input.registered) {
				t.Error("Windows could not register both default hotkeys")
			}
			t.Logf("hidden HWND, tray icon, no WebView, hotkeys VK %d/%d registered %t/%t", chat.vk, input.vk, chat.registered, input.registered)
		}
		win.PostQuitMessage(0)
		return 0
	})
	if native("SetTimer", 0, 0, 900, cb) == 0 {
		t.Fatal("no timer")
	}
	code := runApp([]string{"--tray"})
	if code != 0 || !checked || !app.terminating || native("IsWindow", uintptr(app.root)) != 0 {
		t.Fatalf("failed tray shutdown code=%d", code)
	}
}
