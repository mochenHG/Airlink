package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWallpaperPersistence(t *testing.T) {
	dir := t.TempDir()
	a := desktop{local: dir, path: filepath.Join(dir, "settings.json"), s: baseSettings()}
	a.loadWallpapers()
	im := image.NewRGBA(image.Rect(0, 0, 6, 4))
	im.SetRGBA(3, 2, color.RGBA{100, 153, 247, 255})
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, im, nil); err != nil {
		t.Fatal(err)
	}
	uri := jpegPrefix + base64.StdEncoding.EncodeToString(encoded.Bytes())
	s := a.s
	s.UI.Wallpaper = "pending"
	s.Overlay.Wallpaper = "pending"
	s.UI.AccentColor = "#195f97"
	s.Overlay.WallpaperOpacity = .43
	s.normalize()
	if err := a.saveWithWallpapers(&s, map[string]string{"ui": uri, "overlay": uri}); err != nil {
		t.Fatal(err)
	}
	a.s = s
	file := wallpaperPath(dir, s.UI.Wallpaper)
	b, err := os.ReadFile(a.path)
	if err != nil || bytes.Contains(b, []byte("base64")) || !bytes.Contains(b, []byte(s.UI.Wallpaper)) {
		t.Fatal("settings should use only fingerprints")
	}
	if s.UI.Wallpaper != s.Overlay.Wallpaper || s.UI.AccentColor != "#195F97" || a.artwork.overlay == nil {
		t.Fatal("cache")
	}
	loaded, err := loadSettings(a.path)
	if err != nil {
		t.Fatal(err)
	}
	a.s = loaded
	a.loadWallpapers()
	if a.artwork.images["ui"] != uri || a.artwork.overlay == nil || loaded.Overlay.WallpaperOpacity != .43 {
		t.Fatal("failed to restore original wallpaper")
	}
	before := a.artwork.overlay
	s = a.s
	s.UI.Wallpaper = ""
	if err := a.saveWithWallpapers(&s, nil); err != nil || a.artwork.overlay != before {
		t.Fatal("the remaining image should not be redecoded or deleted")
	}
	a.s = s
	if _, err = os.Stat(file); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"pending", "../../other", "file:///private"} {
		s = a.s
		s.UI.Wallpaper = bad
		if err := a.saveWithWallpapers(&s, map[string]string{"ui": jpegPrefix + "c2VjcmV0"}); err == nil {
			t.Fatal("bad photo accepted")
		}
	}
	if len(readWallpaper(dir, a.s.Overlay.Wallpaper)) == 0 {
		t.Fatal("failed save removed existing image")
	}
	s = a.s
	s.Overlay.Wallpaper = ""
	if err := a.saveWithWallpapers(&s, nil); err != nil || a.artwork.overlay != nil {
		t.Fatal("unlink")
	}
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("stale wallpaper")
	}
	a.loadWallpapers()
	if a.artwork.overlay != nil || a.s.Overlay.Wallpaper != "" {
		t.Fatal("missing-file fallback")
	}
}

