package processing

import (
	"context"
	"math"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/models"
	"gofitsv3/internal/parallel"
)

func geomTestPixels(w, h int) []float32 {
	pixels := make([]float32, w*h)
	for i := range pixels {
		pixels[i] = float32((i*53)%1009)*0.01 - 2
	}
	pixels[w+3] = float32(math.NaN())
	pixels[len(pixels)-w-2] = float32(math.Inf(1))
	return pixels
}

func sameFloat32s(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
			return false
		}
	}
	return true
}

func TestRotateImageData90CWMatchesSerial(t *testing.T) {
	const w, h = 211, 157
	src := geomTestPixels(w, h)
	got := RotateImageData90CW(fitsio.ImageData{Width: w, Height: h, Pixels: src})
	want := make([]float32, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			want[x*h+(h-1-y)] = src[y*w+x]
		}
	}
	if got.Width != h || got.Height != w || !sameFloat32s(got.Pixels, want) {
		t.Fatalf("rotate %dx%d differs from serial", got.Width, got.Height)
	}
}

func TestResizeChannelMatchesSerial(t *testing.T) {
	const w, h = 211, 157
	src := geomTestPixels(w, h)
	for _, size := range [][2]int{{300, 240}, {97, 80}, {211, 157}} {
		nw, nh := size[0], size[1]
		want := make([]float32, nw*nh)
		xr, yr := float64(w)/float64(nw), float64(h)/float64(nh)
		for y := 0; y < nh; y++ {
			for x := 0; x < nw; x++ {
				px, py := float64(x)*xr, float64(y)*yr
				xb, yb := int(px), int(py)
				xd, yd := px-float64(xb), py-float64(yb)
				idx := yb*w + xb
				if xb >= w-1 || yb >= h-1 {
					if finite(float64(src[idx])) {
						want[y*nw+x] = src[idx]
					} else {
						want[y*nw+x] = float32(math.NaN())
					}
					continue
				}
				a, b, c, d := float64(src[idx]), float64(src[idx+1]), float64(src[(yb+1)*w+xb]), float64(src[(yb+1)*w+xb+1])
				if !finite(a) || !finite(b) || !finite(c) || !finite(d) {
					if !finite(a) {
						want[y*nw+x] = float32(math.NaN())
					} else {
						want[y*nw+x] = float32(a)
					}
					continue
				}
				want[y*nw+x] = float32(a*(1-xd)*(1-yd) + b*xd*(1-yd) + c*(1-xd)*yd + d*xd*yd)
			}
		}
		got := ResizeChannel(src, w, h, nw, nh)
		// NaN payloads may differ; compare NaN-ness and finite bits.
		for i := range want {
			gn, wn := math.IsNaN(float64(got[i])), math.IsNaN(float64(want[i]))
			if gn != wn || (!gn && math.Float32bits(got[i]) != math.Float32bits(want[i])) {
				t.Fatalf("resize to %dx%d: pixel %d = %v, want %v", nw, nh, i, got[i], want[i])
			}
		}
	}
}

