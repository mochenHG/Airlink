package main

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/lxn/win"
)

// Build real menus without showing one or registering any global shortcuts.
func TestTrayMenuThemes(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	labels := []string{"黑话", "", "Translate a message"}
	for _, dark := range []bool{false, true} {
		m, s := buildTrayMenu(labels, win.POINT{}, 0, dark)
		defer s.free()
		defer win.DestroyMenu(m)
		if m == 0 || (s != nil) != dark || win.GetMenuItemCount(m) != int32(len(labels)) {
			t.Fatal("menu creation failed", dark)
		}
		for i, text := range labels {
			info := win.MENUITEMINFO{FMask: win.MIIM_ID | win.MIIM_DATA | win.MIIM_FTYPE}
			info.CbSize = uint32(unsafe.Sizeof(info))
			if !win.GetMenuItemInfo(m, uint32(i), 1, &info) || (info.FType&win.MFT_SEPARATOR != 0) != (text == "") ||
				(text != "" && info.WID != uint32(i+1)) || (info.FType&win.MFT_OWNERDRAW != 0) != dark {
				t.Fatalf("item %d, dark=%v: %+v", i, dark, info)
			}
			if !dark {
				continue
			}
			var pinned runtime.Pinner
			it := win.MEASUREITEMSTRUCT{CtlType: 1, ItemData: info.DwItemData}
			pinned.Pin(&it)
			handled := s.handle(win.WM_MEASUREITEM, ptr(&it))
			pinned.Unpin()
			if !handled || it.ItemWidth == 0 || (text == "") != (it.ItemHeight < uint32(px(s.dpi, 16))) {
				t.Fatalf("bad menu metrics: %+v", it)
			}
		}
		if dark {
			b := newDIB(int(s.width), int(px(s.dpi, 32)))
			if b == nil {
				t.Fatal("surface")
			}
			defer b.free()
			for state, want := range map[uint32]uint32{0: 0x1c252f, 1: 0x2d3d4d} {
				s.draw(b.dc, win.RECT{Right: int32(b.w), Bottom: int32(b.h)}, labels[0], state)
				gdi32.NewProc("GdiFlush").Call()
				if b.pixels[(b.h/2)*b.w+b.w/2]&0xffffff != want {
					t.Fatal("tray background", state)
				}
			}
		}
	}
}
