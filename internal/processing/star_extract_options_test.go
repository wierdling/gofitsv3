package processing

import (
	"math"
	"testing"
)

// undersampledStarField returns a noisy flat sky with Gaussian stars whose
// sigma is well under one pixel, like Roman WFI in its blue filters.
func undersampledStarField(width, height int, centers [][2]float64, sigma, amplitude float64) []float32 {
	pixels := make([]float32, width*height)
	seed := uint32(12345)
	for i := range pixels {
		// Deterministic uniform noise with standard deviation ~1.
		seed = seed*1664525 + 1013904223
		pixels[i] = float32(100 + (float64(seed>>8)/float64(1<<24)-0.5)*3.46)
	}
	for _, c := range centers {
		for y := int(c[1]) - 4; y <= int(c[1])+4; y++ {
			for x := int(c[0]) - 4; x <= int(c[0])+4; x++ {
				dx, dy := float64(x)-c[0], float64(y)-c[1]
				pixels[y*width+x] += float32(amplitude * math.Exp(-(dx*dx+dy*dy)/(2*sigma*sigma)))
			}
		}
	}
	return pixels
}

func TestExtractStarsWithOptionsUndersampledPSFKeepsUndersampledStars(t *testing.T) {
	const w, h = 240, 240
	var centers [][2]float64
	for y := 30; y < h-20; y += 40 {
		for x := 30; x < w-20; x += 40 {
			centers = append(centers, [2]float64{float64(x) + 0.3, float64(y) + 0.6})
		}
	}
	pixels := undersampledStarField(w, h, centers, 0.6, 400)

	defaultStars := ExtractStars(pixels, w, h, 4, 3)
	relaxed := ExtractStarsWithOptions(pixels, w, h, 4, 3, StarExtractOptions{UndersampledPSF: true})

	if len(defaultStars) >= len(centers)/2 {
		t.Fatalf("default filters kept %d of %d undersampled stars; test field no longer exercises the cosmic-ray tests", len(defaultStars), len(centers))
	}
	if len(relaxed) != len(centers) {
		t.Fatalf("UndersampledPSF kept %d stars, want %d", len(relaxed), len(centers))
	}
	for _, s := range relaxed {
		best := math.Inf(1)
		for _, c := range centers {
			best = math.Min(best, math.Hypot(s.X-c[0], s.Y-c[1]))
		}
		if best > 0.5 {
			t.Errorf("star at (%.2f, %.2f) is %.2f px from the nearest true center", s.X, s.Y, best)
		}
	}
}

func TestExtractStarsWithOptionsUndersampledPSFStillRejectsSinglePixelHits(t *testing.T) {
	const w, h = 120, 120
	pixels := undersampledStarField(w, h, nil, 1, 0)
	// Isolated hot pixels must not pass as undersampled stars.
	for _, p := range [][2]int{{20, 20}, {60, 70}, {95, 30}} {
		pixels[p[1]*w+p[0]] += 5000
	}
	stars := ExtractStarsWithOptions(pixels, w, h, 4, 3, StarExtractOptions{UndersampledPSF: true})
	if len(stars) != 0 {
		t.Fatalf("got %d stars from single-pixel hits, want 0", len(stars))
	}
}
