package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/models"
	"gofitsv3/internal/stretch"
)

func TestWriteMosaicPNGWritesStretchedPixelsAtMosaicSize(t *testing.T) {
	img := &models.LoadedImage{
		HDU: fitsio.HDU{Data: fitsio.ImageData{
			Pixels: []float32{0, 1, 0.5, 2, -1, 0},
			Width:  3,
			Height: 2,
		}},
		Mode:  stretch.Linear,
		Black: 0,
		White: 1,
	}
	path := filepath.Join(t.TempDir(), "mosaic.png")
	if err := writeMosaicPNG(path, img); err != nil {
		t.Fatalf("writeMosaicPNG: %v", err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer f.Close()
	got, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b := got.Bounds(); b.Dx() != 3 || b.Dy() != 2 {
		t.Fatalf("size = %dx%d, want 3x2", b.Dx(), b.Dy())
	}
	gray := func(x, y int) uint32 {
		r, g, b, a := got.At(x, y).RGBA()
		if r != g || g != b || a != 0xffff {
			t.Fatalf("pixel (%d,%d) = %d,%d,%d,%d, want opaque gray", x, y, r, g, b, a)
		}
		return r >> 8
	}
	if v := gray(0, 0); v != 0 {
		t.Errorf("black-level pixel = %d, want 0", v)
	}
	if v := gray(1, 0); v != 255 {
		t.Errorf("white-level pixel = %d, want 255", v)
	}
	if v := gray(2, 0); v <= 0 || v >= 255 {
		t.Errorf("mid pixel = %d, want between 0 and 255", v)
	}
	if v := gray(0, 1); v != 255 {
		t.Errorf("above-white pixel = %d, want clipped to 255", v)
	}
	if v := gray(1, 1); v != 0 {
		t.Errorf("below-black pixel = %d, want clipped to 0", v)
	}
}

func TestWriteMosaicPNGReportsUnwritablePath(t *testing.T) {
	img := &models.LoadedImage{
		HDU:   fitsio.HDU{Data: fitsio.ImageData{Pixels: []float32{0}, Width: 1, Height: 1}},
		White: 1,
	}
	path := filepath.Join(t.TempDir(), "missing-dir", "mosaic.png")
	if err := writeMosaicPNG(path, img); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}