func TestWarpImageToSizeCtxMatchesSerialAndHonoursCancel(t *testing.T) {
	const w, h = 211, 157
	src := geomTestPixels(w, h)
	tr := AffineTransform{A: 0.98, B: 0.07, C: 3.4, D: -0.07, E: 0.98, F: 5.1}
	const ow, oh = 230, 170
	want := make([]float32, ow*oh)
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			sx := tr.A*float64(x) + tr.B*float64(y) + tr.C
			sy := tr.D*float64(x) + tr.E*float64(y) + tr.F
			if sx < 0 || sy < 0 || sx > float64(w-1) || sy > float64(h-1) {
				continue
			}
			x0, y0 := int(math.Floor(sx)), int(math.Floor(sy))
			x1, y1 := min(x0+1, w-1), min(y0+1, h-1)
			wx, wy := sx-float64(x0), sy-float64(y0)
			p00, p10 := float64(src[y0*w+x0]), float64(src[y0*w+x1])
			p01, p11 := float64(src[y1*w+x0]), float64(src[y1*w+x1])
			if !isFinite64(p00) || !isFinite64(p10) || !isFinite64(p01) || !isFinite64(p11) {
				want[y*ow+x] = float32(math.NaN())
				continue
			}
			want[y*ow+x] = float32(p00*(1-wx)*(1-wy) + p10*wx*(1-wy) + p01*(1-wx)*wy + p11*wx*wy)
		}
	}
	got := WarpImageToSizeCtx(context.Background(), src, w, h, ow, oh, tr)
	for i := range want {
		gn, wn := math.IsNaN(float64(got[i])), math.IsNaN(float64(want[i]))
		if gn != wn || (!gn && math.Float32bits(got[i]) != math.Float32bits(want[i])) {
			t.Fatalf("warp pixel %d = %v, want %v", i, got[i], want[i])
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := WarpImageToSizeCtx(ctx, src, w, h, ow, oh, tr)
	if len(cancelled) != ow*oh {
		t.Fatalf("cancelled warp length = %d, want %d", len(cancelled), ow*oh)
	}
	for i, v := range cancelled {
		if v != 0 {
			t.Fatalf("cancelled warp wrote pixel %d = %v", i, v)
		}
	}
}

func TestWeightedComposeRGBMatchesSerialAcrossChunks(t *testing.T) {
	const w = 1021
	h := 2*parallel.ChunkSize/w + 13
	n := w * h
	sources := []WeightedComposeSource{
		{BlinkID: "b", Weights: models.ComposeMixWeight{BlinkID: "b", Red: 1, Green: 0.2}},
		{BlinkID: "a", Weights: models.ComposeMixWeight{BlinkID: "a", Green: 1, Blue: 0.4}},
		{BlinkID: "c", Weights: models.ComposeMixWeight{BlinkID: "c", Blue: 1, Red: 0.7}},
	}
	for s := range sources {
		sources[s].Pixels = make([]float32, n)
		for i := range sources[s].Pixels {
			sources[s].Pixels[i] = float32((i*(s+3))%997) * 0.002
		}
	}
	got, err := WeightedComposeRGB(context.Background(), sources, w, h)
	if err != nil {
		t.Fatal(err)
	}
	// Serial reference in sorted BlinkID order: a, b, c.
	order := []int{1, 0, 2}
	var peaks [3]float32
	for k, s := range order {
		for _, v := range sources[s].Pixels {
			if finite32(v) && v > peaks[k] {
				peaks[k] = v
			}
		}
	}
	for pixel := 0; pixel < n; pixel++ {
		var sum [3]float64
		for k, s := range order {
			v := sources[s].Pixels[pixel]
			if !finite32(v) || peaks[k] == 0 {
				continue
			}
			f := float64(v / peaks[k])
			for c, weight := range [3]float64{sources[s].Weights.Red, sources[s].Weights.Green, sources[s].Weights.Blue} {
				if weight > 0 {
					sum[c] += f * weight
				}
			}
		}
		want := [3]float32{float32(sum[0]), float32(sum[1]), float32(sum[2])}
		if m := max(want[0], want[1], want[2]); m > 1 {
			want[0], want[1], want[2] = want[0]/m, want[1]/m, want[2]/m
		}
		for c := 0; c < 3; c++ {
			if math.Float32bits(got[c][pixel]) != math.Float32bits(want[c]) {
				t.Fatalf("pixel %d channel %d = %v, want %v", pixel, c, got[c][pixel], want[c])
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := WeightedComposeRGB(ctx, sources, w, h); err == nil {
		t.Fatal("cancelled weighted compose returned no error")
	}
}

func TestDetectStarMaskParallelScanFindsTheSameStars(t *testing.T) {
	const w, h = 300, 200
	pixels := make([]float32, w*h)
	for i := range pixels {
		pixels[i] = 10 + float32(i%7)*0.01
	}
	// Compact peaks on several rows, including rows next to each other.
	stars := [][2]int{{20, 10}, {150, 11}, {280, 100}, {40, 101}, {41, 150}, {200, 190}}
	for _, s := range stars {
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				pixels[(s[1]+dy)*w+s[0]+dx] = 40
			}
		}
		pixels[s[1]*w+s[0]] = 500
	}
	mask, count := detectStarMask(pixels, w, h, nil, 10, 0.05)
	if mask == nil || count == 0 {
		t.Fatal("no stars detected")
	}
	for _, s := range stars {
		if !mask[s[1]*w+s[0]] {
			t.Fatalf("star at %v not masked", s)
		}
	}
	// The count equals the number of masked pixels, and a second run agrees.
	n := 0
	for _, m := range mask {
		if m {
			n++
		}
	}
	mask2, count2 := detectStarMask(pixels, w, h, nil, 10, 0.05)
	if n != count || count2 != count {
		t.Fatalf("count = %d, masked = %d, second run = %d", count, n, count2)
	}
	for i := range mask {
		if mask[i] != mask2[i] {
			t.Fatalf("mask differs between runs at %d", i)
		}
	}
}
