package processing

import (
	"bytes"
	"math"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/models"
	"gofitsv3/internal/stretch"
)

func stretchRGBATestImage(width, height int, withNaN bool) *models.LoadedImage {
	pixels := make([]float32, width*height)
	for i := range pixels {
		// A ramp with a few bright values, negatives and values above white.
		pixels[i] = float32(i%977)*0.013 - 1.5
		if i%211 == 0 {
			pixels[i] = 4000
		}
	}
	if withNaN {
		pixels[3] = float32(math.NaN())
		pixels[width+1] = float32(math.Inf(1))
		pixels[len(pixels)-1] = float32(math.Inf(-1))
	}
	return &models.LoadedImage{
		HDU:        fitsio.HDU{Data: fitsio.ImageData{Pixels: pixels, Width: width, Height: height}},
		Black:      -0.5,
		White:      9,
		Background: 0.2,
		Peak:       8,
		ScaledPeak: 0.9,
		MTFMidtone: stretch.DefaultMTFMidtone,
	}
}

func TestStretchToGrayRGBAMatchesTwoStepPath(t *testing.T) {
	modes := []stretch.Mode{stretch.Linear, stretch.Log, stretch.Sqrt, stretch.Asinh, stretch.HistEq, stretch.MTF, stretch.GHS}
	sizes := [][2]int{{17, 5}, {131, 97}}
	for _, mode := range modes {
		for _, size := range sizes {
			for _, withNaN := range []bool{false, true} {
				img := stretchRGBATestImage(size[0], size[1], withNaN)
				img.Mode = mode
				stretched, mask := ApplyStretchParallel(img)
				want := ToGrayRGBA(stretched, mask)
				got := StretchToGrayRGBA(img)
				if got.Rect != want.Rect {
					t.Fatalf("mode %v size %v: rect %v, want %v", mode, size, got.Rect, want.Rect)
				}
				if !bytes.Equal(got.Pix, want.Pix) {
					t.Fatalf("mode %v size %v NaN=%v: RGBA bytes differ from ApplyStretchParallel+ToGrayRGBA", mode, size, withNaN)
				}
			}
		}
	}
}

func TestStretchToGrayRGBAKeepsClipOverlay(t *testing.T) {
	img := stretchRGBATestImage(131, 97, true)
	img.Mode = stretch.Asinh
	img.ShowClip = true
	stretched, mask := ApplyStretchParallel(img)
	want := ToGrayRGBA(stretched, mask)
	if got := StretchToGrayRGBA(img); !bytes.Equal(got.Pix, want.Pix) {
		t.Fatal("clip overlay bytes differ from the two-step path")
	}
}
