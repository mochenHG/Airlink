package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// The native input popup is independent of WebView and the chat overlay.
// The system EDIT handles IME, selection, undo and clipboard shortcuts.
type inputBox struct {
	window, edit, target        win.HWND
	pid                         uint32
	font                        win.HFONT
	brush                       win.HBRUSH
	surface                     *dib
	blend                       pixelTransition
	timerMS                     uint32
	displayed, fromAlpha        float64
	scale                       float64
	width, height               int
	controls                    [3]win.RECT
	down, over                  int
	status, result              string
	tone                        uint32
	cancel                      context.CancelFunc
	busy, anim, placing         bool
	started, expiry, focusUntil time.Time
	delay                       time.Duration
	opacity                     byte
	delivery                    chatIO
	forward                     *quickForward
	retryCopy                   string
	copyUntil                   time.Time
	elapsed                     int64
	closeOnCopy                 bool
}

const (
	inputWhite  = 0xffffff
	inputMuted  = 0xbac8d9
	inputAmber  = 0xf5b940
	inputRed    = 0xe5322d
	inputField  = 0x243146
	inputPanel  = 0x18181b
	inputErr    = 0xff9992
	inputSingle = win.DT_SINGLELINE | win.DT_VCENTER | win.DT_END_ELLIPSIS
)

