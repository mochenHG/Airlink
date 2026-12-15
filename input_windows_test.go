package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/win"
)

// No real key events or writes to the system clipboard.
func TestInputUnicodeEvents(t *testing.T) {
	if chatText(" 你好 🐱\r\nпривет\t  世界\x00\x1b\r\n") != "你好 🐱 привет 世界" || chatText("\x00\t\x1b") != "" {
		t.Fatal("expected clean one-line clipboard text")
	}
	got := keyChord('V', 2)
	if len(got) != 4 || unsafe.Sizeof(got[0]) != 40 {
		t.Fatal("bad input layout")
	}
	for i, want := range []uint16{win.VK_CONTROL, 'V', 'V', win.VK_CONTROL} {
		if got[i].Type != win.INPUT_KEYBOARD || got[i].Ki.WVk != want || (got[i].Ki.DwFlags&win.KEYEVENTF_KEYUP != 0) != (i >= 2) {
			t.Fatal("bad Ctrl+V chord")
		}
	}
	mouse := keyChord(win.VK_XBUTTON1, 0)
	if len(mouse) != 2 || mouse[0].Type != win.INPUT_MOUSE || mouse[1].Type != win.INPUT_MOUSE {
		t.Fatal("bad side button chord")
	}
}
func TestInputOffscreenDPI(t *testing.T) {
	for _, language := range []string{"en", "zh"} {
		s := baseSettings()
		s.UI.Language = language
		for _, scale := range []float64{1, 1.25, 1.5} {
			w := inputBox{scale: scale, width: int(px(scale, 380))}
			w.hint(s)
			w.layout()
			for i, r := range w.controls {
				x, y := (r.Right+r.Left)/2, (r.Bottom+r.Top)/2
				if w.hit(uintptr(x)|uintptr(y)<<16) != i || r.Left < 0 || int(r.Right) > w.width {
					t.Fatalf("%s %.2f hit rect %+v", language, scale, r)
				}
			}
			b, err := w.render(s, "Hello", nil)
			if err != nil {
				t.Fatal(err)
			}
			if b.pixels[0] != 0 || b.pixels[b.w*b.h/2+b.w/2] == 0 {
				t.Fatal("unpainted input or lost rounded corners")
			}
			b.free()
		}
	}
}

// Exercise native EDIT, Enter, translated result, timer cancellation and Esc
// against a local fixture. No form is shown or focused and no real key is read.
func TestInputHiddenNative(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	s := baseSettings()
	s.Local.Enabled = false
	key, err := encodeAPIKey("test-only")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-only" || !strings.Contains(string(body), "稍等一下") {
			t.Error("unexpected translation request")
		}
		io.WriteString(w, "{\"choices\":[{\"message\":{\"content\":\"Wait for me!\"}}]}")
	}))
	defer server.Close()
	s.API.BaseURL, s.API.APIKeyProtected = server.URL, key
	a := &desktop{s: s, backend: NewBackend(s, t.TempDir())}
	defer a.backend.Close()
	prev := app
	app = a
	defer func() { app = prev }()
	className := u16("WTOverlay.Input.Offscreen.Test")
	instance := win.GetModuleHandle(nil)
	c := win.WNDCLASSEX{LpfnWndProc: syscall.NewCallback(wndProc), HInstance: instance, LpszClassName: className}
	c.CbSize = uint32(unsafe.Sizeof(c))
	if win.RegisterClassEx(&c) == 0 {
		t.Fatal("cannot create hidden test class")
	}
	defer native("UnregisterClassW", ptr(className), uintptr(instance))
	makeHidden := func() win.HWND {
		return win.CreateWindowEx(win.WS_EX_TOOLWINDOW|win.WS_EX_LAYERED, className, nil, win.WS_POPUP, 0, 0, 1, 1, 0, 0, instance, nil)
	}
	a.root = makeHidden()
	defer win.DestroyWindow(a.root)
	w := &a.input
	fake := &fakeChat{}
	w.delivery = fake
	w.window = makeHidden()
	defer w.close(a, false)
	if a.root == 0 || w.window == 0 {
		t.Fatal("failed to create hidden popup")
	}
	w.edit = win.CreateWindowEx(0, u16("EDIT"), u16("稍等一下"), win.WS_CHILD|win.ES_AUTOHSCROLL, 0, 0, 1, 1, w.window, 0, instance, nil)
	if w.edit == 0 {
		t.Fatal("failed to create native EDIT")
	}
	w.position(a, 0, 0)
	if win.IsWindowVisible(w.window) || w.targetOK() {
		t.Fatal("hidden test should have no input target")
	}
	keyDown := func(vk uintptr) bool { return w.key(a, &win.MSG{HWnd: w.edit, Message: win.WM_KEYDOWN, WParam: vk}) }
	if !keyDown(win.VK_RETURN) || !w.busy {
		t.Fatal("Enter should translate")
	}
	deadline := time.Now().Add(4 * time.Second)
	for w.busy && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		a.dispatch()
	}
	if fake.copied != "Wait for me!" || w.forward != nil || len(fake.pressed) != 0 {
		t.Fatal("copy-only delivery failed")
	}
	if w.busy || w.text() != "Wait for me!" || w.result != w.text() || w.expiry.IsZero() {
		t.Fatalf("result=%q status=%q", w.text(), w.status)
	}
	if keyDown('A') || !w.expiry.IsZero() {
		t.Fatal("typing should cancel auto close")
	}
	win.SendMessage(w.edit, win.WM_SETTEXT, 0, ptr(u16("Again")))
	if w.result != "" {
		t.Fatal("new content should no longer be treated as a result")
	}
	a.engineReady = make(chan struct{})
	if !keyDown(win.VK_RETURN) || !w.busy || !keyDown(win.VK_ESCAPE) || w.window != 0 {
		t.Fatal("Esc should close immediately while waiting for the engine")
	}
	close(a.engineReady)
}
