package main

import "testing"

func TestOverlayFontPixels(t *testing.T) {
	tests := []struct {
		name             string
		points, dpiScale float64
		width, height    int
		adaptive         bool
		want             int
	}{
		{"fixed ignores small canvas", 14, 1.25, 1, 1, false, 18},
		{"fixed ignores large canvas", 11, 1.5, 4200, 2600, false, 17},
		{"fractional DIP", 10.25, 2, 840, 520, false, 21},
		{"fractional display boundary", 70, 1.25, 423, 500, true, 70},
		{"fixed minimum", 5, 1, 420, 260, false, 8},
		{"reference canvas", 13, 1, 420, 260, true, 13},
		{"reference at high DPI", 13, 2, 840, 520, true, 26},
		{"width limits growth", 12, 1.5, 840, 780, true, 24},
		{"height limits growth", 15, 1.25, 1050, 390, true, 23},
		{"shrink before rounding", 13, 1.5, 525, 390, true, 16},
		{"half pixel after shrinking", 14, 2, 735, 520, true, 25},
		{"lower scale limit", 12, 1.5, 0, 390, true, 14},
		{"upper scale limit", 11, 2, 4200, 2600, true, 55},
		{"minimum after shrinking", 9, 1, 315, 195, true, 8},
	}
	for _, tt := range tests {
		got := overlayFontPixels(tt.points, tt.dpiScale, tt.width, tt.height, tt.adaptive)
		if got != tt.want {
			t.Errorf("%s: got %d px, want %d px", tt.name, got, tt.want)
		}
	}
}
