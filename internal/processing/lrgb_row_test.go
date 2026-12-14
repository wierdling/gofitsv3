package processing

import (
	"context"
	"fmt"
	"math"
	"testing"
)

// referenceComposeLRGB is the whole-plane ComposeLRGB loop as it was before
// the row kernel was extracted. It pins the kernel to the original arithmetic.
func referenceComposeLRGB(r, g, b, l []float32, width, height int, cfg LRGBConfig) []float32 {
	n := width * height
	if cfg.LuminanceWeight < 0 {
		cfg.LuminanceWeight = 0
	}
	if cfg.LuminanceWeight > 1 {
		cfg.LuminanceWeight = 1
	}
	if cfg.SyntheticWeights == [3]float64{} {
		cfg.SyntheticWeights = [3]float64{0.2126, 0.7152, 0.0722}
	}
	lumR, lumG, lumB := r, g, b
	if cfg.ChrominanceSmoothing > 0 {
		r = blurChroma(r, width, height, cfg.ChrominanceSmoothing)
		g = blurChroma(g, width, height, cfg.ChrominanceSmoothing)
		b = blurChroma(b, width, height, cfg.ChrominanceSmoothing)
	}
	out := make([]float32, 3*n)
	if cfg.LuminanceWeight == 0 {
		copy(out, r)
		copy(out[n:], g)
		copy(out[2*n:], b)
		return out
	}
	for i := 0; i < n; i++ {
		lum := float64(lumR[i])*cfg.SyntheticWeights[0] + float64(lumG[i])*cfg.SyntheticWeights[1] + float64(lumB[i])*cfg.SyntheticWeights[2]
		if cfg.UseDedicatedLuminance {
			lum = float64(l[i])
		}
		if lum < 0 {
			lum = 0
		}
		if lum > 1 {
			lum = 1
		}
		base := .2126*float64(r[i]) + .7152*float64(g[i]) + .0722*float64(b[i])
		if base < 1e-6 {
			base = 1e-6
		}
		factor := 1 + cfg.LuminanceWeight*(lum/base-1)
		for c, v := range []float32{r[i], g[i], b[i]} {
			x := float64(v) * factor
			if x < 0 {
				x = 0
			}
			if x > 1 {
				x = 1
			}
			out[c*n+i] = float32(x)
		}
	}
	return out
}

// lrgbTestPlane returns a deterministic plane with in-range values plus the
// edge cases the kernel clamps or guards: zero, negative, above one and NaN.
func lrgbTestPlane(n int, seed uint32) []float32 {
	p := make([]float32, n)
	state := seed
	for i := range p {
		state = state*1664525 + 1013904223
		p[i] = float32(state>>8) / float32(1<<24)
	}
	p[0], p[1], p[2] = 0, -0.25, 1.5
	p[3] = float32(math.NaN())
	return p
}

func sameFloat32Bits(a, b []float32) (int, bool) {
	if len(a) != len(b) {
		return -1, false
	}
	for i := range a {
		if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
			return i, false
		}
	}
	return 0, true
}

func TestComposeLRGBMatchesReferenceImplementation(t *testing.T) {
	const w, h = 7, 5
	n := w * h
	r, g, b, l := lrgbTestPlane(n, 1), lrgbTestPlane(n, 2), lrgbTestPlane(n, 3), lrgbTestPlane(n, 4)
	// Move the edge cases apart so every plane has them at different pixels.
	g[0], g[4] = g[4], g[0]
	b[1], b[5] = b[5], b[1]
	l[2], l[6] = l[6], l[2]
	cases := []LRGBConfig{
		{LuminanceWeight: 1},
		{LuminanceWeight: 0.5, SyntheticWeights: [3]float64{1, 0, 0.5}},
		{LuminanceWeight: 1, UseDedicatedLuminance: true},
		{LuminanceWeight: 0.3, UseDedicatedLuminance: true},
		{LuminanceWeight: 1, ChrominanceSmoothing: 0.8},
		{LuminanceWeight: 0.7, ChrominanceSmoothing: 0.8, UseDedicatedLuminance: true},
		{LuminanceWeight: 0},
		{LuminanceWeight: 0, ChrominanceSmoothing: 0.8, UseDedicatedLuminance: true},
		{LuminanceWeight: 2.5, UseDedicatedLuminance: true},
		{LuminanceWeight: -1},
	}
	for _, cfg := range cases {
		t.Run(fmt.Sprintf("%+v", cfg), func(t *testing.T) {
			got, err := ComposeLRGB(context.Background(), r, g, b, l, w, h, cfg)
			if err != nil {
				t.Fatal(err)
			}
			want := referenceComposeLRGB(r, g, b, l, w, h, cfg)
			if i, ok := sameFloat32Bits(got, want); !ok {
				t.Fatalf("output differs from the reference at index %d: got %v, want %v", i, got[i], want[i])
			}
		})
	}
}

