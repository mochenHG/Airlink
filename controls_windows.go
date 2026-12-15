package main

import (
	"github.com/lxn/win"
	"os"
)

type keyBinding struct {
	vk, mods         int
	registered, down bool
}

var asyncKey = user32.NewProc("GetAsyncKeyState")

func keyHeld(v int) bool { r, _, _ := asyncKey.Call(uintptr(v)); return r&0x8000 != 0 }
func modifiers() int {
	m := 0
	if keyHeld(18) {
		m |= 1
	}
	if keyHeld(17) {
		m |= 2
	}
	if keyHeld(16) {
		m |= 4
	}
	if keyHeld(91) || keyHeld(92) {
		m |= 8
	}
	return m
}
func (a *desktop) bindKeys() {
	k := a.s.Hotkeys
	a.keys = [3]keyBinding{{vk: k.TranslateVK, mods: k.TranslateMods}, {vk: k.InputVK, mods: k.InputMods}, {vk: k.RegionVK, mods: k.RegionMods}}
	poll := false
	for i := range a.keys {
		key := &a.keys[i]
		if key.vk == 0 {
			continue
		}
		if key.vk > 6 {
			key.registered = native("RegisterHotKey", uintptr(a.root), uintptr(i+1), uintptr(key.mods|0x4000), uintptr(key.vk)) != 0
		}
		if !key.registered {
			poll = true
			key.down = keyHeld(key.vk)
		}
	}
	if poll {
		win.SetTimer(a.root, timerKeys, 22, 0)
	}
}
func (a *desktop) unbindKeys() {
	win.KillTimer(a.root, timerKeys)
	for i, k := range a.keys {
		if k.registered {
			native("UnregisterHotKey", uintptr(a.root), uintptr(i+1))
		}
	}
	a.keys = [3]keyBinding{}
}
func (a *desktop) pollKeys() {
	for i := range a.keys {
		k := &a.keys[i]
		if k.vk == 0 || k.registered {
			continue
		}
		down := keyHeld(k.vk)
		fire := down && !k.down && modifiers() == k.mods
		k.down = down
		if fire {
			a.trigger(i + 1)
		}
	}
}
func (a *desktop) trigger(id int) {
	if a.captureKey || a.picker.window != 0 || a.input.forward != nil {
		return
	}
	switch id {
	case 1:
		a.toggleChat()
	case 2:
		a.input.show(a)
	case 3:
		a.picker.start(a)
	}
}

type regionPicker struct {
	window            win.HWND
	x, y              int
	first, last       win.POINT
	dragging, restore bool
}

func (p *regionPicker) start(a *desktop) {
	if p.window != 0 {
		return
	}
	a.hud.hide(a)
	p.restore = a.panel.visible
	if p.restore {
		win.ShowWindow(a.root, win.SW_HIDE)
	}
	p.x = int(win.GetSystemMetrics(76))
	p.y = int(win.GetSystemMetrics(77))
	p.dragging = false
	p.window = createWindow(appName+a.s.tr(" · 选区", " · Region"), win.WS_POPUP, win.WS_EX_TOPMOST|win.WS_EX_TOOLWINDOW|win.WS_EX_LAYERED, 0)
	native("SetLayeredWindowAttributes", uintptr(p.window), 0, 148, 2)
	win.SetWindowPos(p.window, win.HWND_TOPMOST, int32(p.x), int32(p.y), win.GetSystemMetrics(78), win.GetSystemMetrics(79), win.SWP_SHOWWINDOW)
	win.SetForegroundWindow(p.window)
	win.SetFocus(p.window)
}
func (p *regionPicker) end(a *desktop, save bool) {
	if p.window == 0 {
		return
	}
	hwnd := p.window
	p.window = 0
	win.ReleaseCapture()
	win.DestroyWindow(hwnd)
	if p.restore {
		a.showPanel()
	}
	r := Region{true, p.x + int(min(p.first.X, p.last.X)), p.y + int(min(p.first.Y, p.last.Y)), p.x + int(max(p.first.X, p.last.X)), p.y + int(max(p.first.Y, p.last.Y))}
	if !save || !r.valid() {
		return
	}
	if !(p.restore && a.panel.page == "settings") {
		s := a.s
		s.Region = r
		if err := saveSettings(a.path, s); err != nil {
			a.notice(err.Error(), true)
			return
		}
		a.s = s
	}
	a.panel.send(packet{"type": "region", "region": r})
}
func (p *regionPicker) proc(a *desktop, h win.HWND, m uint32, w, l uintptr) uintptr {
	point := win.POINT{X: int32(int16(l)), Y: int32(int16(l >> 16))}
	switch m {
	case win.WM_SETCURSOR:
		win.SetCursor(win.LoadCursor(0, win.MAKEINTRESOURCE(32515)))
		return 1
	case win.WM_CLOSE, win.WM_RBUTTONUP:
		p.end(a, false)
		return 0
	case win.WM_KEYDOWN:
		if w == win.VK_ESCAPE {
			p.end(a, false)
		}
		return 0
	case win.WM_LBUTTONDOWN:
		p.first = point
		p.last = point
		p.dragging = true
		win.SetCapture(h)
		return 0
	case win.WM_MOUSEMOVE:
		if p.dragging {
			p.last = point
			win.InvalidateRect(h, nil, false)
		}
		return 0
	case win.WM_LBUTTONUP:
		if p.dragging {
			p.last = point
			p.end(a, true)
		}
		return 0
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		dc := win.BeginPaint(h, &ps)
		var r win.RECT
		win.GetClientRect(h, &r)
		native("FillRect", uintptr(dc), ptr(&r), uintptr(win.GetStockObject(win.BLACK_BRUSH)))
		if p.dragging {
			selection := win.RECT{Left: min(p.first.X, p.last.X), Top: min(p.first.Y, p.last.Y), Right: max(p.first.X, p.last.X), Bottom: max(p.first.Y, p.last.Y)}
			native("FrameRect", uintptr(dc), ptr(&selection), uintptr(win.GetStockObject(win.WHITE_BRUSH)))
		} else {
			win.SetBkMode(dc, win.TRANSPARENT)
			win.SetTextColor(dc, 0xffffff)
			r.Left = int32(30 - p.x)
			r.Top = int32(30 - p.y)
			win.DrawTextEx(dc, u16(a.s.tr("拖动鼠标选择区域   ·   Esc 取消", "Drag to select a region   ·   Esc to cancel")), -1, &r, win.DT_LEFT, nil)
		}
		win.EndPaint(h, &ps)
		return 0
	}
	return win.DefWindowProc(h, m, w, l)
}
func isOurWindow(h win.HWND) bool {
	var pid uint32
	win.GetWindowThreadProcessId(h, &pid)
	return pid == uint32(os.Getpid())
}
