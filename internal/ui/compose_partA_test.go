package ui

import (
	"context"
	"errors"
	"math"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/histogram"
	"gofitsv3/internal/models"
	"gofitsv3/internal/parallel"
	"gofitsv3/internal/processing"
	"gofitsv3/internal/stretch"
)

func composeTestImage(w, h int, seed float32) *models.LoadedImage {
	pixels := make([]float32, w*h)
	for i := range pixels {
		pixels[i] = float32((i*37+int(seed*100))%2003) * 0.005 * seed
	}
	return &models.LoadedImage{
		HDU:  fitsio.HDU{Data: fitsio.ImageData{Pixels: pixels, Width: w, Height: h}},
		Mode: stretch.Asinh, Black: 0, White: 10, Background: 0.1, Peak: 10, ScaledPeak: 0.8, MTFMidtone: stretch.DefaultMTFMidtone,
	}
}

func TestBuildComposePreviewDataUsesCompositorOnceAndFallsBackOnError(t *testing.T) {
	imgs := []*models.LoadedImage{composeTestImage(40, 30, 1), composeTestImage(40, 30, 1.5), composeTestImage(40, 30, 0.7)}
	levels := defaultRGBLevels()

	calls := 0
	marker := make([]byte, 40*30*4)
	for i := range marker {
		marker[i] = 77
	}
	data := buildComposePreviewData(context.Background(), imgs, false, true, levels, func(context.Context) ([]byte, int, int, [3]histogram.Stats, error) {
		calls++
		return marker, 40, 30, [3]histogram.Stats{}, nil
	})
	if calls != 1 {
		t.Fatalf("compositor called %d times, want 1", calls)
	}
	got := data.Views[3].Image
	if got == nil || got.Bounds().Dx() != 40 || got.Bounds().Dy() != 30 {
		t.Fatalf("composite image = %v", got)
	}
	// The preview wraps the compositor's buffer instead of copying it.
	if &got.Pix[0] != &marker[0] {
		t.Fatal("composite preview copied the compositor buffer")
	}

	fallback := buildComposePreviewData(context.Background(), imgs, false, true, levels, func(context.Context) ([]byte, int, int, [3]histogram.Stats, error) {
		return nil, 0, 0, [3]histogram.Stats{}, errors.New("boom")
	})
	want, w, h, _ := processing.ComposeRGB(context.Background(), imgs)
	want = processing.ApplyRGBLevels(want, levels)
	if fb := fallback.Views[3].Image; fb.Bounds().Dx() != w || fb.Bounds().Dy() != h || string(fb.Pix) != string(want) {
		t.Fatal("fallback composite differs from the plain compose")
	}
}

func TestBuildComposePreviewDataStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	imgs := []*models.LoadedImage{composeTestImage(40, 30, 1), composeTestImage(40, 30, 1.5), composeTestImage(40, 30, 0.7)}
	called := false
	data := buildComposePreviewData(ctx, imgs, false, true, defaultRGBLevels(), func(context.Context) ([]byte, int, int, [3]histogram.Stats, error) {
		called = true
		return nil, 0, 0, [3]histogram.Stats{}, nil
	})
	if called {
		t.Fatal("compositor ran for a cancelled render")
	}
	if data.Views[0].Image != nil && data.Views[0].Image.Bounds().Dx() == 40 {
		t.Fatal("a channel was stretched for a cancelled render")
	}
}

func TestRGBAImageFromBufferWrapsMatchingBufferAndCopiesOthers(t *testing.T) {
	buf := make([]byte, 6*4*4)
	for i := range buf {
		buf[i] = byte(i)
	}
	img := rgbaImageFromBuffer(buf, 6, 4)
	if &img.Pix[0] != &buf[0] || img.Stride != 24 || img.Bounds().Dx() != 6 || img.Bounds().Dy() != 4 {
		t.Fatalf("matching buffer not wrapped: stride %d bounds %v", img.Stride, img.Bounds())
	}
	if c := img.RGBAAt(5, 3); c.R != buf[92] || c.A != buf[95] {
		t.Fatalf("pixel (5,3) = %v", c)
	}
	short := rgbaImageFromBuffer(buf[:40], 6, 4)
	if len(short.Pix) != 96 || &short.Pix[0] == &buf[0] || short.Pix[39] != buf[39] || short.Pix[40] != 0 {
		t.Fatal("mismatched buffer was not copied into a full-size image")
	}
}

// referenceLuminance is the serial implementation histogramRGBLuminance had.
func referenceLuminance(buf []byte) histogram.Stats {
	var stats histogram.Stats
	var sum float64
	for i := 0; i+3 < len(buf); i += 4 {
		luma := int(math.Round(0.299*float64(buf[i]) + 0.587*float64(buf[i+1]) + 0.114*float64(buf[i+2])))
		stats.Hist[min(max(luma, 0), 255)]++
		sum += float64(luma)
		stats.Count++
	}
	stats.Max = 255
	stats.Mean = sum / float64(stats.Count)
	var variance float64
	for i := 0; i+3 < len(buf); i += 4 {
		d := 0.299*float64(buf[i]) + 0.587*float64(buf[i+1]) + 0.114*float64(buf[i+2]) - stats.Mean
		variance += d * d
	}
	stats.Std = math.Sqrt(variance / float64(stats.Count))
	return stats
}

