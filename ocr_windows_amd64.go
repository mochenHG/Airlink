package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/image/draw"
)

// Keep one detector and only the currently selected recognizer in memory.
// Serializing calls also prevents two capture requests from oversubscribing game CPUs.
var ocrGate = make(chan struct{}, 1)
var ocrCache struct {
	api                         *ocrRuntime
	detector, recognizer        *ocrSession
	directory, recognitionModel string
	keys                        []string
}

func ocrLines(ctx context.Context, img image.Image, language, ocrDir string) ([]string, error) {
	if img == nil || img.Bounds().Empty() {
		return nil, errors.New("OCR: empty screen selection")
	}
	select {
	case ocrGate <- struct{}{}:
		defer func() { <-ocrGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := prepareOCR(ctx, language, ocrDir); err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	// A Windows BGRX capture can contain undefined alpha bytes. Treat the
	// screenshot as opaque before the scaler premultiplies the color channels.
	switch src := img.(type) {
	case *image.RGBA:
		img = opaqueOCRImage(src.Pix, src.Stride, bounds)
	case *image.NRGBA:
		img = opaqueOCRImage(src.Pix, src.Stride, bounds)
	}
	w, h := bounds.Dx(), bounds.Dy()
	scale := min(1536/float64(max(w, h)), max(1, 736/float64(min(w, h))))
	aligned := func(size int) int { return max(1, int(math.Round(float64(size)*scale/32))) * 32 }
	detectorInput := resizeOCR(img, bounds, aligned(w), aligned(h))
	var boxes []image.Rectangle
	err := ocrCache.detector.run(ctx, detectorInput, func(shape []int64, pixels []float32) error {
		if len(shape) != 4 || shape[0] != 1 || shape[1] != 1 {
			return fmt.Errorf("OCR: invalid detector dimensions %v", shape)
		}
		boxes = ocrBoxes(pixels, int(shape[3]), int(shape[2]), bounds)
		return nil
	})
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, box := range boxes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lineInput := resizeOCR(img, box, min(2048, max(16, box.Dx()*48/box.Dy())), 48)
		err = ocrCache.recognizer.run(ctx, lineInput, func(shape []int64, scores []float32) error {
			if len(shape) != 3 || shape[0] != 1 || shape[2] != int64(len(ocrCache.keys)) {
				return fmt.Errorf("OCR: recognizer dimensions %v do not match dictionary (%d)", shape, len(ocrCache.keys))
			}
			if line := decodeOCR(scores, ocrCache.keys); line != "" {
				lines = append(lines, line)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return lines, ctx.Err()
}

func prepareOCR(ctx context.Context, language, dir string) error {
	model, dictionary := "PP-OCRv6_rec_small.onnx", "ppocrv6_dict.txt"
	switch strings.ToLower(language) {
	case "ru":
		model, dictionary = "eslav_PP-OCRv5_rec_mobile.onnx", "ppocrv5_eslav_dict.txt"
	case "ko":
		model, dictionary = "korean_PP-OCRv5_rec_mobile.onnx", "ppocrv5_korean_dict.txt"
	}
	const detector = "PP-OCRv6_det_small.onnx"
	cache := &ocrCache
	if cache.directory == dir && cache.recognitionModel == model {
		return nil
	}
	for _, file := range []string{detector, model, dictionary} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			return fmt.Errorf("OCR: %w", err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, dictionary))
	if err != nil {
		return err
	}
	text := strings.TrimPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\uFEFF")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return fmt.Errorf("OCR: empty dictionary %s", dictionary)
	}
	if cache.api == nil {
		cache.api, err = openOCRRuntime(dir)
		if err != nil {
			return err
		}
	}
	if cache.directory != dir || cache.detector == nil {
		session, err := cache.api.newSession(filepath.Join(dir, detector))
		if err != nil {
			return err
		}
		cache.detector.close()
		cache.recognizer.close()
		cache.directory, cache.detector = dir, session
		cache.recognizer, cache.recognitionModel = nil, ""
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	session, err := cache.api.newSession(filepath.Join(dir, model))
	if err != nil {
		return err
	}
	cache.recognizer.close()
	cache.recognizer, cache.recognitionModel = session, model
	cache.keys = append([]string{""}, strings.Split(text, "\n")...)
	cache.keys = append(cache.keys, " ")
	return nil
}

func opaqueOCRImage(pix []byte, stride int, rect image.Rectangle) *image.RGBA {
	out := image.NewRGBA(rect)
	for y := 0; y < rect.Dy(); y++ {
		row := out.Pix[y*out.Stride : (y+1)*out.Stride]
		copy(row, pix[y*stride:y*stride+len(row)])
		for x := 3; x < len(row); x += 4 {
			row[x] = 255
		}
	}
	return out
}

func resizeOCR(src image.Image, area image.Rectangle, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Rect, src, area, draw.Src, nil)
	return dst
}

// PP-OCR returns the inner parts of text as a probability map. Game chat is
// horizontal, so axis-aligned connected components suffice, without OpenCV.
func ocrBoxes(prob []float32, width, height int, bounds image.Rectangle) []image.Rectangle {
	const threshold = 0.3
	var pending []int
	var boxes []image.Rectangle
	for start, initial := range prob {
		if initial <= threshold {
			continue
		}
		pending = append(pending[:0], start)
		prob[start] = 0
		score := initial
		x, y := start%width, start/width
		box := image.Rect(x, y, x+1, y+1)
		for i := 0; i < len(pending); i++ {
			x, y = pending[i]%width, pending[i]/width
			box.Min.X, box.Max.X = min(box.Min.X, x), max(box.Max.X, x+1)
			box.Min.Y, box.Max.Y = min(box.Min.Y, y), max(box.Max.Y, y+1)
			for yy := max(0, y-1); yy <= min(height-1, y+1); yy++ {
				for xx := max(0, x-1); xx <= min(width-1, x+1); xx++ {
					n := yy*width + xx
					if prob[n] > threshold {
						pending = append(pending, n)
						score += prob[n]
						prob[n] = 0
					}
				}
			}
		}
		if box.Dx() < 3 || box.Dy() < 3 || score < 0.5*float32(len(pending)) {
			continue
		}
		// Restore the detector's shrunken margins before mapping back to screen pixels.
		padding := max(1, int(math.Round(0.8*float64(box.Dx()*box.Dy())/float64(box.Dx()+box.Dy()))))
		box = box.Inset(-padding)
		box = image.Rect(box.Min.X*bounds.Dx()/width, box.Min.Y*bounds.Dy()/height,
			(box.Max.X*bounds.Dx()+width-1)/width, (box.Max.Y*bounds.Dy()+height-1)/height).
			Add(bounds.Min).Intersect(bounds)
		if box.Dx() >= 2 && box.Dy() >= 3 {
			boxes = append(boxes, box)
		}
	}
	// A prefix and its chat body can be detected separately, especially when
	// they use different colors. Rejoin neighboring fragments on the same line.
	slices.SortFunc(boxes, func(a, b image.Rectangle) int { return a.Min.Y - b.Min.Y })
	rows := make([]image.Rectangle, 0, len(boxes))
	for _, box := range boxes {
		if len(rows) > 0 {
			last := &rows[len(rows)-1]
			overlap := min(last.Max.Y, box.Max.Y) - max(last.Min.Y, box.Min.Y)
			if overlap*2 >= max(last.Dy(), box.Dy()) {
				*last = last.Union(box)
				continue
			}
		}
		rows = append(rows, box)
	}
	return rows
}

// CTC blank (index 0) separates repeated characters. Confidence is averaged
// over emitted characters, not the many blank or repeated time steps.
func decodeOCR(scores []float32, keys []string) string {
	var text strings.Builder
	var confidence float32
	count, previous := 0, 0
	for len(scores) >= len(keys) {
		step := scores[:len(keys)]
		scores = scores[len(keys):]
		best := 0
		for i, value := range step {
			if value > step[best] {
				best = i
			}
		}
		if best != 0 && best != previous {
			text.WriteString(keys[best])
			confidence += step[best]
			count++
		}
		previous = best
	}
	if count == 0 || confidence < 0.5*float32(count) {
		return ""
	}
	return strings.TrimSpace(text.String())
}
