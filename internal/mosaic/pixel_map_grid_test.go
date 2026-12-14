package mosaic

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"gofitsv3/internal/processing"
)

// gridMaxError measures a grid against the exact mapping on a dense lattice of
// integer and half-integer source positions.
func gridMaxError(t *testing.T, g *pixelMapGrid, width, height, stride int, exact func(x, y float64) (float64, float64)) float64 {
	t.Helper()
	worst := 0.0
	for y := 0.0; y <= float64(height-1); y += float64(stride) / 2 {
		for x := 0.0; x <= float64(width-1); x += float64(stride) / 2 {
			gx, gy, ok := g.at(x, y)
			if !ok {
				t.Fatalf("grid rejected in-frame point (%v,%v)", x, y)
			}
			ex, ey := exact(x, y)
			worst = math.Max(worst, math.Max(math.Abs(gx-ex), math.Abs(gy-ey)))
		}
	}
	return worst
}

func TestPixelMapGridReproducesSmoothMapping(t *testing.T) {
	const width, height = 517, 403 // not multiples of the step: narrow last cells
	// A rotation plus a quadratic distortion of about 2 px at the corners.
	exact := func(x, y float64) (float64, float64) {
		u, v := x-258, y-201
		return 0.9*x - 0.4*y + 2e-5*u*u + 1e-5*u*v + 30, 0.4*x + 0.9*y - 1.5e-5*v*v + 12
	}
	g := newPixelMapGrid(width, height, 16, exact)
	if g == nil {
		t.Fatal("no grid for a smooth mapping")
	}
	if g.nodeX[g.nx-1] != width-1 || g.nodeY[g.ny-1] != height-1 {
		t.Fatalf("last nodes (%v,%v) are not the last pixel", g.nodeX[g.nx-1], g.nodeY[g.ny-1])
	}
	measured := gridMaxError(t, g, width, height, 3, exact)
	if measured > 0.005 {
		t.Fatalf("dense-lattice error %.4g px exceeds 0.005", measured)
	}
	// The cell-centre error the grid reports must bound what callers see.
	if measured > g.maxError*1.05+1e-9 {
		t.Fatalf("dense-lattice error %.4g exceeds reported maxError %.4g", measured, g.maxError)
	}
	// Nodes are exact.
	for _, pt := range [][2]float64{{0, 0}, {16, 32}, {width - 1, height - 1}, {width - 1, 0}} {
		gx, gy, _ := g.at(pt[0], pt[1])
		ex, ey := exact(pt[0], pt[1])
		if math.Abs(gx-ex) > 1e-9 || math.Abs(gy-ey) > 1e-9 {
			t.Fatalf("node (%v,%v): grid (%v,%v), exact (%v,%v)", pt[0], pt[1], gx, gy, ex, ey)
		}
	}
	for _, pt := range [][2]float64{{-0.5, 3}, {3, -1}, {width - 0.5, 3}, {3, height}, {math.NaN(), 3}} {
		if _, _, ok := g.at(pt[0], pt[1]); ok {
			t.Fatalf("grid accepted out-of-frame point (%v,%v)", pt[0], pt[1])
		}
	}
}

func TestNewPixelMapGridRejectsNonFiniteMapping(t *testing.T) {
	nanNode := func(x, y float64) (float64, float64) {
		if x == 32 && y == 48 {
			return math.NaN(), 0
		}
		return x, y
	}
	if g := newPixelMapGrid(200, 200, 16, nanNode); g != nil {
		t.Fatal("grid built over a NaN node")
	}
	nanCentre := func(x, y float64) (float64, float64) {
		if x == 40 && y == 56 {
			return math.Inf(1), 0
		}
		return x, y
	}
	if g := newPixelMapGrid(200, 200, 16, nanCentre); g != nil {
		t.Fatal("grid built over a non-finite cell centre")
	}
}

