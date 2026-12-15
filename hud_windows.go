package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/lxn/win"
	"image"
	"image/png"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type chatHUD struct {
	window              win.HWND
	open, anim          bool
	rev                 uint64
	cancel              context.CancelFunc
	last                ChatSnapshot
	frame               *dib
	x, y                int
	shown, previous     time.Time
	remaining, duration time.Duration
	closing             bool
	alpha, fromAlpha    float64
	dy, fromDY          float64
	blend               pixelTransition
	interval            uint32
}
type lineLayout struct {
	line                                ChatLine
	label                               string
	tint, bg                            uint32
	badge, name, height, body, original int
}

const singleLine = win.DT_SINGLELINE | win.DT_VCENTER | win.DT_END_ELLIPSIS

func chatColor(s Settings, row ChatLine) (string, uint32, uint32) {
	label := row.Mode
	switch strings.ToLower(row.Mode) {
	case "team":
		label = s.tr("队伍", "TEAM")
	case "squad":
		label = s.tr("小队", "SQUAD")
	case "all":
		label = s.tr("全体", "ALL")
	case "":
		label = s.tr("聊天", "CHAT")
	}
	// "All" describes the audience. Both teams can speak there.
	if row.Enemy {
		return label, 0xffb9b9, 0x762e38
	}
	return label, 0xafd8ff, 0x214977
}
func layoutChat(s Settings, rows []ChatLine, msg string, width, font int, d float64) ([]lineLayout, int) {
	m := newInk(1, 1)
	if m == nil {
		return nil, 0
	}
	defer m.free()
	defer m.done()
	scale := func(x int) int { return int(px(d, x)) }
	if len(rows) == 0 {
		m.font(s.Overlay.FontFamily, font, false)
		_, h := m.measure(msg, width, win.DT_WORDBREAK)
		return nil, h
	}
	var lines []lineLayout
	total := 0
	for _, row := range rows {
		item := lineLayout{line: row}
		item.label, item.tint, item.bg = chatColor(s, row)
		m.font("", scale(11), true)
		w, _ := m.measure(item.label, width, win.DT_SINGLELINE)
		item.badge = min(width/4, w+scale(16))
		if row.Sender != "" {
			m.font("", min(font, scale(15)), true)
			n, _ := m.measure(row.Sender+":", width, win.DT_SINGLELINE)
			item.name = min(width/3, n+scale(3))
		}
		m.font(s.Overlay.FontFamily, font, false)
		_, h := m.measure(row.Text, max(1, width-item.name-item.badge-scale(26)), win.DT_WORDBREAK)
		item.body = max(h, scale(23))
		if row.Original != "" {
			m.font("", scale(12), false)
			_, item.original = m.measure(row.Original, width-scale(10), win.DT_WORDBREAK)
		}
		item.height = item.body + item.original + scale(5)
		total += item.height
		lines = append(lines, item)
	}
	return lines, total
}

