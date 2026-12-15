package main

import "time"

const (
	nativeEnter   = 160 * time.Millisecond
	nativeLeave   = 180 * time.Millisecond
	nativeFrameMS = 16
)

func (a *desktop) nativeMotion() bool {
	var enabled int32
	return !a.demo && a.s.UI.Animations && native("SystemParametersInfoW", 0x1042, 0, ptr(&enabled), 0) != 0 && enabled != 0
}

func easeNative(elapsed, duration time.Duration) float64 {
	inverse := 1 - min(1.0, max(0.0, float64(elapsed)/float64(duration)))
	return 1 - inverse*inverse*inverse
}

// An interrupted transition starts from the actual composited frame. Only
// changed premultiplied pixels are touched while animating. No re-layout,
// wallpaper decoding, glyph drawing, or extra GDI surfaces on timer ticks.
type pixelTransition struct {
	start  time.Time
	pixels []changedPixel
}
type changedPixel struct {
	index    int
	from, to uint32
}

func (t *pixelTransition) begin(previous, next *dib, enabled bool, now time.Time) {
	t.pixels = t.pixels[:0]
	if !enabled || previous == nil || next == nil || previous.w != next.w || previous.h != next.h || len(next.pixels) > 1024*1024 {
		*t = pixelTransition{}
		return
	}
	for i, source := range previous.pixels {
		dest := next.pixels[i]
		if source == dest {
			continue
		}
		// Avoid large transient buffers for very large source changes.
		if len(t.pixels) >= 64000 {
			*t = pixelTransition{}
			return
		}
		t.pixels = append(t.pixels, changedPixel{i, source, dest})
	}
	t.start = now
	t.step(next, now)
}

func (t *pixelTransition) active() bool { return len(t.pixels) > 0 }

func (t *pixelTransition) step(dst *dib, now time.Time) {
	if !t.active() {
		return
	}
	weight := uint32(256 * easeNative(now.Sub(t.start), nativeEnter))
	const mask = 0x00ff00ff
	for _, p := range t.pixels {
		rg := (((p.from&mask)*(256-weight) + (p.to&mask)*weight) >> 8) & mask
		ag := (((p.from>>8)&mask)*(256-weight) + ((p.to>>8)&mask)*weight) & (mask << 8)
		dst.pixels[p.index] = rg | ag
	}
	if weight == 256 {
		*t = pixelTransition{}
	}
}