func TestLRGBRowInPlaceMatchesSeparateOutput(t *testing.T) {
	const n = 16
	for _, cfg := range []LRGBConfig{
		normalizeLRGBConfig(LRGBConfig{LuminanceWeight: 0.6, UseDedicatedLuminance: true}),
		normalizeLRGBConfig(LRGBConfig{LuminanceWeight: 0.6}),
		normalizeLRGBConfig(LRGBConfig{}),
	} {
		chroma := [3][]float32{lrgbTestPlane(n, 5), lrgbTestPlane(n, 6), lrgbTestPlane(n, 7)}
		luma := [3][]float32{lrgbTestPlane(n, 8), lrgbTestPlane(n, 9), lrgbTestPlane(n, 10)}
		l := lrgbTestPlane(n, 11)
		want := [3][]float32{make([]float32, n), make([]float32, n), make([]float32, n)}
		lrgbRow(want, chroma, luma, l, cfg)
		lrgbRow(chroma, chroma, luma, l, cfg)
		for c := range want {
			if i, ok := sameFloat32Bits(chroma[c], want[c]); !ok {
				t.Fatalf("%+v: in-place plane %d differs at %d: got %v, want %v", cfg, c, i, chroma[c][i], want[c][i])
			}
		}
	}
}

func TestComposeLRGBStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := []float32{0.5, 0.5}
	if _, err := ComposeLRGB(ctx, p, p, p, nil, 2, 1, LRGBConfig{LuminanceWeight: 1}); err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// referenceBlurChroma is the direct two-dimensional chroma blur that the
// separable implementation replaced.
func referenceBlurChroma(src []float32, w, h int, sigma float64) []float32 {
	r := int(sigma*3 + 0.5)
	if r < 1 {
		return src
	}
	out := make([]float32, len(src))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum, ws float64
			for j := maxInt(0, y-r); j <= minInt(h-1, y+r); j++ {
				for i := maxInt(0, x-r); i <= minInt(w-1, x+r); i++ {
					dx, dy := float64(i-x), float64(j-y)
					q := math.Exp(-(dx*dx + dy*dy) / (2 * sigma * sigma))
					sum += q * float64(src[j*w+i])
					ws += q
				}
			}
			if ws > 0 {
				out[y*w+x] = float32(sum / ws)
			}
		}
	}
	return out
}

// The separable blur is the same Gaussian, so it may differ from the direct
// form only by floating-point rounding.
func TestBlurChromaSeparableMatchesDirectBlur(t *testing.T) {
	const w, h = 9, 7
	src := lrgbTestPlane(w*h, 31)
	src[3] = 0.25 // lrgbTestPlane plants a NaN there; keep this comparison finite
	for _, sigma := range []float64{0.2, 0.5, 1, 2.5} {
		got := blurChroma(src, w, h, sigma)
		want := referenceBlurChroma(src, w, h, sigma)
		for i := range want {
			if d := math.Abs(float64(got[i] - want[i])); d > 1e-6 {
				t.Fatalf("sigma %v pixel %d: separable %v, direct %v", sigma, i, got[i], want[i])
			}
		}
	}
	if got := blurChroma(src, w, h, 0.1); &got[0] != &src[0] {
		t.Fatal("a blur below one pixel of radius must return the source unchanged")
	}
}

func TestBlurChromaSpreadsNaNLikeDirectBlur(t *testing.T) {
	const w, h = 5, 5
	src := make([]float32, w*h)
	for i := range src {
		src[i] = 0.5
	}
	src[12] = float32(math.NaN())
	got, want := blurChroma(src, w, h, 0.5), referenceBlurChroma(src, w, h, 0.5)
	for i := range want {
		if math.IsNaN(float64(got[i])) != math.IsNaN(float64(want[i])) {
			t.Fatalf("pixel %d: separable NaN=%v, direct NaN=%v", i, math.IsNaN(float64(got[i])), math.IsNaN(float64(want[i])))
		}
	}
}