func (w *inputBox) p(n int) int { return int(px(w.scale, n)) }
func (w *inputBox) hint(s Settings) {
	w.status = s.tr("Enter 翻译   ·   Esc 关闭", "Enter to translate   ·   Esc to close") + "\n" + s.translationModel()
	w.tone = inputMuted
	if s.Behavior.SendAfterCopy {
		w.status = s.tr("Enter 复制并发送   ·   Esc 取消", "Enter to copy & send   ·   Esc to cancel") + "\n" + s.translationModel()
	}
}
func (w *inputBox) layout() {
	p, right := w.p, w.width-w.p(16)
	w.height = p(160)
	w.controls[0] = win.RECT{Left: int32(p(16)), Top: int32(p(48)), Right: int32(right), Bottom: int32(p(88))}
	w.controls[2] = win.RECT{Left: int32(right - p(94)), Top: int32(p(104)), Right: int32(right), Bottom: int32(p(140))}
	w.controls[1] = win.RECT{Left: int32(right - p(172)), Top: int32(p(104)), Right: int32(right - p(102)), Bottom: int32(p(140))}
}
func (w *inputBox) render(s Settings, sample string, photo *image.RGBA) (*dib, error) {
	if w.scale < 1.75 && w.width <= 3000 {
		scaled := *w
		scaled.scale *= 2
		scaled.width *= 2
		scaled.layout()
		full, err := scaled.render(s, sample, photo)
		if err != nil {
			return nil, err
		}
		defer full.free()
		if reduced := full.half(); reduced != nil {
			return reduced, nil
		}
		return nil, errors.New("input downsampling surface unavailable")
	}
	p := w.p
	c := newInk(w.width, w.height)
	if c == nil {
		return nil, errors.New("input surface unavailable")
	}
	defer c.done()
	// In live use the HWND controls opacity so the EDIT and its parent match.
	alpha := uint32(255)
	if sample != "" {
		alpha = uint32(s.Behavior.InputOpacity*255 + .5)
	}
	c.box(0, 0, w.width, w.height, p(10), premul(0x45454b, alpha))
	edge := p(1)
	if !s.Overlay.InputWallpaper {
		photo = nil
	}
	c.photoBox(edge, edge, w.width-2*edge, w.height-2*edge, p(10), premul(inputPanel, alpha), photo, min(.4, s.overlayImageStrength()))
	c.font("", p(15), true)
	title := s.tr("输入翻译", "Translate a message")
	tw, _ := c.measure(title, w.width, inputSingle)
	c.text(title, p(16), p(12), tw+p(4), p(26), inputWhite, 255, inputSingle)
	language := func(key string) string {
		if key == "auto" {
			return s.tr("自动检测", "Auto")
		}
		return s.tr(langZH[key], langEN[key])
	}
	route := language(s.Prompt.InputSourceLanguage) + "   →   " + language(s.Prompt.InputTargetLanguage)
	c.font("", p(12), false)
	c.text(route, p(24)+tw, p(12), w.width-p(40)-tw, p(26), inputMuted, 255, inputSingle|win.DT_RIGHT)
	for i, r := range w.controls {
		x, y, width, height := int(r.Left), int(r.Top), int(r.Right-r.Left), int(r.Bottom-r.Top)
		if i == 0 {
			c.box(x, y, width, height, p(8), 0xff4a5870)
			c.box(x+edge, y+edge, width-2*edge, height-2*edge, p(8), 0xff000000|inputField)
			if sample != "" {
				c.font(s.Overlay.FontFamily, p(15), false)
				c.text(sample, x+p(12), y, width-p(24), height, inputWhite, 255, inputSingle)
			}
			continue
		}
		color, label := uint32(0x303640), s.tr("关闭", "Close")
		if i == 2 {
			color, label = parseTint(s.UI.AccentColor, inputRed), s.tr("翻译", "Translate")
			if s.Behavior.SendAfterCopy {
				label = s.tr("翻译并发送", "Send")
			}
			if w.result != "" {
				label = s.tr("复制", "Copy")
			}
			if w.busy {
				color, label = 0x694040, "…"
			} else if w.down == i {
				color = mixColor(color, 0, 48)
			} else if w.over == i {
				color = mixColor(color, 0, 24)
			}
		} else if w.down == i {
			color = 0x202630
		} else if w.over == i {
			color = 0x434b59
		}
		c.box(x, y, width, height, p(8), 0xff000000|color)
		c.font("", p(13), true)
		ink := uint32(inputWhite)
		if (color>>16&255)*299+(color>>8&255)*587+(color&255)*114 > 145000 {
			ink = inputPanel
		}
		c.text(label, x, y, width, height, ink, 255, win.DT_CENTER|inputSingle)
	}
	c.font("", p(12), false)
	space := int(w.controls[1].Left) - p(24)
	_, height := c.measure(w.status, space, win.DT_WORDBREAK)
	h := min(p(52), height)
	c.text(w.status, p(16), p(122)-h/2, space, h, w.tone, 255, win.DT_WORDBREAK|win.DT_END_ELLIPSIS)
	return c.dib, nil
}
func (w *inputBox) demo(a *desktop, path string) error {
	preview := inputBox{scale: 1, width: 460}
	preview.layout()
	preview.hint(a.s)
	b, err := preview.render(a.s, a.s.tr("稍等我一下，我们一起过去。", "Wait for me. Let's go together."), a.artwork.overlay)
	if err != nil {
		return err
	}
	defer b.free()
	return writePNG(path, b.rgba(false))
}
func (w *inputBox) redraw(a *desktop) {
	if w.window == 0 || w.placing {
		return
	}
	b, err := w.render(a.s, "", a.artwork.overlay)
	if err != nil {
		return
	}
	previouslyBlending := w.blend.active()
	w.blend.begin(w.surface, b, w.anim, time.Now())
	w.surface.free()
	w.surface = b
	win.InvalidateRect(w.window, nil, false)
	if previouslyBlending || w.blend.active() {
		w.arm(a)
	}
}
func (w *inputBox) position(a *desktop, x, y int32) {
	if w.placing {
		return
	}
	w.placing = true
	h := w.window
	work := workArea(h)
	w.scale = dpi(h)
	width := w.p(380)
	if r := a.s.Region; r.valid() {
		width = max(width, r.Right-r.Left)
	}
	w.width = min(width, int(work.Right-work.Left)-w.p(16))
	w.layout()
	x = max(work.Left, min(x, work.Right-int32(w.width)))
	y = max(work.Top, min(y, work.Bottom-int32(w.height)))
	win.SetWindowPos(h, win.HWND_TOPMOST, x, y, int32(w.width), int32(w.height), win.SWP_NOACTIVATE)
	radius := uintptr(w.p(20))
	region, _, _ := gdi32.NewProc("CreateRoundRectRgn").Call(0, 0, uintptr(w.width+1), uintptr(w.height+1), radius, radius)
	if region != 0 && native("SetWindowRgn", uintptr(h), region, 0) == 0 {
		win.DeleteObject(win.HGDIOBJ(region))
	}
	old := w.font
	lf := win.LOGFONT{LfHeight: -px(w.scale, 15), LfWeight: 400, LfCharSet: 1, LfQuality: 5}
	face := nativeFace(a.s.Overlay.FontFamily, false)
	copy(lf.LfFaceName[:len(lf.LfFaceName)-1], windows.StringToUTF16(strings.ReplaceAll(face, "\x00", "")))
	w.font = win.CreateFontIndirect(&lf)
	win.SendMessage(w.edit, win.WM_SETFONT, uintptr(w.font), 1)
	if old != 0 {
		win.DeleteObject(win.HGDIOBJ(old))
	}
	p := w.p
	win.SetWindowPos(w.edit, 0, int32(p(28)), int32(p(57)), int32(w.width-p(56)), int32(p(24)), win.SWP_NOACTIVATE|win.SWP_NOZORDER)
	w.placing = false
	w.redraw(a)
}
func (w *inputBox) show(a *desktop) {
	if w.forward != nil {
		return
	}
	now := time.Now()
	if w.window == 0 {
		*w = inputBox{delivery: windowsChat{}, target: win.GetForegroundWindow(), started: now, placing: true, opacity: byte(a.s.Behavior.InputOpacity*255 + .5)}
		win.GetWindowThreadProcessId(w.target, &w.pid)
		w.anim = a.nativeMotion()
		w.hint(a.s)
		h := createWindow(appName+a.s.tr(" · 输入翻译", " · Translate a message"), win.WS_POPUP|win.WS_CLIPCHILDREN, win.WS_EX_TOPMOST|win.WS_EX_TOOLWINDOW|win.WS_EX_LAYERED, 0)
		w.window = h
		var pt win.POINT
		win.GetCursorPos(&pt)
		if r := a.s.Region; r.valid() {
			pt.X = int32(r.Left)
			pt.Y = int32(r.Top)
		}
		win.SetWindowPos(h, 0, pt.X, pt.Y, 1, 1, win.SWP_NOACTIVATE|win.SWP_NOZORDER)
		brush, _, _ := gdi32.NewProc("CreateSolidBrush").Call(0x463124)
		w.brush = win.HBRUSH(brush)
		w.edit = win.CreateWindowEx(0, u16("EDIT"), nil, win.WS_CHILD|win.WS_VISIBLE|win.ES_AUTOHSCROLL, 0, 0, 1, 1, h, 0, win.GetModuleHandle(nil), nil)
		if w.edit == 0 {
			w.close(a, false)
			a.notice(a.s.tr("无法打开输入框", "Unable to open editor"), true)
			return
		}
		w.placing = false
		w.position(a, pt.X, pt.Y)
		if w.anim {
			w.started = time.Now()
			w.alpha(0)
		} else {
			w.started = time.Time{}
			w.alpha(1)
		}
		win.ShowWindow(h, win.SW_SHOW)
	}
	w.focusUntil = now.Add(960 * time.Millisecond)
	win.SetForegroundWindow(w.window)
	win.SetFocus(w.edit)
	w.arm(a)
}
func (w *inputBox) alpha(f float64) {
	w.displayed = max(0, min(1, f))
	native("SetLayeredWindowAttributes", uintptr(w.window), 0, uintptr(float64(w.opacity)*w.displayed), 2)
}
func (w *inputBox) targetOK() bool {
	return gameWindow(w.target, w.pid)
}
func (w *inputBox) close(a *desktop, restoreFocus bool) {
	h := w.window
	restore := restoreFocus && h != 0 && win.GetForegroundWindow() == h && w.targetOK()
	if w.cancel != nil {
		w.cancel()
	}
	if h != 0 {
		win.DestroyWindow(h)
	}
	// WM_ACTIVATE can rearm the timer while DestroyWindow is in progress.
	win.KillTimer(a.root, timerInput)
	if w.font != 0 {
		win.DeleteObject(win.HGDIOBJ(w.font))
	}
	if w.brush != 0 {
		win.DeleteObject(win.HGDIOBJ(w.brush))
	}
	w.surface.free()
	target := w.target
	*w = inputBox{}
	if restore {
		win.SetForegroundWindow(target)
	}
}