func renderChat(s Settings, w, h, maxH int, d float64, rows []ChatLine, message, status string, bad bool, photo *image.RGBA) *dib {
	if d < 1.75 && w >= 64 && h >= 36 && w*max(h, maxH) <= 2200000 {
		full := renderChat(s, 2*w, 2*h, 2*maxH, 2*d, rows, message, status, bad, photo)
		if full != nil {
			defer full.free()
			if half := full.half(); half != nil {
				return half
			}
		}
	}
	w = max(w, 64)
	h = max(h, 36)
	maxH = max(maxH, h)
	scale := func(x int) int { return int(px(d, x)) }
	o := s.Overlay
	pad := min(w/5, max(0, int(o.Padding*d)))
	width := w - 2*pad
	font := overlayFontPixels(o.FontSize, d, w, h, o.AutoScaleFont)
	if !o.ShowStatus {
		status = ""
	}
	footer := 0
	if status != "" {
		footer = scale(23)
	}
	var lines []lineLayout
	var body int
	for {
		lines, body = layoutChat(s, rows, message, width, font, d)
		if body+2*pad+footer <= h || font <= int(o.MinFontSize*d) || o.OverflowMode != "shrink" && body+2*pad+footer <= maxH {
			break
		}
		font--
	}
	h = min(maxH, max(h, body+2*pad+footer))
	c := newInk(w, h)
	if c == nil {
		return nil
	}
	defer c.done()
	edge := min(w/2, h/2, int(math.Round(o.BorderThickness*d)))
	radius := int(o.CornerRadius * d)
	bg := parseTint(o.BgColor, 0x18212f)
	if edge > 0 {
		c.box(0, 0, w, h, radius, premul(parseTint(o.BorderColor, 0xffffff), 215))
	}
	c.photoBox(edge, edge, w-2*edge, h-2*edge, radius-edge, premul(bg, uint32(o.BgOpacity*255+.5)), photo, s.overlayImageStrength())
	if len(rows) > 0 {
		y := pad
		free := max(0, h-pad*2-body-footer)
		if o.VerticalAlign == "bottom" {
			y += free
		} else if o.VerticalAlign == "center" {
			y += free / 2
		}
		for index, item := range lines {
			if body > h-pad*2-footer && index < len(lines)-1 {
				body -= item.height
				continue
			}
			opacity := uint32(255)
			if item.line.Radio {
				opacity = 140
			}
			bar := uint32(0x65b5ff)
			left := pad
			if o.TextAlign != "left" {
				c.font(o.FontFamily, font, false)
				lineWidth, _ := c.measure(item.line.Text, width, win.DT_SINGLELINE)
				gap := max(0, width-item.badge-item.name-scale(26)-lineWidth)
				if o.TextAlign == "right" {
					left += gap
				} else if o.TextAlign == "center" {
					left += gap / 2
				}
			}
			if item.line.Enemy {
				bar = 0xff6066
			}
			c.box(left, y, scale(2), item.height-scale(5), 1, premul(bar, opacity))
			x := left + scale(10)
			lineH := min(item.body, max(scale(23), font*14/10))
			c.box(x, y+(lineH-scale(18))/2, item.badge, scale(18), scale(9), premul(item.bg, opacity))
			c.font("", scale(11), true)
			c.text(item.label, x, y, item.badge, lineH, item.tint, opacity, singleLine|win.DT_CENTER)
			x += item.badge + scale(8)
			if item.name > 0 {
				c.font("", min(font, scale(15)), true)
				c.text(item.line.Sender+":", x, y, item.name, lineH, item.tint, opacity, singleLine)
				x += item.name + scale(8)
			}
			c.font(o.FontFamily, font, false)
			flags := uint32(win.DT_WORDBREAK)
			if item.body == lineH {
				flags = singleLine
			}
			if o.TextShadow {
				c.text(item.line.Text, x+1, y+1, w-x-pad, min(item.body, h-pad-y-footer), 0, opacity*4/5, flags)
			}
			c.text(item.line.Text, x, y, w-x-pad, min(item.body, h-pad-y-footer), parseTint(o.TextColor, 0xffffff), opacity, flags)
			if item.original > 0 {
				c.font("", scale(12), false)
				c.text(item.line.Original, pad+scale(10), y+item.body, width-scale(10), item.original, 0xbac8d9, opacity, win.DT_WORDBREAK)
			}
			y += item.height
		}
	} else {
		y := pad
		free := max(0, h-pad*2-body-footer)
		if o.VerticalAlign == "bottom" {
			y += free
		} else if o.VerticalAlign != "top" {
			y += free / 2
		}
		flags := uint32(win.DT_WORDBREAK)
		if o.TextAlign == "center" {
			flags |= win.DT_CENTER
		} else if o.TextAlign == "right" {
			flags |= win.DT_RIGHT
		}
		if bad {
			c.box(pad, y+font/2, scale(8), scale(8), scale(4), 0xfff15254)
			pad += scale(14)
			width -= scale(14)
		}
		c.font(o.FontFamily, font, false)
		if o.TextShadow {
			c.text(message, pad+1, y+1, width, body, 0, 205, flags)
		}
		c.text(message, pad, y, width, min(body, h-y-footer), parseTint(o.TextColor, 0xffffff), 255, flags)
	}
	if status != "" {
		c.font("", scale(11), false)
		c.text(status, pad, h-pad-scale(18), width, scale(18), 0xbac8d9, 255, singleLine|win.DT_RIGHT)
	}
	return c.dib
}

// A chat source selects how text arrives. It never overrides the translation engine.
func (s Settings) translationModel() string {
	if s.Local.Enabled {
		return "Hy-MT2-1.8B"
	}
	return s.API.Model
}

func (s Settings) f8Model() string {
	if s.Prompt.OutputMode == "ocr" {
		if s.WarThunder.Enabled {
			return s.tr("原文", "Original")
		}
		if s.Local.Enabled || s.API.requiresOCR() {
			return "OCR"
		}
	}
	return s.translationModel()
}

