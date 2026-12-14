package mosaic

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"gofitsv3/internal/processing"
)

// affinePlanned returns a planned input mapped by a plain affine (no WCS
// mapper), with deterministic varied pixels.
func affinePlanned(name string, w, h int, t processing.AffineTransform) (plannedInput, []float32) {
	pixels := make([]float32, w*h)
	for i := range pixels {
		pixels[i] = float32((i*31+len(name)*7)%97) + 10
	}
	return plannedInput{input: makeInput(name, w, h, nil, headerWithCRPIX(1, 1)), sourceToRef: t}, pixels
}

func rotatedShift(angleDeg, dx, dy float64) processing.AffineTransform {
	a := angleDeg * math.Pi / 180
	return processing.AffineTransform{A: math.Cos(a), B: -math.Sin(a), C: dx, D: math.Sin(a), E: math.Cos(a), F: dy}
}

// writeSepProducts drizzles each frame into box-size or full-canvas products.
func writeSepProducts(t *testing.T, frames []plannedInput, pixels [][]float32, width, height int, kernel DrizzleKernel, boxed bool) []sepProduct {
	t.Helper()
	dir := t.TempDir()
	products := make([]sepProduct, len(frames))
	for i := range frames {
		box := fullOutputBox(width, height)
		if boxed {
			box = sourceRowsOutputBox(&frames[i], 0, frames[i].input.HDU.Data.Height, width, height, 0, 0, 1, kernelFootprintMargin(1))
		}
		sep := drizzleSepFrame(frames[i], pixels[i], box, 0, 0, 1, 1, kernel, WeightUniform)
		products[i].Box = sep.Box
		if sep.Box.empty() {
			continue
		}
		products[i].Path = filepath.Join(dir, fmt.Sprintf("sep_%d.f32", i))
		if err := writeFloat32File(products[i].Path, sep.Image); err != nil {
			t.Fatalf("writeFloat32File: %v", err)
		}
	}
	return products
}

// The median model built from bounding-box products must equal the model built
// from full-canvas products. The box origin shift changes kernel coordinates
// only at float64 rounding level, so the tolerance is 1e-3 on pixel values of
// order 100.
func TestMedianModelFromBoxedProductsMatchesFullCanvas(t *testing.T) {
	const width, height = 90, 70
	transforms := []processing.AffineTransform{
		rotatedShift(0, 5.25, 4.5),
		rotatedShift(12, 30.4, 8.1),
		rotatedShift(-20, 20.7, 35.3),
		rotatedShift(33, 55.2, 20.6),
		rotatedShift(5, 70.5, 50.5),   // partly off the canvas
		rotatedShift(0, 400.0, 400.0), // wholly off the canvas
	}
	frames := make([]plannedInput, len(transforms))
	pixels := make([][]float32, len(transforms))
	for i, tr := range transforms {
		frames[i], pixels[i] = affinePlanned(fmt.Sprintf("f%d.fits", i), 24, 20, tr)
	}
	for _, kernel := range []DrizzleKernel{KernelTurbo, KernelSquare, KernelGaussian, KernelLanczos3, KernelPoint, KernelTophat} {
		t.Run(fmt.Sprintf("kernel%d", kernel), func(t *testing.T) {
			full := writeSepProducts(t, frames, pixels, width, height, kernel, false)
			boxed := writeSepProducts(t, frames, pixels, width, height, kernel, true)
			if !boxed[5].Box.empty() || boxed[5].Path != "" {
				t.Fatalf("off-canvas frame got box %+v path %q", boxed[5].Box, boxed[5].Path)
			}
			if b := boxed[4].Box; b.empty() || b.X0+b.W != width || b.Y0+b.H != height {
				t.Fatalf("partly off-canvas box %+v not clamped to %dx%d", b, width, height)
			}
			if b := boxed[0].Box; b.pixels() >= int64(width*height)/2 {
				t.Fatalf("box %+v is not smaller than the canvas", b)
			}
			n := len(frames)
			want, err := buildMedianModelFromFiles(full, width, height, n, nil)
			if err != nil {
				t.Fatalf("full-canvas model: %v", err)
			}
			got, err := buildMedianModelFromFiles(boxed, width, height, n, nil)
			if err != nil {
				t.Fatalf("boxed model: %v", err)
			}
			if idx, ok := equalFloat32(want, got, 1e-3); !ok {
				t.Fatalf("model differs at %d (x=%d y=%d): full=%v boxed=%v", idx, idx%width, idx/width, sampleAt(want, idx), sampleAt(got, idx))
			}
			covered := 0
			for _, v := range got {
				if !math.IsNaN(float64(v)) {
					covered++
				}
			}
			if covered < 1000 {
				t.Fatalf("only %d covered model pixels", covered)
			}
		})
	}
}