// mapperPlanned returns a planned input with a real WCS mapper (TAN with a
// rotated, arcsecond-scale CD matrix), so buildPixelMapGrid applies.
func mapperPlanned(t *testing.T, width, height int) plannedInput {
	t.Helper()
	header := func(crpix1, crpix2, rotDeg float64) map[string]string {
		const s = 0.11 / 3600
		r := rotDeg * math.Pi / 180
		return map[string]string{
			"CRPIX1": fmt.Sprint(crpix1), "CRPIX2": fmt.Sprint(crpix2),
			"CRVAL1": "83.8", "CRVAL2": "-5.4",
			"CD1_1": fmt.Sprint(-s * math.Cos(r)), "CD1_2": fmt.Sprint(s * math.Sin(r)),
			"CD2_1": fmt.Sprint(s * math.Sin(r)), "CD2_2": fmt.Sprint(s * math.Cos(r)),
			"CTYPE1": "'RA---TAN'", "CTYPE2": "'DEC--TAN'",
		}
	}
	ref := makeInput("ref.fits", width, height, nil, headerWithCRPIX(1, 1))
	ref.HDU.Header.Cards = header(float64(width)/2, float64(height)/2, 0)
	src := makeInput("src.fits", width, height, nil, headerWithCRPIX(1, 1))
	src.HDU.Header.Cards = header(float64(width)/2+40, float64(height)/2-25, 14)
	mapper, err := newInputMapper(src, ref)
	if err != nil {
		t.Fatalf("newInputMapper: %v", err)
	}
	return plannedInput{input: src, mapper: mapper, sourceToRef: processing.IdentityTransform()}
}

func TestBuildPixelMapGridAppliesOnlyWhereItHelps(t *testing.T) {
	p := mapperPlanned(t, 400, 300)
	p.input.OffsetX, p.input.OffsetY = 3.25, -1.5
	g := buildPixelMapGrid(&p)
	if g == nil {
		t.Fatal("no grid for a WCS-mapped frame")
	}
	if g.maxError > pixelMapGridTolerance {
		t.Fatalf("grid maxError %.3g exceeds tolerance", g.maxError)
	}
	// The grid carries the manual offset, and mapPixel uses it.
	withGrid := p.withPixelMapGrid()
	for _, pt := range [][2]float64{{0, 0}, {123, 45}, {399, 299}, {200.5, 17.25}} {
		ex, ey := p.mapPixelExact(pt[0], pt[1])
		gx, gy := withGrid.mapPixel(pt[0], pt[1])
		if math.Abs(gx-ex) > pixelMapGridTolerance || math.Abs(gy-ey) > pixelMapGridTolerance {
			t.Fatalf("(%v,%v): grid (%v,%v), exact (%v,%v)", pt[0], pt[1], gx, gy, ex, ey)
		}
	}
	// Outside the frame mapPixel falls back to the exact mapping.
	ex, ey := p.mapPixelExact(-10, 500)
	if gx, gy := withGrid.mapPixel(-10, 500); gx != ex || gy != ey {
		t.Fatalf("out-of-frame point used the grid: (%v,%v) vs exact (%v,%v)", gx, gy, ex, ey)
	}

	small := mapperPlanned(t, pixelMapGridMinSize-1, 300)
	if buildPixelMapGrid(&small) != nil {
		t.Fatal("small frame got a grid")
	}
	affine, _ := affinePlanned("a.fits", 400, 300, rotatedShift(10, 1, 2))
	if buildPixelMapGrid(&affine) != nil {
		t.Fatal("affine-only frame got a grid")
	}

	// A tolerance no grid can meet leaves the exact mapping in place.
	saved := pixelMapGridTolerance
	defer func() { pixelMapGridTolerance = saved }()
	pixelMapGridTolerance = 0
	p.input.HasManualTransform = true
	p.input.ManualTransform = processing.AffineTransform{A: 1, B: 0.01, E: 1}
	if g := buildPixelMapGrid(&p); g != nil && g.maxError > 0 {
		t.Fatalf("grid with error %.3g accepted at zero tolerance", g.maxError)
	}
}