func (a *desktop) toggleChat() {
	h := &a.hud
	if h.open {
		h.dismiss(a)
		return
	}
	// A new capture must never contain a fading preview of the prior one.
	if h.closing && !a.s.WarThunder.Enabled {
		h.hide(a)
	}
	if !a.s.WarThunder.Enabled && !a.s.Region.valid() {
		a.picker.start(a)
		return
	}
	h.open = true
	h.rev++
	if a.s.WarThunder.Enabled {
		a.backend.Refresh()
		h.chat(a, true)
		return
	}
	rev := h.rev
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	s, b, ready := a.s, a.backend, a.engineReady
	go func() {
		start := time.Now()
		im, err := captureArea(s.Region)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if h.open && rev == h.rev {
				h.present(a, nil, s.tr("正在识别…", "Reading text…"), "", false, true)
			}
		})
		var result string
		if err == nil && (s.Local.Enabled || s.API.requiresOCR()) {
			var lines []string
			lines, err = ocrLines(ctx, im, s.Prompt.SourceLanguage, filepath.Join(a.local, "ocr"))
			if err == nil && len(lines) == 0 {
				err = errors.New(s.tr("没有识别到文字", "No text detected"))
			}
			if err == nil && s.Prompt.OutputMode != "ocr" {
				if ready != nil {
					select {
					case <-ready:
					case <-ctx.Done():
						return
					}
				}
				for i, line := range lines {
					progress := fmt.Sprintf(s.tr("翻译中…  %d / %d", "Translating…  %d / %d"), i+1, len(lines))
					a.post(func() {
						if h.open && rev == h.rev {
							h.present(a, nil, progress, s.translationModel(), false, true)
						}
					})
					var text string
					text, err = b.Translate(ctx, line, false)
					if err != nil {
						break
					}
					if s.Prompt.OutputMode == "bilingual" {
						text = line + " ⇢ " + text
					}
					lines[i] = text
				}
			}
			result = strings.Join(lines, "\n")
		} else if err == nil {
			var buf bytes.Buffer
			err = png.Encode(&buf, im)
			if err == nil {
				result, err = b.TranslateImage(ctx, buf.Bytes())
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			result = err.Error()
		}
		status := s.f8Model()
		if s.Behavior.ShowLatency {
			status = fmt.Sprintf("%d ms · %s", time.Since(start).Milliseconds(), status)
		}
		a.post(func() {
			if h.open && h.rev == rev {
				h.present(a, nil, result, status, err != nil, false)
			}
		})
	}()
}
func (h *chatHUD) chat(a *desktop, force bool) {
	snap := a.backend.Snapshot()
	if !force && reflect.DeepEqual(h.last, snap) {
		return
	}
	h.last = snap
	if !snap.Connected && snap.Error != "" {
		h.present(a, nil, snap.Error, "", true, false)
		return
	}
	text := a.s.tr("本局暂无聊天", "No messages in this match")
	status := a.s.f8Model()
	if snap.Pending {
		text = a.s.tr("翻译中…", "Translating…")
		status = text + " · " + status
	}
	if snap.Error != "" {
		text = snap.Error
		if len(snap.Lines) > 0 {
			status = snap.Error
		}
	}
	if len(snap.Lines) > 0 && !snap.Pending && snap.Error == "" {
		if ms := snap.Lines[len(snap.Lines)-1].ElapsedMs; ms > 0 && a.s.Behavior.ShowLatency {
			status = fmt.Sprintf("%d ms · %s", ms, status)
		}
	}
	h.present(a, snap.Lines, text, status, snap.Error != "" && len(snap.Lines) == 0, snap.Pending)
}
func (h *chatHUD) present(a *desktop, rows []ChatLine, msg, status string, bad, pending bool) {
	if !h.open {
		return
	}
	style := uint32(win.WS_EX_LAYERED | win.WS_EX_TOPMOST | win.WS_EX_TOOLWINDOW | win.WS_EX_NOACTIVATE)
	if a.s.Overlay.ClickThrough {
		style |= win.WS_EX_TRANSPARENT
	}
	if h.window == 0 {
		h.window = createWindow(appName+a.s.tr(" · 聊天译文", " · Chat"), win.WS_POPUP, style, 0)
	} else {
		win.SetWindowLong(h.window, win.GWL_EXSTYLE, int32(style))
	}
	affinity := uintptr(0)
	if a.s.Overlay.ExcludeFromCapture {
		affinity = 0x11
	}
	native("SetWindowDisplayAffinity", uintptr(h.window), affinity)
	r := a.s.Region
	if !r.valid() {
		work := workArea(0)
		r = Region{true, int(work.Left) + 24, int(work.Bottom) - 220, int(work.Left) + 484, int(work.Bottom) - 40}
	}
	width, height := r.Right-r.Left, r.Bottom-r.Top
	if width > 16384 || height > 10000 || width*height > 24000000 {
		h.hide(a)
		a.notice("Invalid capture area", true)
		return
	}
	if a.demo {
		r.Left, r.Top = -24000, -24000
	}
	if h.frame == nil {
		win.SetWindowPos(h.window, win.HWND_TOPMOST, int32(r.Left), int32(r.Top), int32(width), int32(height), win.SWP_NOACTIVATE)
	}
	area := workArea(h.window)
	b := renderChat(a.s, width, height, int(area.Bottom-area.Top), dpi(h.window), rows, msg, status, bad, a.artwork.overlay)
	if b == nil {
		h.hide(a)
		return
	}
	h.x = max(int(area.Left), min(int(area.Right)-width, r.Left))
	h.y = max(int(area.Top), min(int(area.Bottom)-b.h, r.Top))
	if a.demo {
		h.x, h.y = -24000, -24000
	}
	now := time.Now()
	h.anim = a.nativeMotion()
	h.blend.begin(h.frame, b, h.anim, now)
	if h.frame == nil {
		h.alpha, h.dy = 0, float64(px(dpi(h.window), 8))
	}
	if h.frame == nil || h.closing || h.dy < 0 {
		h.fromAlpha, h.fromDY, h.shown = h.alpha, h.dy, now
	}
	h.closing = false
	h.frame.free()
	h.frame = b
	h.previous = time.Time{}
	h.duration = time.Duration(a.s.Overlay.AutoHideSeconds * float64(time.Second))
	if pending {
		h.duration = 0
	} else if bad {
		h.duration = 3 * time.Second
	}
	h.remaining = h.duration
	h.tick(a)
	win.ShowWindow(h.window, win.SW_SHOWNOACTIVATE)
}
func (h *chatHUD) setInterval(a *desktop, ms uint32) {
	if h.interval == ms {
		return
	}
	h.interval = ms
	if ms == 0 {
		win.KillTimer(a.root, timerHUD)
	} else {
		win.SetTimer(a.root, timerHUD, ms, 0)
	}
}
func (h *chatHUD) tick(a *desktop) {
	if h.frame == nil {
		return
	}
	b := h.frame
	now := time.Now()
	if h.closing {
		if !h.anim || now.Sub(h.shown) >= nativeLeave {
			h.hide(a)
			return
		}
		t := easeNative(now.Sub(h.shown), nativeLeave)
		h.alpha = h.fromAlpha * (1 - t)
		h.dy = h.fromDY - (4+h.fromDY)*t
		b.show(h.window, h.x, h.y+int(math.Round(h.dy)), byte(h.alpha*255))
		return
	}
	if !h.open {
		return
	}
	initial := h.previous.IsZero()
	elapsed := time.Duration(0)
	if !initial {
		elapsed = now.Sub(h.previous)
	}
	h.previous = now
	h.alpha, h.dy = 1, 0
	moving := h.blend.active()
	if h.anim {
		h.blend.step(b, now)
		t := easeNative(now.Sub(h.shown), nativeEnter)
		h.alpha = h.fromAlpha + (1-h.fromAlpha)*t
		h.dy = h.fromDY * (1 - t)
		moving = moving || t < 1
	}
	if h.duration > 0 {
		var pt win.POINT
		pause := !a.s.Overlay.ClickThrough && win.GetCursorPos(&pt) && int(pt.X) >= h.x && int(pt.X) < h.x+b.w && int(pt.Y) >= h.y && int(pt.Y) < h.y+b.h
		if !pause {
			h.remaining -= elapsed
		}
		if h.remaining <= 0 {
			h.hide(a)
			return
		}
		if h.anim {
			if end := min(nativeLeave, h.duration/2); h.remaining < end {
				progress := easeNative(h.remaining, end)
				h.alpha *= progress
				h.dy -= 4 * (1 - progress)
				moving = true
			}
			if pause && !initial && !moving && h.interval != nativeFrameMS {
				return
			}
			width := max(0, b.w-24)
			b.box(12, b.h-3, width, 2, 0, 0x38303440)
			b.box(12, b.h-3, int(float64(width)*float64(h.remaining)/float64(h.duration)), 2, 0, 0x99929292)
		} else if !initial {
			return
		}
	}
	switch {
	case moving:
		h.setInterval(a, nativeFrameMS)
	case h.duration > 0:
		h.setInterval(a, 32)
	default:
		h.setInterval(a, 0)
	}
	b.show(h.window, h.x, h.y+int(math.Round(h.dy)), byte(h.alpha*255))
}
func (h *chatHUD) stop() {
	h.open = false
	h.rev++
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.last = ChatSnapshot{}
	h.blend = pixelTransition{}
}
func (h *chatHUD) dismiss(a *desktop) {
	if h.closing {
		return
	}
	if !h.anim || !a.nativeMotion() || h.frame == nil || h.alpha <= 0 {
		h.hide(a)
		return
	}
	h.stop()
	h.closing = true
	h.fromAlpha, h.fromDY, h.shown = h.alpha, h.dy, time.Now()
	h.setInterval(a, nativeFrameMS)
}
func (h *chatHUD) hide(a *desktop) {
	h.stop()
	h.closing = false
	h.setInterval(a, 0)
	if h.window != 0 {
		win.ShowWindow(h.window, win.SW_HIDE)
	}
	h.frame.free()
	h.frame = nil
}

