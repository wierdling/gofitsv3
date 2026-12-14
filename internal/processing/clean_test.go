package processing

import (
	"math"
	"testing"
)

func TestBuildCRMasksFromModelRecoversAdjacentHalo(t *testing.T) {
	width, height := 7, 7
	pixels := make([]float32, width*height)
	model := make([]float32, width*height)

	pixels[3*width+3] = 10
	pixels[2*width+3] = 1.5
	pixels[4*width+3] = 1.5
	pixels[3*width+2] = 1.5
	pixels[3*width+4] = 1.5
	pixels[1*width+1] = 1.5

	frames := []FrameInfo{{
		Pixels:      pixels,
		Width:       width,
		Height:      height,
		SourceToRef: IdentityTransform(),
		RefToSource: IdentityTransform(),
		Sigma:       1,
	}}

	masks := BuildCRMasksFromModel(frames, model, width, height, 0, 0, 1, DrizzleStyleCROptions{
		SeedSNR:    4,
		DerivScale: 0,
	})
	mask := masks[0]

	for _, idx := range []int{
		3*width + 3,
		2*width + 3,
		4*width + 3,
		3*width + 2,
		3*width + 4,
	} {
		if !mask[idx] {
			t.Fatalf("expected halo pixel %d to be flagged", idx)
		}
	}
	if mask[1*width+1] {
		t.Fatalf("isolated bright pixel should not be pulled into the CR mask")
	}
}

func TestBuildCRMasksFromModelDoesNotOvergrowWeakNeighbor(t *testing.T) {
	width, height := 7, 7
	pixels := make([]float32, width*height)
	model := make([]float32, width*height)

	pixels[3*width+3] = 10
	pixels[3*width+4] = 0.4

	frames := []FrameInfo{{
		Pixels:      pixels,
		Width:       width,
		Height:      height,
		SourceToRef: IdentityTransform(),
		RefToSource: IdentityTransform(),
		Sigma:       1,
	}}

	masks := BuildCRMasksFromModel(frames, model, width, height, 0, 0, 1, DrizzleStyleCROptions{
		SeedSNR:    4,
		DerivScale: 0,
	})
	mask := masks[0]

	if !mask[3*width+3] {
		t.Fatalf("expected seed pixel to be flagged")
	}
	if mask[3*width+4] {
		t.Fatalf("weak neighbor should not be pulled into the CR mask")
	}
}

func TestBuildCRMasksFromModelNoisePlaneRaisesThreshold(t *testing.T) {
	width, height := 7, 7
	model := make([]float32, width*height)
	model[3*width+3] = 10

	pixels := make([]float32, width*height)
	pixels[3*width+3] = 15 // excess of 5 over the model

	base := FrameInfo{
		Pixels:      pixels,
		Width:       width,
		Height:      height,
		SourceToRef: IdentityTransform(),
		RefToSource: IdentityTransform(),
		Sigma:       1, // 5 > SeedSNR*1 => would flag without a noise plane
	}
	opts := DrizzleStyleCROptions{SeedSNR: 4, DerivScale: 0}

	// Without a noise plane the flat sigma flags the borderline excess.
	flat := base
	if m := BuildCRMasksFromModel([]FrameInfo{flat}, model, width, height, 0, 0, 1, opts); !m[0][3*width+3] {
		t.Fatal("expected flat-sigma detection to flag the borderline excess")
	}

	// A larger local noise (e.g. a bright region's ERR) raises the floor above
	// the excess, so the same pixel is no longer flagged.
	noise := make([]float32, width*height)
	for i := range noise {
		noise[i] = 2 // floor = SeedSNR*2 = 8 > excess of 5
	}
	withNoise := base
	withNoise.Noise = noise
	if m := BuildCRMasksFromModel([]FrameInfo{withNoise}, model, width, height, 0, 0, 1, opts); m[0][3*width+3] {
		t.Fatal("per-pixel noise plane should suppress the borderline excess")
	}
}

