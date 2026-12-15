package main

import (
	"testing"
	"time"
)

func TestNativeMotionReversal(t *testing.T) {
	if (&desktop{demo: true, s: baseSettings()}).nativeMotion() || (&desktop{}).nativeMotion() {
		t.Fatal("motion ran in a demo or with the switch off")
	}
	makeFrame := func(color uint32) *dib { return &dib{w: 2, h: 1, pixels: []uint32{0xff000000, color}} }
	const before, after = 0x80402008, 0xffa08048
	a, b := makeFrame(before), makeFrame(after)
	now := time.Now()
	var blend pixelTransition
	blend.begin(a, b, true, now)
	if len(blend.pixels) != 1 || b.pixels[1] != before {
		t.Fatal("start")
	}
	blend.step(b, now.Add(nativeEnter/2))
	mid := b.pixels[1]
	if mid != 0xef947440 {
		t.Fatalf("premultiplied interpolation %08x", mid)
	}
	blend.begin(b, a, true, now.Add(nativeEnter/2))
	if a.pixels[1] != mid {
		t.Fatal("reversal jumped")
	}
	blend.step(a, now.Add(2*nativeEnter))
	if a.pixels[1] != before || blend.active() {
		t.Fatal("final value")
	}
	b = makeFrame(after)
	blend.begin(a, b, false, now)
	if blend.active() || b.pixels[1] != after {
		t.Fatal("reduced motion")
	}
}
