package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/win"
)

// Drive the same WM_HOTKEY dispatch and layered HWND as the desktop application,
// without registering global hotkeys, capturing the screen or touching a game.
func TestChatOverlayWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	prev := app
	a := &desktop{demo: true, s: baseSettings()}
	app = a
	defer func() { app = prev }()
	a.backend = NewBackend(a.s, t.TempDir())
	defer a.backend.Close()
	a.backend.snapshot = ChatSnapshot{Connected: true, Lines: []ChatLine{
		{ID: 11, Sender: "User", Text: "稍等一下", Mode: "Team"},
		{ID: 12, Sender: "User", Text: "注意地图！", Mode: "Team", Radio: true},
	}}
	inst := win.GetModuleHandle(nil)
	for _, name := range []string{windowClass, windowClass + ".Aux"} {
		title := u16(name)
		c := win.WNDCLASSEX{LpfnWndProc: syscall.NewCallback(wndProc), HInstance: inst, LpszClassName: title}
		c.CbSize = uint32(unsafe.Sizeof(c))
		if win.RegisterClassEx(&c) == 0 {
			t.Fatal("register", name)
		}
		defer native("UnregisterClassW", ptr(title), uintptr(inst))
	}
	a.root = createWindow("Test", win.WS_POPUP, win.WS_EX_TOOLWINDOW, 0)
	defer win.DestroyWindow(a.root)
	h := &a.hud
	defer func() {
		h.hide(a)
		if h.window != 0 {
			win.DestroyWindow(h.window)
		}
	}()
	old := win.GetForegroundWindow()
	toggle := func() { win.SendMessage(a.root, win.WM_HOTKEY, 1, 0) }
	for _, animate := range []bool{true, false} {
		a.s.UI.Animations = animate
		for i := 0; i < 10; i++ {
			toggle()
			if (i%2 == 0) != h.open || h.open != win.IsWindowVisible(h.window) || (h.frame != nil) != h.open {
				t.Fatalf("unexpected state on toggle %d", i)
			}
			if h.open && (h.frame.w != 460 || h.duration != 6*time.Second || len(h.last.Lines) != 2) {
				t.Fatal("invalid chat content")
			}
		}
	}
	if win.GetForegroundWindow() == h.window || win.GetForegroundWindow() == a.root {
		t.Fatalf("overlay stole focus, previously %d", old)
	}
	if flags := uint32(win.GetWindowLong(h.window, win.GWL_EXSTYLE)); flags&win.WS_EX_NOACTIVATE == 0 || flags&win.WS_EX_TRANSPARENT == 0 {
		t.Fatal("missing no-activation or passthrough")
	}
	toggle()
	h.present(a, nil, "pending", "", false, true)
	h.previous = time.Now().Add(-time.Minute)
	h.tick(a)
	if !h.open || h.duration != 0 {
		t.Fatal("pending content auto-hidden")
	}
	h.present(a, nil, "done", "", false, false)
	h.previous = time.Now().Add(-5 * time.Second)
	h.tick(a)
	if !h.open || h.remaining >= 2*time.Second {
		t.Fatal("invalid countdown")
	}
	h.present(a, nil, "new", "", false, false)
	if h.remaining != 6*time.Second {
		t.Fatal("refresh did not restart timer")
	}
	h.previous = time.Now().Add(-7 * time.Second)
	h.tick(a)
	if h.open || h.frame != nil {
		t.Fatal("timed window not dismissed")
	}
	a.s.Overlay.AutoHideSeconds = 0
	toggle()
	h.previous = time.Now().Add(-time.Minute)
	h.tick(a)
	if !h.open || h.duration != 0 {
		t.Fatal("persistent overlay closed")
	}
	h.present(a, nil, "not connected", "", true, false)
	if h.duration != 3*time.Second {
		t.Fatal("expected a short error")
	}
}

func TestPanelSettingsSave(t *testing.T) {
	s := baseSettings()
	if dir := profileOverride(); dir != "" {
		var err error
		s, err = loadSettings(filepath.Join(dir, "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
	}
	s.normalize()
	s.API.APIKeyProtected = "kept"
	path := filepath.Join(t.TempDir(), "settings.json")
	a := &desktop{demo: true, s: s, path: path}
	s.API.APIKeyProtected = ""
	s.Overlay.AutoHideSeconds = 9.5
	s.UI.Animations = !s.UI.Animations
	payload, err := json.Marshal(packet{"action": "save", "settings": s})
	if err != nil {
		t.Fatal(err)
	}
	var req request
	if err = json.Unmarshal(payload, &req); err != nil {
		t.Fatal(err)
	}
	a.handle(req)
	got, err := loadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	s.API.APIKeyProtected = "kept"
	if !reflect.DeepEqual(got, s) {
		t.Fatal("settings or old key changed on roundtrip")
	}
	t.Logf("preserved %d glossary entries and local settings", len(got.Prompt.Glossary))
}