// A band height of one row and the single-band result must agree for boxed
// products, including rows covered by one frame and columns covered by none.
func TestMedianModelBoxedBandingAndSparseRegions(t *testing.T) {
	const width, height, n = 12, 10, 5
	dir := t.TempDir()
	boxes := []outputBox{
		{X0: 0, Y0: 0, W: 5, H: 4},
		{X0: 2, Y0: 1, W: 6, H: 6},
		{X0: 3, Y0: 2, W: 4, H: 3},
		{X0: 9, Y0: 7, W: 3, H: 3}, // a region no other frame covers
	}
	products := make([]sepProduct, 0, len(boxes)+1)
	for f, b := range boxes {
		img := make([]float32, b.W*b.H)
		for i := range img {
			img[i] = float32((i*5+f*11)%17) - 3
			if x := b.X0 + i%b.W; x == 4 {
				img[i] = float32(math.NaN()) // column 4 is uncovered in every frame
			}
		}
		path := filepath.Join(dir, fmt.Sprintf("sep_%d.f32", f))
		if err := writeFloat32File(path, img); err != nil {
			t.Fatal(err)
		}
		products = append(products, sepProduct{Path: path, Box: b})
	}
	products = append(products, sepProduct{}) // a frame with no product

	// Reference: brute force over every frame per pixel.
	want := make([]float32, width*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var vals []float32
			for f, b := range boxes {
				if x < b.X0 || x >= b.X0+b.W || y < b.Y0 || y >= b.Y0+b.H || x == 4 {
					continue
				}
				i := (y-b.Y0)*b.W + (x - b.X0)
				vals = append(vals, float32((i*5+f*11)%17)-3)
			}
			want[y*width+x] = combineMinMed(vals, n)
		}
	}

	saved := crModelMemBudget
	defer func() { crModelMemBudget = saved }()
	for _, budget := range []int64{1 << 30, 100, 1} {
		crModelMemBudget = budget
		got, err := buildMedianModelFromFiles(products, width, height, n, nil)
		if err != nil {
			t.Fatalf("budget %d: %v", budget, err)
		}
		if idx, ok := equalFloat32(want, got, 0); !ok {
			t.Fatalf("budget %d: model differs at %d: want %v got %v", budget, idx, sampleAt(want, idx), sampleAt(got, idx))
		}
	}
	for y := 0; y < height; y++ {
		if v := want[y*width+4]; !math.IsNaN(float64(v)) {
			t.Fatalf("all-NaN column has value %v at row %d", v, y)
		}
	}
	if v := want[8*width+10]; math.IsNaN(float64(v)) {
		t.Fatal("single-frame region is NaN")
	}
}

func TestMedianModelCancelAndBadBox(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sep.f32")
	if err := writeFloat32File(path, make([]float32, 12)); err != nil {
		t.Fatal(err)
	}
	ok := []sepProduct{{Path: path, Box: outputBox{X0: 1, Y0: 1, W: 4, H: 3}}}
	if _, err := buildMedianModelFromFiles(ok, 8, 8, 1, func() bool { return true }); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled model returned %v, want ErrCancelled", err)
	}
	bad := []sepProduct{{Path: path, Box: outputBox{X0: 6, Y0: 1, W: 4, H: 3}}}
	if _, err := buildMedianModelFromFiles(bad, 8, 8, 1, nil); err == nil {
		t.Fatal("box outside the canvas was accepted")
	}
}

func TestWorkersForBudget(t *testing.T) {
	const mib = int64(1) << 20
	tests := []struct {
		name      string
		cpu       int
		budget    int64
		perWorker int64
		floor     int
		want      int
	}{
		{"small frames use every CPU", 16, 2048 * mib, 1 * mib, 1, 16},
		{"budget limits workers", 16, 2048 * mib, 360 * mib, 1, 5},
		{"huge frame still gets one worker", 16, 2048 * mib, 4096 * mib, 1, 1},
		{"floor wins over budget", 16, 2048 * mib, 4096 * mib, 4, 4},
		{"floor never exceeds CPUs", 2, 2048 * mib, 4096 * mib, 4, 2},
		{"zero per-worker cost", 8, 2048 * mib, 0, 1, 8},
		{"zero CPUs reported", 0, 2048 * mib, 1 * mib, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := workersForBudget(tt.cpu, tt.budget, tt.perWorker, tt.floor); got != tt.want {
				t.Fatalf("workersForBudget = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestCRWorkerMemBudgetFollowsCanvas(t *testing.T) {
	if got := crWorkerMemBudget(100, 100); got != crWorkerMemFloor {
		t.Fatalf("small canvas budget = %d, want floor %d", got, crWorkerMemFloor)
	}
	// 26000 x 13000 canvas: two float32 planes are about 2.7 GB.
	if got, want := crWorkerMemBudget(26000, 13000), int64(2*26000*13000*4); got != want {
		t.Fatalf("large canvas budget = %d, want %d", got, want)
	}
	// A 4088x4088 detector whose box is 1.2x its area fits several workers.
	frame := int64(4088 * 4088)
	if got := sepConcurrency(crWorkerMemBudget(26000, 13000), frame*12/10, frame); got < 2 && cpuWorkers() >= 2 {
		t.Fatalf("sepConcurrency = %d for a Roman mosaic, want at least 2", got)
	}
	rate, counts := maskConcurrency(crWorkerMemFloor, frame, false), maskConcurrency(crWorkerMemFloor, frame, true)
	if rate < 1 || rate > cpuWorkers() || counts > rate {
		t.Fatalf("maskConcurrency rate=%d counts=%d, want 1 <= counts <= rate <= %d", rate, counts, cpuWorkers())
	}
	// 2 GiB over 21 bytes x 16.7M pixels is six workers; with normalized
	// copies (29 bytes) it is four.
	if cpuWorkers() >= 6 && (rate != 6 || counts != 4) {
		t.Fatalf("maskConcurrency rate=%d counts=%d, want 6 and 4", rate, counts)
	}
}
