package main

import (
	"errors"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
	"image"
	"image/png"
	"os"
	"strconv"
	"strings"
	"sync"
	"unsafe"
)

// Supersample small Chinese text and rounded corners only when content changes.
func (b *dib) half() *dib {
	out := newDIB(b.w/2, b.h/2)
	if out == nil {
		return nil
	}
	const mask = uint32(0x00ff00ff)
	for y := 0; y < out.h; y++ {
		for x := 0; x < out.w; x++ {
			i := 2 * (y*b.w + x)
			a, q, r, s := b.pixels[i], b.pixels[i+1], b.pixels[i+b.w], b.pixels[i+b.w+1]
			rb := ((a & mask) + (q & mask) + (r & mask) + (s & mask) + 0x20002) >> 2
			ag := (((a >> 8) & mask) + ((q >> 8) & mask) + ((r >> 8) & mask) + ((s >> 8) & mask) + 0x20002) >> 2
			out.pixels[y*out.w+x] = (rb & mask) | ((ag & mask) << 8)
		}
	}
	return out
}

// Top-down premultiplied BGRA DIB. Keep the last composed frame while visible;
// countdown and opacity updates never rerun text layout or screenshot capture.
type dib struct {
	dc     win.HDC
	old    win.HGDIOBJ
	bitmap win.HBITMAP
	w, h   int
	pixels []uint32
}

func newDIB(w, h int) *dib {
	if w <= 0 || h <= 0 || w > 32768 || h > 16384 || w*h > 42000000 {
		return nil
	}
	header := win.BITMAPINFOHEADER{BiWidth: int32(w), BiHeight: -int32(h), BiPlanes: 1, BiBitCount: 32}
	header.BiSize = uint32(unsafe.Sizeof(header))
	dc := win.CreateCompatibleDC(0)
	var data unsafe.Pointer
	bitmap := win.CreateDIBSection(dc, &header, 0, &data, 0, 0)
	if bitmap == 0 || data == nil {
		win.DeleteDC(dc)
		return nil
	}
	return &dib{dc, win.SelectObject(dc, win.HGDIOBJ(bitmap)), bitmap, w, h, unsafe.Slice((*uint32)(data), w*h)}
}
func (b *dib) free() {
	if b == nil || b.dc == 0 {
		return
	}
	win.SelectObject(b.dc, b.old)
	win.DeleteObject(win.HGDIOBJ(b.bitmap))
	win.DeleteDC(b.dc)
	b.dc = 0
	b.pixels = nil
}
func (b *dib) rgba(opaque bool) *image.RGBA {
	gdi32.NewProc("GdiFlush").Call()
	im := image.NewRGBA(image.Rect(0, 0, b.w, b.h))
	for i, c := range b.pixels {
		p := im.Pix[i*4:]
		p[0], p[1], p[2], p[3] = byte(c>>16), byte(c>>8), byte(c), byte(c>>24)
		if opaque {
			p[3] = 255
		}
	}
	return im
}
func writePNG(path string, im image.Image) error {
	f, e := os.Create(path)
	if e != nil {
		return e
	}
	if e = png.Encode(f, im); e != nil {
		f.Close()
		return e
	}
	return f.Close()
}
func captureArea(r Region) (image.Image, error) {
	if !r.valid() {
		return nil, errors.New("区域无效 / Invalid region")
	}
	b := newDIB(r.Right-r.Left, r.Bottom-r.Top)
	if b == nil {
		return nil, errors.New("截图区域过大 / Region too large")
	}
	defer b.free()
	src := win.GetDC(0)
	defer win.ReleaseDC(0, src)
	if !win.BitBlt(b.dc, 0, 0, int32(b.w), int32(b.h), src, int32(r.Left), int32(r.Top), win.SRCCOPY|win.CAPTUREBLT) {
		return nil, errors.New("截图失败 / Capture failed")
	}
	return b.rgba(true), nil
}
func parseTint(s string, fallback uint32) uint32 {
	if len(s) != 7 || s[0] != '#' {
		return fallback
	}
	n, e := strconv.ParseUint(s[1:], 16, 24)
	if e != nil {
		return fallback
	}
	return uint32(n)
}
func premul(c, a uint32) uint32 {
	return a<<24 | ((c>>16&255)*a/255)<<16 | ((c>>8&255)*a/255)<<8 | (c&255)*a/255
}
func over(dst, c, a uint32) uint32 {
	if a >= 255 {
		return 0xff000000 | c
	}
	inv := 255 - a
	return ((dst>>24)*inv/255+a)<<24 | (((dst>>16&255)*inv+(c>>16&255)*a)/255)<<16 | (((dst>>8&255)*inv+(c>>8&255)*a)/255)<<8 | ((dst&255)*inv+(c&255)*a)/255
}
func (b *dib) box(x, y, w, h, r int, col uint32) {
	b.photoBox(x, y, w, h, r, col, nil, 0)
}

