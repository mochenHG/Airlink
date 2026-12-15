package main

import (
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func highContrastEnabled() bool {
	var hc win.HIGHCONTRAST
	hc.CbSize = uint32(unsafe.Sizeof(hc))
	return !win.SystemParametersInfo(win.SPI_GETHIGHCONTRAST, hc.CbSize, unsafe.Pointer(&hc), 0) ||
		hc.DwFlags&win.HCF_HIGHCONTRASTON != 0
}

// Windows still handles placement, tracking, keyboard navigation and commands.
// These drawing resources live only for the duration of TrackPopupMenu.
type trayMenuStyle struct {
	labels            []string
	dpi               float64
	width             uint32
	font              win.HFONT
	base, hover, line win.HBRUSH
}

func buildTrayMenu(labels []string, pt win.POINT, root win.HWND, dark bool) (win.HMENU, *trayMenuStyle) {
	m := win.CreatePopupMenu()
	if m == 0 {
		return 0, nil
	}
	var style *trayMenuStyle
	if dark {
		style = darkTrayMenu(m, labels, pt, root)
	}
	for i, label := range labels {
		flags := uintptr(0)
		if label == "" {
			flags = win.MF_SEPARATOR
		}
		if native("AppendMenuW", uintptr(m), flags, uintptr(i+1), ptr(u16(label))) == 0 {
			win.DestroyMenu(m)
			style.free()
			return 0, nil
		}
		if style != nil {
			// Retain the native caption and command ID when switching to owner draw.
			info := win.MENUITEMINFO{FMask: win.MIIM_FTYPE | win.MIIM_DATA, FType: uint32(flags) | win.MFT_OWNERDRAW, DwItemData: uintptr(i + 1)}
			info.CbSize = uint32(unsafe.Sizeof(info))
			if !win.SetMenuItemInfo(m, uint32(i), true, &info) {
				win.DestroyMenu(m)
				style.free()
				return buildTrayMenu(labels, pt, root, false)
			}
		}
	}
	return m, style
}

func darkTrayMenu(menu win.HMENU, labels []string, pt win.POINT, root win.HWND) *trayMenuStyle {
	// The taskbar can be on another monitor. POINT is passed by value on x64.
	h := win.HWND(native("WindowFromPoint", uintptr(uint32(pt.X))|uintptr(uint32(pt.Y))<<32))
	if h == 0 {
		h = root
	}
	d := dpi(h)
	f := win.LOGFONT{LfHeight: -px(d, 13), LfWeight: 400, LfCharSet: 1}
	copy(f.LfFaceName[:], windows.StringToUTF16(nativeFace("", false)))
	brush := func(r, g, b byte) win.HBRUSH {
		return win.CreateBrushIndirect(&win.LOGBRUSH{LbColor: win.RGB(r, g, b)})
	}
	s := &trayMenuStyle{labels: labels, dpi: d, font: win.CreateFontIndirect(&f),
		base: brush(0x1c, 0x25, 0x2f), hover: brush(0x2d, 0x3d, 0x4d), line: brush(0x36, 0x44, 0x52)}
	mi := win.MENUINFO{FMask: win.MIM_BACKGROUND | win.MIM_STYLE, DwStyle: win.MNS_NOCHECK, HbrBack: s.base}
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if s.font == 0 || s.base == 0 || s.hover == 0 || s.line == 0 || !win.SetMenuInfo(menu, &mi) {
		s.free()
		return nil
	}
	s.width = uint32(px(d, 136))
	dc := win.GetDC(root)
	if dc != 0 {
		old := win.SelectObject(dc, win.HGDIOBJ(s.font))
		for _, text := range labels {
			var r win.RECT
			win.DrawTextEx(dc, u16(text), -1, &r, win.DT_CALCRECT|win.DT_SINGLELINE|win.DT_NOPREFIX, nil)
			s.width = max(s.width, uint32(r.Right+px(d, 32)))
		}
		win.SelectObject(dc, old)
		win.ReleaseDC(root, dc)
	}
	return s
}

func (s *trayMenuStyle) free() {
	if s == nil {
		return
	}
	for _, obj := range []win.HGDIOBJ{win.HGDIOBJ(s.base), win.HGDIOBJ(s.hover), win.HGDIOBJ(s.line), win.HGDIOBJ(s.font)} {
		if obj != 0 {
			win.DeleteObject(obj)
		}
	}
}

func (s *trayMenuStyle) handle(msg uint32, lp uintptr) bool {
	const menuType = 1 // ODT_MENU
	if msg == win.WM_MEASUREITEM {
		var it win.MEASUREITEMSTRUCT
		readMemory.Call(ptr(&it), lp, unsafe.Sizeof(it))
		if it.CtlType != menuType || it.ItemData == 0 || it.ItemData > uintptr(len(s.labels)) {
			return false
		}
		it.ItemWidth, it.ItemHeight = s.width, uint32(px(s.dpi, 32))
		if s.labels[it.ItemData-1] == "" {
			it.ItemHeight = uint32(px(s.dpi, 9))
		}
		readMemory.Call(lp, ptr(&it), unsafe.Sizeof(it))
		return true
	}
	var it win.DRAWITEMSTRUCT
	readMemory.Call(ptr(&it), lp, unsafe.Sizeof(it))
	if it.CtlType != menuType || it.ItemData == 0 || it.ItemData > uintptr(len(s.labels)) {
		return false
	}
	s.draw(it.HDC, it.RcItem, s.labels[it.ItemData-1], it.ItemState)
	return true
}

func (s *trayMenuStyle) draw(dc win.HDC, r win.RECT, text string, state uint32) {
	native("FillRect", uintptr(dc), ptr(&r), uintptr(s.base))
	pad := px(s.dpi, 12)
	if text == "" {
		r.Left, r.Right = r.Left+pad, r.Right-pad
		r.Top = (r.Top + r.Bottom) / 2
		r.Bottom = r.Top + 1
		native("FillRect", uintptr(dc), ptr(&r), uintptr(s.line))
		return
	}
	saved := win.SaveDC(dc)
	if saved == 0 {
		return
	}
	defer win.RestoreDC(dc, saved)
	// The pinned win package declares ODS_SELECTED as ODS_HOTLIGHT.
	const selectedOrHot = 0x0001 | 0x0040
	if state&selectedOrHot != 0 {
		win.SelectObject(dc, win.GetStockObject(win.NULL_PEN))
		win.SelectObject(dc, win.HGDIOBJ(s.hover))
		x, y := px(s.dpi, 4), px(s.dpi, 2)
		win.RoundRect(dc, r.Left+x, r.Top+y, r.Right-x, r.Bottom-y, pad, pad)
	}
	win.SelectObject(dc, win.HGDIOBJ(s.font))
	win.SetBkMode(dc, win.TRANSPARENT)
	win.SetTextColor(dc, win.RGB(0xed, 0xf3, 0xfa))
	r.Left += pad
	win.DrawTextEx(dc, u16(text), -1, &r, win.DT_VCENTER|win.DT_SINGLELINE|win.DT_NOPREFIX, nil)
}