func TestParallelHistogramsMatchSerial(t *testing.T) {
	pixels := 2*parallel.ChunkSize + 777
	buf := make([]byte, pixels*4)
	for i := range buf {
		buf[i] = byte((i*113 + i/5) % 256)
	}
	got, want := histogramRGBLuminance(buf), referenceLuminance(buf)
	if got.Hist != want.Hist || got.Count != want.Count || got.Mean != want.Mean {
		t.Fatal("luminance histogram, count or mean differs from serial")
	}
	if math.Abs(got.Std-want.Std) > 1e-9*want.Std {
		t.Fatalf("luminance std = %v, want %v", got.Std, want.Std)
	}
	if empty := histogramRGBLuminance(nil); empty.Count != 0 {
		t.Fatal("empty buffer has a count")
	}

	var channels [3][]float32
	var stats [3]histogram.Stats
	for c := range channels {
		channels[c] = make([]float32, pixels)
		for i := range channels[c] {
			channels[c][i] = float32((i*(c+2))%5003) * 0.0002 * float32(c+1)
		}
		channels[c][c] = float32(math.NaN())
		stats[c] = histogram.Compute(channels[c])
	}
	bins, maxCount, ok := buildSharedScaleChannelHistograms(channels, stats)
	if !ok {
		t.Fatal("shared histograms not built")
	}
	// Serial reference over the same shared range.
	lo, hi := math.Inf(1), math.Inf(-1)
	for c := range channels {
		l, h := histogram.PercentileClip(stats[c], 0.1, 99.9)
		if h <= l {
			l, h = stats[c].Min, stats[c].Max
		}
		lo, hi = math.Min(lo, l), math.Max(hi, h)
	}
	wantMax := 0
	for c := range channels {
		var want [256]int
		for _, v := range channels[c] {
			fv := float64(v)
			if math.IsNaN(fv) {
				continue
			}
			want[min(max(int((fv-lo)/(hi-lo)*255.0), 0), 255)]++
		}
		if bins[c] != want {
			t.Fatalf("channel %d shared histogram differs from serial", c)
		}
		for _, n := range want {
			wantMax = max(wantMax, n)
		}
	}
	if maxCount != wantMax {
		t.Fatalf("shared max = %d, want %d", maxCount, wantMax)
	}
}

func TestComposeRenderQueueRunsOneAndKeepsOneWaiting(t *testing.T) {
	var q composeRenderQueue
	done := 0
	if !q.acquire(nil) {
		t.Fatal("first request was not allowed to run")
	}
	for i := 0; i < 5; i++ {
		if q.acquire(func() { done++ }) {
			t.Fatalf("request %d ran while another render was running", i)
		}
	}
	pending, callbacks := q.release()
	if !pending || len(callbacks) != 5 {
		t.Fatalf("pending=%v callbacks=%d, want one waiting request with 5 callbacks", pending, len(callbacks))
	}
	for _, fn := range callbacks {
		fn()
	}
	if done != 5 {
		t.Fatalf("%d callbacks ran, want 5", done)
	}
	if !q.acquire(nil) {
		t.Fatal("waiting request could not start after release")
	}
	if pending, callbacks := q.release(); pending || callbacks != nil {
		t.Fatal("queue reports a waiting request after it started")
	}
}

func BenchmarkBuildComposePreviewData(b *testing.B) {
	const w, h = 4096, 4096
	imgs := []*models.LoadedImage{composeTestImage(w, h, 1), composeTestImage(w, h, 1.5), composeTestImage(w, h, 0.7)}
	levels := defaultRGBLevels()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buildComposePreviewData(context.Background(), imgs, false, true, levels, func(ctx context.Context) ([]byte, int, int, [3]histogram.Stats, error) {
			buf, cw, ch, stats := processing.ComposeRGB(ctx, imgs)
			return buf, cw, ch, stats, nil
		})
	}
}

func TestCloneLoadedImageForStretchMatchSharesPixelsButNotSettings(t *testing.T) {
	img := composeTestImage(8, 4, 1)
	clone := cloneLoadedImageForStretchMatch(img)
	if &clone.HDU.Data.Pixels[0] != &img.HDU.Data.Pixels[0] {
		t.Fatal("clone copied the pixel plane")
	}
	clone.Black, clone.Mode = 99, stretch.Log
	if img.Black == 99 || img.Mode == stretch.Log {
		t.Fatal("changing the clone's stretch settings changed the source")
	}
	if cloneLoadedImageForStretchMatch(nil) != nil {
		t.Fatal("nil clone is not nil")
	}
}