var inputIME = windows.NewLazySystemDLL("imm32.dll")

func inputComposing(edit win.HWND) bool {
	ctx, _, _ := inputIME.NewProc("ImmGetContext").Call(uintptr(edit))
	if ctx == 0 {
		return false
	}
	defer inputIME.NewProc("ImmReleaseContext").Call(uintptr(edit), ctx)
	count, _, _ := inputIME.NewProc("ImmGetCompositionStringW").Call(ctx, 8, 0, 0)
	return int32(count) > 0
}
func (w *inputBox) stopCountdown(a *desktop) {
	if !w.expiry.IsZero() {
		w.expiry = time.Time{}
		if w.anim && w.displayed < 1 {
			w.fromAlpha, w.started = w.displayed, time.Now()
		} else {
			w.alpha(1)
		}
		w.status = a.s.tr("Enter 复制并关闭   ·   Esc 关闭", "Enter to copy and close   ·   Esc to close")
		w.tone = inputMuted
		w.redraw(a)
		w.arm(a)
	}
}
func (w *inputBox) key(a *desktop, msg *win.MSG) bool {
	if msg.Message != win.WM_KEYDOWN && msg.Message != win.WM_SYSKEYDOWN {
		return false
	}
	w.stopCountdown(a)
	if msg.WParam != win.VK_RETURN && msg.WParam != win.VK_ESCAPE {
		return false
	}
	if inputComposing(w.edit) {
		return false
	}
	if msg.WParam == win.VK_ESCAPE {
		w.close(a, true)
	} else if msg.LParam&(1<<30) == 0 {
		w.submit(a)
	}
	return true
}
func (w *inputBox) text() string {
	n := win.SendMessage(w.edit, win.WM_GETTEXTLENGTH, 0, 0)
	buf := make([]uint16, n+1)
	win.SendMessage(w.edit, win.WM_GETTEXT, uintptr(len(buf)), ptr(&buf[0]))
	return strings.TrimSpace(windows.UTF16ToString(buf))
}
func (w *inputBox) submit(a *desktop) {
	if w.busy || w.edit == 0 || w.retryCopy != "" {
		return
	}
	w.stopCountdown(a)
	text := w.text()
	if text == "" {
		w.status = a.s.tr("请先写下要发送的消息", "Type your message first")
		w.tone = inputAmber
		w.redraw(a)
		return
	}
	if text == w.result {
		w.copyResult(a, true)
		return
	}
	w.busy = true
	w.status = a.s.tr("翻译中…", "Translating…") + "\n" + a.s.translationModel()
	w.tone = inputMuted
	win.SendMessage(w.edit, win.EM_SETREADONLY, 1, 0)
	w.redraw(a)
	w.arm(a)
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	b, ready := a.backend, a.engineReady
	started := time.Now()
	go func() {
		if ready != nil {
			select {
			case <-ctx.Done():
				return
			case <-ready:
			}
		}
		out, err := b.Translate(ctx, text, true)
		elapsed := time.Since(started).Milliseconds()
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			cancel()
			w.cancel = nil
			w.busy = false
			w.elapsed = elapsed
			win.SendMessage(w.edit, win.EM_SETREADONLY, 0, 0)
			out = strings.TrimSpace(out)
			if a.s.Behavior.SendAfterCopy {
				out = chatText(out)
			}
			if err != nil || out == "" {
				w.status = a.s.tr("翻译失败", "Translation failed")
				if err != nil {
					w.status = err.Error()
				}
				if len([]rune(w.status)) > 44 || strings.Contains(w.status, "\n") {
					a.notice(w.status, true)
				}
				w.tone = inputErr
				w.redraw(a)
				w.arm(a)
				return
			}
			win.SendMessage(w.edit, win.WM_SETTEXT, 0, ptr(u16(out)))
			w.result = out
			win.SendMessage(w.edit, win.EM_SETSEL, 0, ^uintptr(0))
			if win.GetForegroundWindow() == w.window {
				win.SetFocus(w.edit)
			}
			w.copyResult(a, false)
		})
	}()
}
func (w *inputBox) finished(a *desktop, status string, tone uint32, seconds int) {
	w.status = status
	if a.s.Behavior.ShowLatency {
		w.status += fmt.Sprintf("  ·  %d ms", w.elapsed)
	}
	w.tone = tone
	w.delay = time.Duration(seconds) * time.Second
	w.expiry = time.Now().Add(w.delay)
	w.redraw(a)
	w.arm(a)
}