func TestBilinearSampleRenormalizesOverFiniteCorners(t *testing.T) {
	width, height := 2, 2
	nan := float32(math.NaN())
	pixels := []float32{1, 2, 3, nan} // corner (1,1) is NaN (coverage edge)

	// Center sample: equal weights, NaN corner dropped => mean of {1,2,3}.
	if got := bilinearSample(pixels, width, height, 0.5, 0.5); math.Abs(got-2.0) > 1e-9 {
		t.Fatalf("center sample = %v, want 2.0 (renormalized over finite corners)", got)
	}
	// All-finite stencil still interpolates exactly at a corner.
	if got := bilinearSample(pixels, width, height, 0, 0); got != 1 {
		t.Fatalf("corner (0,0) sample = %v, want 1", got)
	}
	// Fully out of bounds stays NaN.
	if got := bilinearSample(pixels, width, height, -1, 0); !math.IsNaN(got) {
		t.Fatalf("out-of-bounds sample = %v, want NaN", got)
	}
}

func TestRemoveCosmicRaysHandlesShorterMasterMask(t *testing.T) {
	width, height := 4, 4
	pixels := make([]float32, width*height)
	masterMask := make([]bool, 10)
	pixels[5] = 100

	cleaned := RemoveCosmicRays(pixels, width, height, 1, 1, masterMask)

	if len(cleaned) != len(pixels) {
		t.Fatalf("cleaned length = %d, want %d", len(cleaned), len(pixels))
	}
}

// On a frame large enough to use the row-parallel loops, exactly the injected
// cosmic rays (and nothing else) are flagged, including ones on rows next to
// the frame border and under a rotated blot mapping, and repeated runs give
// the same mask.
func TestBuildCRMasksFromModelLargeFrameParallelRows(t *testing.T) {
	const width, height = 400, 300
	const outW, outH = 600, 600
	model := make([]float32, outW*outH)
	for i := range model {
		model[i] = 100 + 0.02*float32(i%outW) + 0.01*float32(i/outW)
	}
	// Rotation by about 10 degrees plus a shift, as a full-WCS MapFunc would give.
	const c, s = 0.9848, 0.1736
	mapFunc := func(x, y float64) (float64, float64) { return c*x - s*y + 120, s*x + c*y + 60 }
	pixels := make([]float32, width*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ox, oy := mapFunc(float64(x), float64(y))
			pixels[y*width+x] = float32(100 + 0.02*ox + 0.01*oy)
		}
	}
	hits := map[int]bool{}
	for y := 1; y < height-1; y += 7 {
		x := 1 + (y*37)%(width-2)
		pixels[y*width+x] += 500
		hits[y*width+x] = true
	}
	frame := FrameInfo{Pixels: pixels, Width: width, Height: height, Sigma: 1, MapFunc: mapFunc}
	opts := DrizzleStyleCROptions{SeedSNR: 4, DerivScale: 1.2}
	first := BuildCRMasksFromModel([]FrameInfo{frame}, model, outW, outH, 0, 0, 1, opts)[0]
	if len(first) != width*height {
		t.Fatalf("mask has %d pixels, want %d", len(first), width*height)
	}
	for idx, flagged := range first {
		if flagged != hits[idx] {
			t.Fatalf("pixel (%d,%d): flagged=%v, injected=%v", idx%width, idx/width, flagged, hits[idx])
		}
	}
	if len(hits) < 40 {
		t.Fatalf("only %d cosmic rays injected", len(hits))
	}
	for run := 0; run < 3; run++ {
		again := BuildCRMasksFromModel([]FrameInfo{frame}, model, outW, outH, 0, 0, 1, opts)[0]
		for idx := range first {
			if again[idx] != first[idx] {
				t.Fatalf("run %d differs at pixel %d", run, idx)
			}
		}
	}
}

func TestParallelRowsVisitsEachRowOnce(t *testing.T) {
	for _, bounds := range [][2]int{{0, 0}, {0, 1}, {1, 63}, {0, 64}, {3, 1000}, {5, 2}} {
		counts := make([]int32, 1001)
		parallelRows(bounds[0], bounds[1], func(y int) { counts[y]++ })
		for y, n := range counts {
			want := int32(0)
			if y >= bounds[0] && y < bounds[1] {
				want = 1
			}
			if n != want {
				t.Fatalf("rows [%d,%d): row %d visited %d times, want %d", bounds[0], bounds[1], y, n, want)
			}
		}
	}
}
