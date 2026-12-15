package main

import (
	"github.com/lxn/win"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestDarkModePreviewAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"ui":{"language":"en","accentColor":"#0A796D"},"hotkeys":{"translateVk":117}}`), 0600); err != nil {
		t.Fatal(err)
	}
	initial, err := loadSettings(path)
	if err != nil || initial.UI.DarkMode {
		t.Fatal("existing profiles should start in light mode", err)
	}
	a := desktop{path: path, s: initial}
	verify := func(dark bool) {
		t.Helper()
		expect := initial
		expect.UI.DarkMode = dark
		got, err := loadSettings(path)
		if err != nil || !reflect.DeepEqual(got, expect) || !reflect.DeepEqual(a.s, expect) {
			t.Fatal("theme preview or commit changed unexpected settings", err)
		}
	}
	a.handle(request{Action: "theme", Active: true})
	verify(false)
	a.handle(request{Action: "theme", Active: true, Commit: true})
	verify(true)
	a.handle(request{Action: "theme", Active: false})
	verify(true)
	a.handle(request{Action: "theme", Active: false, Commit: true})
	verify(false)
}

func TestPanelRoutesPreserveUserBounds(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Hidden system window, with the same resizable frame as the dashboard.
	h := win.CreateWindowEx(win.WS_EX_TOOLWINDOW, u16("STATIC"), u16("test"),
		win.WS_OVERLAPPEDWINDOW|win.WS_CLIPCHILDREN, 0, 0, 1, 1, 0, 0, win.GetModuleHandle(nil), nil)
	if h == 0 {
		t.Fatal("window creation failed")
	}
	defer win.DestroyWindow(h)
	a := desktop{root: h, s: baseSettings()}
	a.sizePage("startup")
	win.SetWindowPos(h, 0, 42, 54, 877, 668, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
	var expected win.RECT
	win.GetWindowRect(h, &expected)
	style := win.GetWindowLong(h, win.GWL_STYLE)
	for _, route := range []string{"settings", "glossary", "settings", "startup", "glossary", "startup"} {
		a.sizePage(route)
		var bounds win.RECT
		win.GetWindowRect(h, &bounds)
		if bounds != expected || a.panel.page != route || win.GetWindowLong(h, win.GWL_STYLE) != style || win.IsWindowVisible(h) {
			t.Fatalf("%s changed shared frame: %+v, expected %+v", route, bounds, expected)
		}
	}
}

func TestChannelColorFollowsSide(t *testing.T) {
	s := baseSettings()
	_, blue, blueBG := chatColor(s, ChatLine{Mode: "Team"})
	for _, mode := range []string{"All", "Team", "Squad", "all", ""} {
		_, tint, bg := chatColor(s, ChatLine{Mode: mode})
		if tint != blue || bg != blueBG || tint&255 <= tint>>16 || bg&255 <= bg>>16 {
			t.Errorf("friendly %s: %x/%x", mode, tint, bg)
		}
	}
	for _, lang := range []string{"zh", "en"} {
		s.UI.Language = lang
		friend, _, _ := chatColor(s, ChatLine{Mode: "All"})
		enemy, tint, bg := chatColor(s, ChatLine{Mode: "All", Enemy: true})
		if friend != enemy || tint>>16 <= tint&255 || bg>>16 <= bg&255 {
			t.Errorf("enemy %s: %s %x/%x", lang, enemy, tint, bg)
		}
	}
}