// The system takes ownership of a movable UTF-16 allocation on success.
// Clipboard contention is handled by a bounded window timer, not sleeps.
func inputCopy(hwnd win.HWND, text string) bool {
	if text == "" || !win.OpenClipboard(hwnd) {
		return false
	}
	defer win.CloseClipboard()
	chars := windows.StringToUTF16(strings.ReplaceAll(text, "\x00", ""))
	block := win.GlobalAlloc(2, uintptr(len(chars)*2))
	if block == 0 {
		return false
	}
	dst := win.GlobalLock(block)
	if dst == nil {
		win.GlobalFree(block)
		return false
	}
	copy(unsafe.Slice((*uint16)(dst), len(chars)), chars)
	win.GlobalUnlock(block)
	if !win.EmptyClipboard() || win.SetClipboardData(win.CF_UNICODETEXT, win.HANDLE(block)) == 0 {
		win.GlobalFree(block)
		return false
	}
	return true
}
func (w *inputBox) copyResult(a *desktop, closeOnCopy bool) {
	w.closeOnCopy = closeOnCopy
	w.retryCopy = w.result
	w.copyUntil = time.Now().Add(240 * time.Millisecond)
	w.tryCopy(a)
}
func (w *inputBox) tryCopy(a *desktop) {
	version, ok := w.delivery.copy(a.root, w.retryCopy)
	if !ok && time.Now().Before(w.copyUntil) {
		w.arm(a)
		return
	}
	w.retryCopy = ""
	if ok {
		if w.closeOnCopy {
			w.close(a, true)
			return
		}
		if a.s.Behavior.SendAfterCopy {
			now := time.Now()
			w.forward = &quickForward{at: now.Add(60 * time.Millisecond), deadline: now.Add(2 * time.Second), version: version}
			w.focusUntil = time.Time{}
			w.busy = true
			win.SendMessage(w.edit, win.EM_SETREADONLY, 1, 0)
			w.status = a.s.tr("已复制，正在发送…", "Copied. Sending…")
			w.redraw(a)
			w.arm(a)
			return
		}
		w.finished(a, a.s.tr("✓ 译文已复制 · 3 秒后收起\n按 Enter 关闭", "✓ Copied · closes in 3 s\nEnter to dismiss"), inputMuted, 3)
	} else {
		w.finished(a, a.s.tr("剪贴板正忙 · 5 秒后收起\n按 Enter 重试", "Clipboard in use · closes in 5 s\nEnter to try again"), inputAmber, 5)
	}
}
func (w *inputBox) arm(a *desktop) {
	ms := uint32(0)
	switch {
	case w.window == 0:
	case w.retryCopy != "":
		ms = 24
	case w.forward != nil:
		ms = 25
	case w.anim && (!w.started.IsZero() || !w.expiry.IsZero() || w.busy || w.blend.active()):
		ms = nativeFrameMS
	case !w.focusUntil.IsZero() || !w.expiry.IsZero():
		ms = 100
	}
	if w.timerMS == ms {
		return
	}
	w.timerMS = ms
	if ms != 0 {
		win.SetTimer(a.root, timerInput, ms, 0)
	} else {
		win.KillTimer(a.root, timerInput)
	}
}
func (w *inputBox) tick(a *desktop) {
	if w.window == 0 {
		return
	}
	now := time.Now()
	updateTimer := false
	if w.blend.active() {
		w.blend.step(w.surface, now)
		win.InvalidateRect(w.window, nil, false)
		updateTimer = !w.blend.active()
	}
	if !w.started.IsZero() {
		f := easeNative(now.Sub(w.started), nativeEnter)
		w.alpha(w.fromAlpha + (1-w.fromAlpha)*f)
		if f >= 1 {
			w.started = time.Time{}
			updateTimer = true
		}
	}
	if w.retryCopy != "" {
		w.tryCopy(a)
		return
	}
	if w.forward != nil {
		if done, ok := w.forward.advance(w.delivery, now, w, a.s); done {
			w.close(a, false)
			if !ok {
				a.notice(a.s.tr("自动发送中止，请检查游戏窗口和剪贴板。", "Send stopped. Check the game window and clipboard."), true)
			}
		}
		return
	}
	if !w.focusUntil.IsZero() {
		fg := win.GetForegroundWindow()
		if now.Before(w.focusUntil) && fg != w.window && (fg == 0 || fg == w.target) {
			win.SetForegroundWindow(w.window)
			win.SetFocus(w.edit)
		} else {
			w.focusUntil = time.Time{}
			updateTimer = true
		}
	}
	if !w.expiry.IsZero() {
		after := now.Sub(w.expiry)
		if after >= 0 {
			if !w.anim || after >= 200*time.Millisecond {
				w.close(a, true)
				return
			}
			w.alpha(easeNative(200*time.Millisecond-after, 200*time.Millisecond))
		}
	}
	if w.anim && (w.busy || !w.expiry.IsZero()) {
		r := w.line()
		win.InvalidateRect(w.window, &r, false)
	}
	if updateTimer {
		w.arm(a)
	}
}
func (w *inputBox) line() win.RECT {
	y := w.height - w.p(4)
	if w.busy {
		y = w.p(92)
	}
	return win.RECT{Left: int32(w.p(16)), Top: int32(y), Right: int32(w.width - w.p(16)), Bottom: int32(y + w.p(2))}
}
func (w *inputBox) paint(dc win.HDC, clip win.RECT) {
	if w.surface == nil {
		return
	}
	win.BitBlt(dc, clip.Left, clip.Top, clip.Right-clip.Left, clip.Bottom-clip.Top, w.surface.dc, clip.Left, clip.Top, win.SRCCOPY)
	if w.busy || !w.expiry.IsZero() {
		r := w.line()
		width := r.Right - r.Left
		if w.busy {
			progress := .5
			if w.anim {
				progress = .5 - .5*math.Cos(float64(time.Now().UnixMilli()%1200)*math.Pi/600)
			}
			r.Left += int32(float64(width*3/4) * progress)
			r.Right = r.Left + width/4
		} else if w.anim {
			r.Right = r.Left + int32(float64(width)*max(0, min(1, float64(time.Until(w.expiry))/float64(w.delay))))
		}
		brush := win.GetStockObject(18) // DC_BRUSH
		gdi32.NewProc("SetDCBrushColor").Call(uintptr(dc), 0x2d32e5)
		native("FillRect", uintptr(dc), ptr(&r), uintptr(brush))
	}
}
func (w *inputBox) hit(lp uintptr) int {
	x, y := int32(int16(lp)), int32(int16(lp>>16))
	for i := 1; i <= 2; i++ {
		r := w.controls[i]
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			return i
		}
	}
	return 0
}
func (w *inputBox) proc(a *desktop, hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_CLOSE:
		w.close(a, true)
		return 0
	case win.WM_SETFOCUS:
		if w.edit != 0 {
			win.SetFocus(w.edit)
		}
		return 0
	case win.WM_ACTIVATE:
		if uint16(wp) == 0 {
			w.focusUntil = time.Time{}
			w.arm(a)
		}
		return 0
	case win.WM_DPICHANGED:
		if !w.placing && lp != 0 {
			r := dpiRect(lp)
			w.position(a, r.Left, r.Top)
		}
		return 0
	case win.WM_COMMAND:
		if win.HWND(lp) == w.edit && uint16(wp>>16) == win.EN_CHANGE && w.result != "" && !w.busy {
			w.retryCopy = ""
			w.result = ""
			w.stopCountdown(a)
			w.hint(a.s)
			w.redraw(a)
			w.arm(a)
		}
		return 0
	case win.WM_KEYDOWN:
		if w.key(a, &win.MSG{Message: msg, WParam: wp, LParam: lp}) {
			return 0
		}
	case win.WM_CTLCOLOREDIT, win.WM_CTLCOLORSTATIC:
		win.SetTextColor(win.HDC(wp), 0xffffff)
		win.SetBkColor(win.HDC(wp), 0x463124)
		return uintptr(w.brush)
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		dc := win.BeginPaint(hwnd, &ps)
		w.paint(dc, ps.RcPaint)
		win.EndPaint(hwnd, &ps)
		return 0
	case win.WM_MOUSEMOVE:
		hit := w.hit(lp)
		if hit != w.over {
			if hit != 0 && w.over == 0 {
				t := struct {
					size, flags uint32
					window      win.HWND
					hover       uint32
				}{flags: 2, window: hwnd}
				t.size = uint32(unsafe.Sizeof(t))
				native("TrackMouseEvent", ptr(&t))
			}
			w.over = hit
			w.redraw(a)
		}
		if hit != 0 {
			win.SetCursor(win.LoadCursor(0, win.MAKEINTRESOURCE(32649)))
		}
		return 0
	case win.WM_MOUSELEAVE:
		w.over = 0
		w.redraw(a)
		return 0
	case win.WM_LBUTTONDOWN:
		w.down = w.hit(lp)
		win.SetFocus(w.edit)
		if w.down != 0 {
			win.SetCapture(hwnd)
			w.redraw(a)
		}
		return 0
	case win.WM_CAPTURECHANGED:
		if w.down != 0 {
			w.down = 0
			w.redraw(a)
		}
		return 0
	case win.WM_LBUTTONUP:
		down := w.down
		w.down = 0
		win.ReleaseCapture()
		w.redraw(a)
		if down == w.hit(lp) {
			if down == 1 {
				w.close(a, true)
			} else if down == 2 {
				w.submit(a)
			}
		}
		return 0
	}
	return win.DefWindowProc(hwnd, msg, wp, lp)
}
