package main

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"os"
	"strings"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

func TestOCRDecode(t *testing.T) {
	keys := []string{"", "a", "b"}
	scores := []float32{0, 1, 0, 0, 1, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1}
	if got := decodeOCR(scores, keys); got != "aab" {
		t.Fatalf("CTC repeats: got %q", got)
	}
	if got := decodeOCR([]float32{.2, .45, .35}, keys); got != "" {
		t.Fatalf("accepted low-confidence result %q", got)
	}
}

func TestOCRCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ocrLines(ctx, image.NewRGBA(image.Rect(0, 0, 400, 160)), "en", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled before loading models: got %v", err)
	}
}

// Set WT_OCR_TEST_DIR to a writable directory containing the downloaded models.
// The test uses the same embedded DLL, detector and recognizer as the executable.
func TestOCROffline(t *testing.T) {
	dir := os.Getenv("WT_OCR_TEST_DIR")
	if dir == "" {
		t.Skip("set WT_OCR_TEST_DIR to test installed offline models")
	}
	img := image.NewRGBA(image.Rect(5, 7, 250, 90))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{22, 24, 30, 255}), image.Point{}, draw.Src)
	drawer := font.Drawer{Dst: img, Src: image.White, Face: basicfont.Face7x13}
	for i, line := range []string{"Hello player", "Welcome back"} {
		drawer.Dot = fixed.P(15, 30+i*32)
		drawer.DrawString(line)
	}
	lines, err := ocrLines(context.Background(), img, "auto", dir)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ToLower(strings.ReplaceAll(strings.Join(lines, "/"), " ", ""))
	if got != "helloplayer/welcomeback" {
		t.Fatalf("unexpected OCR text or reading order: %q", lines)
	}
}
