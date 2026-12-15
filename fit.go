package main

import "math"

// overlayFontPixels converts a font size in DIP to physical pixels.
// width and height are in pixels, and dpiScale is pixels per DIP.
func overlayFontPixels(points, dpiScale float64, width, height int, adaptive bool) int {
	size := points * dpiScale
	if adaptive {
		// Assess the layout in DIP before applying its size to the physical
		// font. Regrouping the conversions changes fractional-DPI rounding.
		zoom := 2.5
		for _, axis := range [...]struct {
			available int
			reference float64
		}{{width, 420}, {height, 260}} {
			span := float64(axis.available) / dpiScale
			zoom = min(zoom, span/axis.reference)
		}
		size *= max(.75, zoom)
	}
	return max(8, int(math.Round(size)))
}