// Center-crop like CSS background-size:cover. Blend the photo into the
// premultiplied background before drawing text. Fade ticks reuse this DIB.
func (b *dib) photoBox(x, y, w, h, r int, col uint32, photo *image.RGBA, strength float64) {
	if w <= 0 || h <= 0 {
		return
	}
	var columns []int
	var scale, top float64
	alpha := col >> 24
	mix := uint32(min(1, max(0, strength))*255 + .5)
	if photo != nil && mix != 0 && alpha != 0 {
		sw, sh := photo.Rect.Dx(), photo.Rect.Dy()
		scale = min(float64(sw)/float64(w), float64(sh)/float64(h))
		left := (float64(sw) - scale*float64(w-1)) * .5
		top = (float64(sh) - scale*float64(h-1)) * .5
		columns = make([]int, w)
		for i := range columns {
			columns[i] = 4 * min(sw-1, int(left+scale*float64(i)))
		}
	}
	r = min(max(0, r), w/2, h/2)
	for j := max(0, y); j < min(y+h, b.h); j++ {
		off := 0
		dy := max(0, r-min(j-y, y+h-1-j)-1)
		if dy > 0 {
			for off < r && (r-off-1)*(r-off-1)+dy*dy > r*r {
				off++
			}
		}
		left, right := max(0, x+off), min(b.w, x+w-off)
		if left >= right {
			continue
		}
		row := b.pixels[j*b.w+left : j*b.w+right]
		if columns != nil {
			scan := photo.Pix[min(photo.Rect.Dy()-1, int(top+scale*float64(j-y)))*photo.Stride:]
			for k := range row {
				v := columns[left-x+k]
				rgb := uint32(scan[v])<<16 | uint32(scan[v+1])<<8 | uint32(scan[v+2])
				row[k] = mixColor(col, premul(rgb, alpha), mix)
			}
			continue
		}
		for k := range row {
			row[k] = col
		}
	}
}

func mixColor(a, b, mix uint32) uint32 {
	channel := func(shift uint) uint32 { return (((a>>shift&255)*(255-mix) + (b>>shift&255)*mix + 127) / 255) << shift }
	return a&0xff000000 | channel(16) | channel(8) | channel(0)
}

type inkSurface struct {
	*dib
	mask     *dib
	fonts    map[win.LOGFONT]win.HFONT
	original win.HGDIOBJ
}

func newInk(w, h int) *inkSurface {
	b := newDIB(w, h)
	mask := newDIB(w, h)
	if b == nil || mask == nil {
		b.free()
		mask.free()
		return nil
	}
	win.SetBkMode(mask.dc, win.TRANSPARENT)
	win.SetTextColor(mask.dc, 0xffffff)
	return &inkSurface{dib: b, mask: mask, fonts: map[win.LOGFONT]win.HFONT{}}
}
func (c *inkSurface) done() {
	if c.original != 0 {
		win.SelectObject(c.mask.dc, c.original)
	}
	for _, f := range c.fonts {
		win.DeleteObject(win.HGDIOBJ(f))
	}
	c.mask.free()
}