type notificationMotion struct {
	frame     *dib
	x, y      int
	start     time.Time
	anim      bool
	blend     pixelTransition
	replacing bool
}

const noticeLife = 2700 * time.Millisecond

func (a *desktop) notice(text string, bad bool) {
	if a.demo {
		return
	}
	area := workArea(a.root)
	if a.toast == 0 {
		a.toast = createWindow(appName, win.WS_POPUP, win.WS_EX_NOACTIVATE|win.WS_EX_TOPMOST|win.WS_EX_TOOLWINDOW|win.WS_EX_LAYERED|win.WS_EX_TRANSPARENT, 0)
	}
	s := a.s
	s.Overlay = baseSettings().Overlay
	s.Overlay.FontSize = 14
	s.Overlay.BgOpacity = .96
	s.Overlay.AutoScaleFont = false
	b := renderChat(s, 380, 48, 220, 1, nil, text, "", bad, nil)
	if b == nil {
		return
	}
	t := &a.toastVisual
	t.anim = a.nativeMotion()
	t.replacing = t.frame != nil
	t.start = time.Now()
	t.blend.begin(t.frame, b, t.anim, t.start)
	t.frame.free()
	t.frame = b
	t.x, t.y = int(area.Right)-b.w-20, int(area.Bottom)-b.h-20
	a.tickNotice()
	win.ShowWindow(a.toast, win.SW_SHOWNOACTIVATE)
}
func (a *desktop) tickNotice() {
	t := &a.toastVisual
	if t.frame == nil {
		return
	}
	now := time.Now()
	age := now.Sub(t.start)
	left := noticeLife - age
	if left <= 0 {
		a.hideNotice()
		return
	}
	x, y, alpha := t.x, t.y, 1.0
	// A single wakeup covers the static part of the notification.
	ms := uint32(max(1, left.Milliseconds()))
	if t.anim {
		const enter = 240 * time.Millisecond
		const leave = 200 * time.Millisecond
		switch {
		case age < enter:
			if !t.replacing {
				alpha = easeNative(age, enter)
				y += int(math.Round(16 * (1 - alpha)))
			}
			ms = nativeFrameMS
		case left < leave:
			alpha = easeNative(left, leave)
			x += int(math.Round(18 * (1 - alpha)))
			ms = nativeFrameMS
		default:
			ms = uint32(max(1, (left - leave).Milliseconds()))
		}
		t.blend.step(t.frame, now)
	}
	t.frame.show(a.toast, x, y, byte(255*alpha))
	win.SetTimer(a.root, timerToast, ms, 0)
}
func (a *desktop) hideNotice() {
	win.KillTimer(a.root, timerToast)
	a.toastVisual.frame.free()
	a.toastVisual = notificationMotion{}
	if a.toast != 0 {
		win.ShowWindow(a.toast, win.SW_HIDE)
	}
}
