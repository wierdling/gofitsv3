package mosaic

import (
	"fmt"
	"math"

	"gofitsv3/internal/debuglog"
)

// pixelMapGridTolerance is the largest interpolation error, in reference
// pixels, a pixel-map grid may have. A grid that cannot meet it is not used and
// the frame keeps the exact mapping. It is a var so tests can change it.
var pixelMapGridTolerance = 0.005

const (
	// pixelMapGridStep is the first node spacing tried, in source pixels.
	pixelMapGridStep = 16
	// pixelMapGridMinStep is the finest spacing tried before giving up.
	pixelMapGridMinStep = 4
	// pixelMapGridMinSize is the smallest frame side that gets a grid. Small
	// frames gain nothing and keep the exact mapping bit for bit.
	pixelMapGridMinSize = 128
)

// pixelMapGrid holds exact source-to-reference pixel mappings on a regular
// grid of source pixels and interpolates between them bilinearly. Evaluating a
// native GWCS or SIP mapping for every pixel of every pass dominates the cost
// of drizzling large frames; the mapping is smooth, so a grid measured to stay
// within pixelMapGridTolerance of the exact mapping replaces it.
type pixelMapGrid struct {
	step   int
	nx, ny int
	// nodeX/nodeY are the source coordinates of the node columns and rows. The
	// last node sits on the last source pixel, so the last cell may be narrower.
	nodeX, nodeY []float64
	invDX, invDY []float64 // 1 / cell width per cell
	maxX, maxY   float64   // last source pixel covered
	rx, ry       []float64 // mapped reference coordinates, nx*ny row-major
	maxError     float64   // measured at every cell centre, reference pixels
}

// at interpolates the mapping at source pixel (x, y). ok is false outside the
// frame, where the caller must use the exact mapping.
func (g *pixelMapGrid) at(x, y float64) (rx, ry float64, ok bool) {
	if !(x >= 0 && x <= g.maxX && y >= 0 && y <= g.maxY) {
		return 0, 0, false
	}
	ix := int(x) / g.step
	if ix > g.nx-2 {
		ix = g.nx - 2
	}
	iy := int(y) / g.step
	if iy > g.ny-2 {
		iy = g.ny - 2
	}
	tx := (x - g.nodeX[ix]) * g.invDX[ix]
	ty := (y - g.nodeY[iy]) * g.invDY[iy]
	i00 := iy*g.nx + ix
	i10 := i00 + g.nx
	x0 := g.rx[i00] + (g.rx[i00+1]-g.rx[i00])*tx
	x1 := g.rx[i10] + (g.rx[i10+1]-g.rx[i10])*tx
	y0 := g.ry[i00] + (g.ry[i00+1]-g.ry[i00])*tx
	y1 := g.ry[i10] + (g.ry[i10+1]-g.ry[i10])*tx
	return x0 + (x1-x0)*ty, y0 + (y1-y0)*ty, true
}

// gridNodes returns node coordinates 0, step, 2*step, ... with the last node
// on size-1.
func gridNodes(size, step int) []float64 {
	last := size - 1
	n := (last+step-1)/step + 1
	nodes := make([]float64, n)
	for i := range nodes {
		v := i * step
		if v > last {
			v = last
		}
		nodes[i] = float64(v)
	}
	return nodes
}

func inverseSpacing(nodes []float64) []float64 {
	inv := make([]float64, len(nodes)-1)
	for i := range inv {
		inv[i] = 1 / (nodes[i+1] - nodes[i])
	}
	return inv
}

// newPixelMapGrid samples exact on a grid with the given step over a
// width x height frame and measures the interpolation error at every cell
// centre. It returns nil when a node or a centre does not map to a finite
// position.
func newPixelMapGrid(width, height, step int, exact func(x, y float64) (float64, float64)) *pixelMapGrid {
	g := &pixelMapGrid{
		step:  step,
		nodeX: gridNodes(width, step),
		nodeY: gridNodes(height, step),
		maxX:  float64(width - 1),
		maxY:  float64(height - 1),
	}
	g.nx, g.ny = len(g.nodeX), len(g.nodeY)
	if g.nx < 2 || g.ny < 2 {
		return nil
	}
	g.invDX, g.invDY = inverseSpacing(g.nodeX), inverseSpacing(g.nodeY)
	g.rx = make([]float64, g.nx*g.ny)
	g.ry = make([]float64, g.nx*g.ny)
	workers := cpuWorkers()

	bad := make([]bool, g.ny)
	parallelFor(g.ny, workers, func(j int) {
		for i := 0; i < g.nx; i++ {
			x, y := exact(g.nodeX[i], g.nodeY[j])
			if !isFinite64(x) || !isFinite64(y) || math.Abs(x) > 1e9 || math.Abs(y) > 1e9 {
				bad[j] = true
				return
			}
			g.rx[j*g.nx+i], g.ry[j*g.nx+i] = x, y
		}
	})
	for _, b := range bad {
		if b {
			return nil
		}
	}

	rowErr := make([]float64, g.ny-1)
	parallelFor(g.ny-1, workers, func(j int) {
		cy := (g.nodeY[j] + g.nodeY[j+1]) / 2
		worst := 0.0
		for i := 0; i < g.nx-1; i++ {
			cx := (g.nodeX[i] + g.nodeX[i+1]) / 2
			ex, ey := exact(cx, cy)
			ix, iy, _ := g.at(cx, cy)
			d := math.Max(math.Abs(ex-ix), math.Abs(ey-iy))
			if math.IsNaN(d) {
				d = math.Inf(1)
			}
			worst = math.Max(worst, d)
		}
		rowErr[j] = worst
	})
	for _, e := range rowErr {
		g.maxError = math.Max(g.maxError, e)
	}
	if math.IsInf(g.maxError, 1) {
		return nil
	}
	return g
}

// buildPixelMapGrid returns an interpolation grid for p's pixel mapping, or
// nil when the frame keeps the exact mapping: no WCS mapper (a plain affine is
// already cheap), a small frame, or a mapping the grid cannot follow within
// pixelMapGridTolerance even at the finest spacing (for example one with a
// discontinuity). The spacing is halved until the measured error is within
// tolerance.
func buildPixelMapGrid(p *plannedInput) *pixelMapGrid {
	width, height := p.input.HDU.Data.Width, p.input.HDU.Data.Height
	if p.mapper == nil || width < pixelMapGridMinSize || height < pixelMapGridMinSize {
		return nil
	}
	exact := p.mapPixelExact
	worst := math.Inf(1)
	for step := pixelMapGridStep; step >= pixelMapGridMinStep; step /= 2 {
		g := newPixelMapGrid(width, height, step, exact)
		if g == nil {
			break
		}
		worst = g.maxError
		if g.maxError <= pixelMapGridTolerance {
			debuglog.Log(fmt.Sprintf("pixel map grid: %s step=%d nodes=%dx%d maxError=%.2g px",
				InputKey(p.input), step, g.nx, g.ny, g.maxError))
			return g
		}
	}
	debuglog.Log(fmt.Sprintf("pixel map grid: %s keeps the exact mapping (grid error %.3g px exceeds %.3g px)",
		InputKey(p.input), worst, pixelMapGridTolerance))
	return nil
}

// withPixelMapGrid returns a copy of p that maps pixels through an
// interpolation grid when one can be built within tolerance.
func (p plannedInput) withPixelMapGrid() plannedInput {
	if p.grid == nil {
		p.grid = buildPixelMapGrid(&p)
	}
	return p
}
