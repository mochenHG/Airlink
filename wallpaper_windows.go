package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	supportUID        = "497707018"
	jpegPrefix        = "data:image/jpeg;base64,"
	maxWallpaperBytes = 6 << 20
)

func supportLink(action string) string {
	switch action {
	case "feedback":
		return "https://message.bilibili.com/#/whisper/mid" + supportUID
	case "profile":
		return "https://space.bilibili.com/" + supportUID
	}
	return ""
}

func normalizeColor(value, fallback string) string {
	if len(value) == 7 && value[0] == '#' {
		if _, err := hex.DecodeString(value[1:]); err == nil {
			return strings.ToUpper(value)
		}
	}
	return fallback
}

// The settings file contains only content hashes. No absolute source paths,
// browser file permissions or image data are passed to the translation engine.
type wallpaperSet struct {
	images  map[string]string
	overlay *image.RGBA // Resolved native image. Only an explicit override gets its own file ID.
}

func (s Settings) overlayImageStrength() float64 {
	if s.Overlay.Wallpaper == "" {
		return s.UI.WallpaperOpacity * s.Overlay.WallpaperOpacity
	}
	return s.Overlay.WallpaperOpacity
}

func wallpaperID(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func wallpaperPath(local, id string) string {
	if len(id) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(id); err != nil {
		return ""
	}
	return filepath.Join(local, "wallpapers", id+".jpg")
}
func readWallpaper(local, id string) []byte {
	path := wallpaperPath(local, id)
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxWallpaperBytes+1))
	if err != nil || len(data) > maxWallpaperBytes || wallpaperID(data) != id {
		return nil
	}
	return data
}
func decodeWallpaper(data []byte, native bool) (*image.RGBA, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 1920 || cfg.Height > 1920 {
		return nil, errors.New("invalid wallpaper")
	}
	// Decode even the dashboard image before committing it so truncated data is rejected.
	im, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || !native {
		return nil, err
	}
	photo := image.NewRGBA(im.Bounds())
	draw.Draw(photo, photo.Bounds(), im, image.Point{}, draw.Src)
	return photo, nil
}

func (a *desktop) loadWallpapers() {
	a.artwork = wallpaperSet{images: map[string]string{}}
	// Try the override first. A missing or corrupt override also falls back
	// to the interface image, without retaining two full-size RGBA buffers.
	ids := map[string]*string{"ui": &a.s.UI.Wallpaper, "overlay": &a.s.Overlay.Wallpaper}
	for _, key := range []string{"overlay", "ui"} {
		id := ids[key]
		if *id == "" {
			continue
		}
		data := readWallpaper(a.local, *id)
		photo, err := decodeWallpaper(data, a.artwork.overlay == nil)
		if err != nil {
			*id = ""
			continue
		}
		a.artwork.images[key] = jpegPrefix + base64.StdEncoding.EncodeToString(data)
		if photo != nil {
			a.artwork.overlay = photo
		}
	}
}

func (a *desktop) saveWithWallpapers(s *Settings, pending map[string]string) error {
	old := map[string]string{"ui": a.s.UI.Wallpaper, "overlay": a.s.Overlay.Wallpaper}
	next := wallpaperSet{images: map[string]string{}}
	photos := map[string][]byte{}
	invalid := errors.New(s.tr("壁纸无效，请重新选择图片", "Invalid wallpaper. Choose another image."))
	for key, id := range map[string]*string{"ui": &s.UI.Wallpaper, "overlay": &s.Overlay.Wallpaper} {
		if *id == "" {
			continue
		}
		native := key == "overlay" || s.Overlay.Wallpaper == ""
		if *id == old[key] && a.artwork.images[key] != "" {
			next.images[key] = a.artwork.images[key]
			if native {
				next.overlay = a.artwork.overlay
				// Clearing a custom image can expose a previously unused UI image.
				if key == "ui" && old["overlay"] != "" && old["overlay"] != *id {
					photo, err := decodeWallpaper(readWallpaper(a.local, *id), true)
					if err != nil {
						return invalid
					}
					next.overlay = photo
				}
			}
			continue
		}
		uri := pending[key]
		if *id != "pending" || !strings.HasPrefix(uri, jpegPrefix) || len(uri) > len(jpegPrefix)+base64.StdEncoding.EncodedLen(maxWallpaperBytes) {
			return invalid
		}
		data, err := base64.StdEncoding.DecodeString(uri[len(jpegPrefix):])
		if err != nil || len(data) > maxWallpaperBytes {
			return invalid
		}
		photo, err := decodeWallpaper(data, native)
		if err != nil {
			return invalid
		}
		*id = wallpaperID(data)
		next.images[key] = uri
		if native {
			next.overlay = photo
		}
		photos[*id] = data
	}
	// Commit the settings last. Cancelled previews never touch disk, and a failed
	// save cannot orphan the previous settings or remove the original user image.
	var created []string
	committed := false
	defer func() {
		if !committed {
			for _, path := range created {
				_ = os.Remove(path)
			}
		}
	}()
	for id, data := range photos {
		if readWallpaper(a.local, id) != nil {
			continue
		}
		path := wallpaperPath(a.local, id)
		if err := writeFileAtomic(path, ".photo-*", data); err != nil {
			return err
		}
		created = append(created, path)
	}
	if err := saveSettings(a.path, *s); err != nil {
		return err
	}
	committed = true
	a.artwork = next
	for _, id := range old {
		if id != "" && id != s.UI.Wallpaper && id != s.Overlay.Wallpaper && readWallpaper(a.local, id) != nil {
			_ = os.Remove(wallpaperPath(a.local, id))
		}
	}
	return nil
}