func TestOverlayFollowsInterfaceWallpaper(t *testing.T) {
	dir := t.TempDir()
	a := desktop{local: dir, path: filepath.Join(dir, "settings.json"), s: baseSettings()}
	a.loadWallpapers()
	makePhoto := func(c color.RGBA) string {
		im := image.NewRGBA(image.Rect(0, 0, 8, 8))
		for y := range 8 {
			for x := range 8 {
				im.SetRGBA(x, y, c)
			}
		}
		var data bytes.Buffer
		if err := jpeg.Encode(&data, im, nil); err != nil {
			t.Fatal(err)
		}
		return jpegPrefix + base64.StdEncoding.EncodeToString(data.Bytes())
	}
	red := makePhoto(color.RGBA{R: 255, A: 255})
	blue := makePhoto(color.RGBA{B: 255, A: 255})
	save := func(ui, override string, pending map[string]string) {
		s := a.s
		s.UI.Wallpaper, s.Overlay.Wallpaper = ui, override
		s.UI.WallpaperOpacity, s.Overlay.WallpaperOpacity = .5, .5
		if err := a.saveWithWallpapers(&s, pending); err != nil {
			t.Fatal(err)
		}
		a.s = s
	}
	check := func(wantRed bool, mix float64) {
		t.Helper()
		if a.artwork.overlay == nil || a.s.overlayImageStrength() != mix {
			t.Fatal("wrong resolved wallpaper or intensity")
		}
		c := a.artwork.overlay.RGBAAt(0, 0)
		if (c.R > c.B) != wantRed {
			t.Fatal("wrong wallpaper selected", c)
		}
	}
	save("pending", "", map[string]string{"ui": red})
	check(true, .25)
	a.loadWallpapers()
	check(true, .25)
	if a.s.Overlay.Wallpaper != "" || a.artwork.images["overlay"] != "" {
		t.Fatal("following the interface should not create a separate override")
	}
	save("pending", "", map[string]string{"ui": blue})
	check(false, .25)
	save(a.s.UI.Wallpaper, "pending", map[string]string{"overlay": red})
	check(true, .5)
	a.loadWallpapers()
	check(true, .5)
	save(a.s.UI.Wallpaper, "", nil)
	check(false, .25)
	a.s.Overlay.Wallpaper = strings.Repeat("a", 64)
	a.loadWallpapers()
	check(false, .25)
	save("", "", nil)
	if a.artwork.overlay != nil {
		t.Fatal("removed wallpaper remained visible")
	}
}

func TestWallpaperPixels(t *testing.T) {
	// A wide stripe must be cropped about its center, rounded and premultiplied.
	im := image.NewRGBA(image.Rect(0, 0, 18, 6))
	for y := range 6 {
		for x := range 18 {
			c := color.RGBA{255, 0, 0, 255}
			if x >= 6 && x < 12 {
				c = color.RGBA{0, 255, 0, 255}
			}
			im.SetRGBA(x, y, c)
		}
	}
	b := dib{w: 8, h: 8, pixels: make([]uint32, 64)}
	b.photoBox(1, 1, 6, 6, 3, 0x80000000, im, 1)
	if b.pixels[0] != 0 || b.pixels[4*8+1] != 0x80008000 || b.pixels[4*8+6] != 0x80008000 {
		t.Fatalf("crop and alpha %x", b.pixels)
	}
	b.photoBox(1, 1, 6, 6, 3, 0x80000000, im, .5)
	if b.pixels[4*8+4] != 0x80004000 {
		t.Fatal("background strength")
	}
	b.photoBox(1, 1, 6, 6, 3, 0x80000000, im, 0)
	if b.pixels[4*8+4] != 0x80000000 {
		t.Fatal("zero strength")
	}
	clear(b.pixels)
	b.photoBox(0, 0, 8, 8, 4, 0xff000000, im, 1)
	if b.pixels[0] != 0 || b.pixels[4*8+4] == 0 {
		t.Fatal("round mask")
	}
}
func TestAppearanceAndSupportTargets(t *testing.T) {
	s := baseSettings()
	s.UI.AccentColor = "url("
	s.UI.WallpaperOpacity = 5
	s.Overlay.WallpaperOpacity = -1
	s.normalize()
	if s.UI.AccentColor != "#D9353A" || s.UI.WallpaperOpacity != 1 || s.Overlay.WallpaperOpacity != 0 {
		t.Fatal("normalization")
	}
	if supportLink("profile") != "https://space.bilibili.com/497707018" || supportLink("feedback") != "https://message.bilibili.com/#/whisper/mid497707018" || supportLink("https://example.invalid") != "" {
		t.Fatal("invalid feedback target")
	}
	if strings.Contains(supportLink("feedback"), "?") {
		t.Fatal("feedback includes a payload")
	}
}
