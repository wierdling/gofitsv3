package processing

import (
	"bytes"
	"context"
	"image"
	"math"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/histogram"
	"gofitsv3/internal/models"
	"gofitsv3/internal/parallel"
	"gofitsv3/internal/render"
	"gofitsv3/internal/stretch"
	"gofitsv3/internal/utils"
)

// The reference functions below are the serial implementations these loops
// had before they were parallelised.

func referenceApplyRGBLevels(buf []byte, levels *models.RgbLevels) []byte {
	for i := 0; i+3 < len(buf); i += 4 {
		for c := 0; c < 3; c++ {
			val := float64(buf[i+c])
			minV, maxV := levels.Min[c], levels.Max[c]
			if maxV <= minV {
				buf[i+c] = clampByte(maxV)
				continue
			}
			val = math.Min(math.Max(val, minV), maxV)
			buf[i+c] = clampByte((val - minV) / (maxV - minV) * 255)
		}
		buf[i+3] = 255
	}
	return buf
}

func referenceHistogramRGB(buf []byte) [3]histogram.Stats {
	var stats [3]histogram.Stats
	var sums [3]float64
	counts := 0
	for i := 0; i+3 < len(buf); i += 4 {
		for c := 0; c < 3; c++ {
			stats[c].Hist[buf[i+c]]++
			sums[c] += float64(buf[i+c])
		}
		counts++
	}
	var variances [3]float64
	for c := 0; c < 3; c++ {
		stats[c].Count, stats[c].Max = counts, 255
		stats[c].Mean = sums[c] / float64(counts)
	}
	for i := 0; i+3 < len(buf); i += 4 {
		for c := 0; c < 3; c++ {
			d := float64(buf[i+c]) - stats[c].Mean
			variances[c] += d * d
		}
	}
	for c := 0; c < 3; c++ {
		stats[c].Std = math.Sqrt(variances[c] / float64(counts))
	}
	return stats
}

func referenceToGrayRGBA(data fitsio.ImageData, mask []byte) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, data.Width, data.Height))
	for i, v := range data.Pixels {
		idx := i * 4
		var m byte
		if mask != nil && i < len(mask) {
			m = mask[i]
		}
		switch m {
		case 1:
			img.Pix[idx+2] = 255
		case 2:
			img.Pix[idx+1] = 255
		case 3:
			img.Pix[idx] = 255
		default:
			b := byte(utils.Clamp01(float64(v)) * 255)
			img.Pix[idx], img.Pix[idx+1], img.Pix[idx+2] = b, b, b
		}
		img.Pix[idx+3] = 255
	}
	return img
}

func referenceBlendOverlay(buf []byte, pixels []float32, s models.OrangeLayerState) {
	opacity, k := utils.Clamp01(s.Opacity), utils.Clamp01(s.HighlightProtect)
	tints := [3]float64{float64(s.ColorR) / 255, float64(s.ColorG) / 255, float64(s.ColorB) / 255}
	for i, v := range pixels {
		idx := i * 4
		if idx+2 >= len(buf) {
			break
		}
		strength := utils.Clamp01(float64(v)) * opacity
		for c := 0; c < 3; c++ {
			baseF := float64(buf[idx+c]) / 255
			layerF := strength * tints[c]
			buf[idx+c] = byte(utils.Clamp01(baseF+layerF-k*baseF*layerF)*255 + 0.5)
		}
	}
}

// parallelTestSize spans several parallel chunks with a ragged last one.
const parallelTestW, parallelTestH = 1031, 2*parallel.ChunkSize/1031 + 37

func parallelTestImage(seed float32, mode stretch.Mode) *models.LoadedImage {
	pixels := make([]float32, parallelTestW*parallelTestH)
	for i := range pixels {
		pixels[i] = float32((i*31+int(seed*977))%4099)*0.004*seed - 0.3
	}
	pixels[5] = float32(math.NaN())
	pixels[len(pixels)-2] = float32(math.Inf(1))
	return &models.LoadedImage{
		HDU:  fitsio.HDU{Data: fitsio.ImageData{Pixels: pixels, Width: parallelTestW, Height: parallelTestH}},
		Mode: mode, Black: 0, White: 12, Background: 0.1, Peak: 12, ScaledPeak: 0.8, MTFMidtone: stretch.DefaultMTFMidtone,
	}
}

func parallelTestRGBA() []byte {
	buf := make([]byte, parallelTestW*parallelTestH*4)
	for i := range buf {
		buf[i] = byte((i*131 + i/7) % 256)
	}
	return buf
}