// GDI exposes each weight in some PingFang distributions as a separate
// legacy family. Verify the selected face instead of accepting a silent fallback.
var pingFang = sync.OnceValue(func() [2]string {
	faces := [2]string{"Microsoft YaHei UI", "Microsoft YaHei UI"}
	dc := win.CreateCompatibleDC(0)
	if dc == 0 {
		return faces
	}
	defer win.DeleteDC(dc)
	for i, names := range [][]string{{"PingFang SC Regular", "苹方 常规", "PingFang SC"}, {"PingFang SC Bold", "苹方 粗体", "PingFang SC"}} {
		for _, name := range names {
			f := win.LOGFONT{LfHeight: -18, LfCharSet: 1, LfWeight: 400}
			copy(f.LfFaceName[:], windows.StringToUTF16(name))
			font := win.CreateFontIndirect(&f)
			if font == 0 {
				continue
			}
			prev := win.SelectObject(dc, win.HGDIOBJ(font))
			var buf [64]uint16
			gdi32.NewProc("GetTextFaceW").Call(uintptr(dc), uintptr(len(buf)), ptr(&buf[0]))
			actual := windows.UTF16ToString(buf[:])
			win.SelectObject(dc, prev)
			win.DeleteObject(win.HGDIOBJ(font))
			if strings.HasPrefix(actual, "PingFang") || strings.HasPrefix(actual, "苹方") {
				faces[i] = actual
				break
			}
		}
	}
	return faces
})

func nativeFace(name string, bold bool) string {
	if name != "" && name != "PingFang SC" {
		return name
	}
	if bold {
		return pingFang()[1]
	}
	return pingFang()[0]
}

func (c *inkSurface) font(name string, sz int, bold bool) {
	name = nativeFace(name, bold)
	f := win.LOGFONT{LfHeight: -int32(sz), LfWeight: 400, LfCharSet: 1, LfQuality: 4}
	if bold && name != pingFang()[0] && name == pingFang()[1] {
		f.LfWeight = 400
	} else if bold {
		f.LfWeight = 600
	}
	for i, ch := range []rune(name) {
		if i >= 31 {
			break
		}
		f.LfFaceName[i] = uint16(ch)
	}
	face, ok := c.fonts[f]
	if !ok {
		face = win.CreateFontIndirect(&f)
		c.fonts[f] = face
	}
	prev := win.SelectObject(c.mask.dc, win.HGDIOBJ(face))
	if c.original == 0 {
		c.original = prev
	}
}
func (c *inkSurface) measure(text string, maxWidth int, flags uint32) (int, int) {
	rc := win.RECT{Right: int32(maxWidth)}
	win.DrawTextEx(c.mask.dc, u16(text), -1, &rc, win.DT_CALCRECT|win.DT_NOPREFIX|flags, nil)
	return int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)
}
func (c *inkSurface) text(text string, x, y, w, h int, color, opacity, flags uint32) {
	if w <= 0 || h <= 0 || strings.TrimSpace(text) == "" {
		return
	}
	rc := win.RECT{Left: int32(x), Top: int32(y), Right: int32(x + w), Bottom: int32(y + h)}
	win.DrawTextEx(c.mask.dc, u16(text), -1, &rc, win.DT_NOPREFIX|flags, nil)
	gdi32.NewProc("GdiFlush").Call()
	for j := max(0, y); j < min(y+h, c.h); j++ {
		for i := j*c.w + max(x, 0); i < j*c.w+min(c.w, x+w); i++ {
			if v := c.mask.pixels[i] & 255; v > 0 {
				c.pixels[i] = over(c.pixels[i], color, v*opacity/255)
				c.mask.pixels[i] = 0
			}
		}
	}
}
func (b *dib) show(h win.HWND, x, y int, alpha byte) {
	pos := win.POINT{X: int32(x), Y: int32(y)}
	src := win.POINT{}
	size := win.SIZE{CX: int32(b.w), CY: int32(b.h)}
	blend := win.BLENDFUNCTION{SourceConstantAlpha: alpha, AlphaFormat: 1}
	native("UpdateLayeredWindow", uintptr(h), 0, ptr(&pos), ptr(&size), uintptr(b.dc), ptr(&src), 0, ptr(&blend), 2)
}
