package ui

import (
	"errors"
	"image"
	"image/color"
	"io"
	"testing"

	"gofitsv3/internal/models"
)

type legendCloseWriter struct {
	io.Writer
	err    error
	closed bool
}

func (w *legendCloseWriter) Close() error { w.closed = true; return w.err }

func TestEncodeLegendPNGReportsCloseError(t *testing.T) {
	w := &legendCloseWriter{Writer: io.Discard, err: errors.New("close failed")}
	if err := encodeLegendPNG(w, w, image.NewRGBA(image.Rect(0, 0, 1, 1))); err == nil || err.Error() != "close failed" {
		t.Fatalf("error = %v, want close failed", err)
	}
	if !w.closed {
		t.Fatal("writer was not closed")
	}
}

type failingLegendWriter struct{}

func (failingLegendWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestEncodeLegendPNGReportsEncodeErrorAndStillCloses(t *testing.T) {
	w := &legendCloseWriter{Writer: failingLegendWriter{}, err: errors.New("close failed")}
	err := encodeLegendPNG(w, w, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	if err == nil || err.Error() != "write failed" {
		t.Fatalf("error = %v, want write failed", err)
	}
	if !w.closed {
		t.Fatal("writer was not closed")
	}
}

func TestOverlayLegendColorLuminanceIsNeutralAndSortsFirst(t *testing.T) {
	lum := models.OrangeLayerState{Role: models.OverlayRoleLuminance, ColorR: 255, ColorG: 128}
	if got := overlayLegendColor(lum); got != legendLuminanceColor {
		t.Fatalf("luminance swatch = %v, want %v", got, legendLuminanceColor)
	}
	tint := models.OrangeLayerState{ColorR: 255, ColorG: 128}
	if got := overlayLegendColor(tint); got != (color.RGBA{R: 255, G: 128, A: 255}) {
		t.Fatalf("tint swatch = %v, want layer colour", got)
	}
	entries := []legendEntry{
		{name: "Red", color: color.RGBA{R: 237, G: 80, B: 80, A: 255}},
		{name: "Blue", color: color.RGBA{R: 100, G: 149, B: 237, A: 255}},
		{name: "L", color: overlayLegendColor(lum)},
	}
	sortLegendEntriesByHue(entries)
	if entries[0].name != "L" {
		t.Fatalf("first legend row = %q, want luminance", entries[0].name)
	}
}