func TestComposeRGBMatchesThreePlaneCompose(t *testing.T) {
	imgs := []*models.LoadedImage{
		parallelTestImage(1.0, stretch.Asinh),
		parallelTestImage(1.7, stretch.Log),
		parallelTestImage(0.6, stretch.Linear),
	}
	got, w, h, stats := ComposeRGB(context.Background(), imgs)
	ref := imgs[1]
	r := stretchForReferenceGrid(context.Background(), imgs[2], ref)
	g := stretchForReferenceGrid(context.Background(), ref, ref)
	b := stretchForReferenceGrid(context.Background(), imgs[0], ref)
	total := parallelTestW * parallelTestH
	want := make([]byte, total*4)
	clamp := func(v float32) byte {
		if math.IsNaN(float64(v)) || v < 0 {
			return 0
		}
		if v > 1 {
			v = 1
		}
		return byte(v * 255)
	}
	for i := 0; i < total; i++ {
		want[i*4], want[i*4+1], want[i*4+2], want[i*4+3] = clamp(r.Pixels[i]), clamp(g.Pixels[i]), clamp(b.Pixels[i]), 255
	}
	if w != parallelTestW || h != parallelTestH || !bytes.Equal(got, want) {
		t.Fatalf("ComposeRGB %dx%d differs from the three-plane compose", w, h)
	}
	if !bytes.Equal(render.ComposeRGB(r.Pixels, g.Pixels, b.Pixels, w, h, 0, 0, 0), want) {
		t.Fatal("render.ComposeRGB differs from the serial compose")
	}
	wantStats := referenceHistogramRGB(want)
	for c := 0; c < 3; c++ {
		if stats[c].Hist != wantStats[c].Hist || stats[c].Count != wantStats[c].Count || stats[c].Mean != wantStats[c].Mean {
			t.Fatalf("channel %d histogram, count or mean differs", c)
		}
		if math.Abs(stats[c].Std-wantStats[c].Std) > 1e-9*wantStats[c].Std {
			t.Fatalf("channel %d std = %v, want %v", c, stats[c].Std, wantStats[c].Std)
		}
	}
}

func TestComposeRGBStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	imgs := []*models.LoadedImage{parallelTestImage(1, stretch.Linear), parallelTestImage(1, stretch.Linear), parallelTestImage(1, stretch.Linear)}
	if buf, _, _, _ := ComposeRGB(ctx, imgs); buf != nil {
		t.Fatal("cancelled ComposeRGB returned a buffer")
	}
}

func TestApplyRGBLevelsTableMatchesPerPixelMath(t *testing.T) {
	cases := []models.RgbLevels{
		{Min: [3]float64{0, 0, 0}, Max: [3]float64{255, 255, 255}},
		{Min: [3]float64{12.5, 0, 90}, Max: [3]float64{200.25, 255, 91}},
		{Min: [3]float64{100, 50, 300}, Max: [3]float64{100, 20, 400}},
		{Min: [3]float64{-40, 3.3, 17}, Max: [3]float64{310, 77.7, 18.5}},
	}
	for i, levels := range cases {
		want := referenceApplyRGBLevels(parallelTestRGBA(), &levels)
		got := ApplyRGBLevels(parallelTestRGBA(), &levels)
		if !bytes.Equal(got, want) {
			t.Fatalf("case %d: levels output differs from per-pixel math", i)
		}
	}
	if buf := parallelTestRGBA()[:64]; !bytes.Equal(ApplyRGBLevels(append([]byte(nil), buf...), nil), buf) {
		t.Fatal("nil levels changed the buffer")
	}
}

func TestToGrayRGBAAndOverlayBlendMatchSerial(t *testing.T) {
	img := parallelTestImage(1.3, stretch.Asinh)
	img.ShowClip = true
	stretched, mask := ApplyStretchParallel(img)
	if !bytes.Equal(ToGrayRGBA(stretched, mask).Pix, referenceToGrayRGBA(stretched, mask).Pix) {
		t.Fatal("ToGrayRGBA with mask differs from serial")
	}
	if !bytes.Equal(ToGrayRGBA(stretched, nil).Pix, referenceToGrayRGBA(stretched, nil).Pix) {
		t.Fatal("ToGrayRGBA without mask differs from serial")
	}

	settings := models.OrangeLayerState{Opacity: 0.7, HighlightProtect: 0.5, ColorR: 255, ColorG: 140, ColorB: 20}
	overlay := parallelTestImage(0.9, stretch.Sqrt)
	ref := parallelTestImage(1.0, stretch.Linear)
	overlay.HDU.Header, ref.HDU.Header = fitsio.Header{}, fitsio.Header{}
	data := stretchForReferenceGrid(context.Background(), overlay, ref)
	for _, trim := range []int{0, 1, 2, 3, 5} {
		base := parallelTestRGBA()
		base = base[:len(base)-trim]
		want := append([]byte(nil), base...)
		referenceBlendOverlay(want, data.Pixels, settings)
		got := append([]byte(nil), base...)
		blendOverlay(got, overlay, ref, settings)
		if !bytes.Equal(got, want) {
			t.Fatalf("overlay blend differs from serial with %d trailing bytes removed", trim)
		}
	}
}

func TestFloat32RGBToRGBAMatchesSerial(t *testing.T) {
	n := parallelTestW * parallelTestH
	var rgb [3][]float32
	for c := range rgb {
		rgb[c] = make([]float32, n)
		for i := range rgb[c] {
			rgb[c][i] = float32((i*(c+3))%1500)/1000 - 0.2
		}
	}
	got, err := Float32RGBToRGBA(rgb, parallelTestW, parallelTestH)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		for c := 0; c < 3; c++ {
			if want := byte(utils.Clamp01(float64(rgb[c][i]))*255 + .5); got[i*4+c] != want {
				t.Fatalf("pixel %d channel %d = %d, want %d", i, c, got[i*4+c], want)
			}
		}
		if got[i*4+3] != 255 {
			t.Fatalf("pixel %d alpha = %d", i, got[i*4+3])
		}
	}
}