// A mapping with a jump cannot be followed by a grid at any spacing, so the
// frame keeps the exact mapping.
func TestPixelMapGridDiscontinuityFallsBackToExact(t *testing.T) {
	jump := func(x, y float64) (float64, float64) {
		if x > 100.2 {
			return x + 5, y
		}
		return x, y
	}
	for step := pixelMapGridStep; step >= pixelMapGridMinStep; step /= 2 {
		g := newPixelMapGrid(300, 300, step, jump)
		if g != nil && g.maxError <= pixelMapGridTolerance {
			t.Fatalf("step %d: discontinuous mapping accepted with error %.3g", step, g.maxError)
		}
	}
}

// The box of a distorted block must contain an extreme that lies on an edge
// midpoint, not at a corner.
func TestSourceRowsOutputBoxFollowsEdgeBulge(t *testing.T) {
	const width, height = 200, 160
	p := mapperPlanned(t, width, height)
	// Hand-built grid: identity plus a bulge that pushes the middle of the top
	// and left edges outwards by up to 9 px.
	bulge := func(x, y float64) (float64, float64) {
		u, v := x/float64(width-1), y/float64(height-1)
		return x + 50 - 36*v*(1-v)*(1-u), y + 50 - 36*u*(1-u)*(1-v)
	}
	p.grid = newPixelMapGrid(width, height, 4, bulge)
	if p.grid == nil {
		t.Fatal("no grid")
	}
	box := sourceRowsOutputBox(&p, 0, height, 600, 600, 0, 0, 1, 0)
	lox, loy := math.Inf(1), math.Inf(1)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			ox, oy := p.mapOutputPixel(float64(x), float64(y), 0, 0, 1)
			lox, loy = math.Min(lox, ox), math.Min(loy, oy)
		}
	}
	if lox > 42 || loy > 42 {
		t.Fatalf("test mapping has no bulge: min (%v,%v)", lox, loy)
	}
	if float64(box.X0) > lox || float64(box.Y0) > loy {
		t.Fatalf("box %+v misses the bulge at (%v,%v)", box, lox, loy)
	}
	// Corners alone would have given a box starting at 50.
	if box.X0 >= 50 || box.Y0 >= 50 {
		t.Fatalf("box %+v was computed from corners only", box)
	}
}

// On real Roman, JWST and HST fixtures the grid must stay within tolerance of
// the exact mapping on a dense lattice, not only at cell centres.
func TestPixelMapGridRealFixtures(t *testing.T) {
	fixtures := []string{
		filepath.Join("..", "..", "TestImages", "Roman", "r0102808009001001001_0001_wfi01_f146_cal.asdf"),
		filepath.Join("..", "..", "TestImages", "Roman", "r0102808009001001001_0001_wfi18_f146_cal.asdf"),
		filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf"),
		filepath.Join("..", "..", "TestImages", "jw09224001001_02101_00001_mirimage_cal.fits"),
		filepath.Join("..", "..", "TestImages", "RotationalError", "hst_16223_08_wfc3_uvis_f606w_iedv08h4_flc.fits"),
		filepath.Join("..", "..", "TestImages", "j8m8a4lkq_flt.fits"),
	}
	ran := false
	for _, path := range fixtures {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		ran = true
		t.Run(filepath.Base(path), func(t *testing.T) {
			inputs, err := LoadInputsMetadataFromPath(path)
			if err != nil {
				t.Fatalf("LoadInputsMetadataFromPath: %v", err)
			}
			planned, _, _, _, _, _, err := planInputs(inputs, 1)
			if err != nil {
				t.Fatalf("planInputs: %v", err)
			}
			p := planned[0]
			g := buildPixelMapGrid(&p)
			if g == nil {
				t.Fatal("no grid within tolerance for a real fixture")
			}
			w, h := p.input.HDU.Data.Width, p.input.HDU.Data.Height
			measured := gridMaxError(t, g, w, h, 37, p.mapPixelExact)
			t.Logf("step=%d reported maxError=%.3g px, dense-lattice error=%.3g px", g.step, g.maxError, measured)
			if measured > pixelMapGridTolerance {
				t.Fatalf("dense-lattice error %.4g px exceeds tolerance %.4g", measured, pixelMapGridTolerance)
			}
		})
	}
	if !ran {
		t.Skip("no real fixtures available")
	}
}
