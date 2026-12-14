package mosaic

import (
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

// outputBox is a rectangle of output-canvas pixels: columns [X0, X0+W) and
// rows [Y0, Y0+H).
type outputBox struct {
	X0, Y0, W, H int
}

func (b outputBox) empty() bool { return b.W <= 0 || b.H <= 0 }

func (b outputBox) pixels() int64 {
	if b.empty() {
		return 0
	}
	return int64(b.W) * int64(b.H)
}

func fullOutputBox(width, height int) outputBox {
	return outputBox{W: width, H: height}
}

// kernelFootprintMargin is the number of output pixels a drizzle kernel can
// reach beyond a mapped source-pixel centre, with slack. The widest kernels are
// the Gaussian (3 sigma, about 1.3 drop sizes) and Lanczos-3 (3 pixels).
func kernelFootprintMargin(dropSize float64) int {
	return int(math.Ceil(2*normalizedDropSize(dropSize))) + 4
}

// sourceRowsOutputBox returns the output-canvas rectangle that source rows
// [y0, y1) of p can deposit into: the bounds of the mapped block outline,
// padded by margin and clamped to the canvas. The mapping is continuous and
// one-to-one, so the extremes of a block lie on its outline; every outline
// pixel is mapped because distortion can put an extreme between corners.
//
// When any outline pixel fails to map (NaN or an absurd coordinate) the whole
// canvas is returned, so a caller never loses deposits to a box that is too
// small. A block that maps wholly outside the canvas yields an empty box.
func sourceRowsOutputBox(p *plannedInput, y0, y1, width, height int, minX, minY, scale float64, margin int) outputBox {
	srcW := p.input.HDU.Data.Width
	if srcW <= 0 || y1 <= y0 || width <= 0 || height <= 0 {
		return outputBox{}
	}
	lox, loy := math.Inf(1), math.Inf(1)
	hix, hiy := math.Inf(-1), math.Inf(-1)
	ok := true
	visit := func(x, y int) {
		ox, oy := p.mapOutputPixel(float64(x), float64(y), minX, minY, scale)
		if math.IsNaN(ox) || math.IsNaN(oy) || math.Abs(ox) > 1e9 || math.Abs(oy) > 1e9 {
			ok = false
			return
		}
		lox, hix = math.Min(lox, ox), math.Max(hix, ox)
		loy, hiy = math.Min(loy, oy), math.Max(hiy, oy)
	}
	for x := 0; x < srcW && ok; x++ {
		visit(x, y0)
		visit(x, y1-1)
	}
	for y := y0; y < y1 && ok; y++ {
		visit(0, y)
		visit(srcW-1, y)
	}
	if !ok {
		return fullOutputBox(width, height)
	}
	x0 := int(math.Floor(lox)) - margin
	y0o := int(math.Floor(loy)) - margin
	x1 := int(math.Ceil(hix)) + margin + 1 // exclusive
	y1o := int(math.Ceil(hiy)) + margin + 1
	if x0 < 0 {
		x0 = 0
	}
	if y0o < 0 {
		y0o = 0
	}
	if x1 > width {
		x1 = width
	}
	if y1o > height {
		y1o = height
	}
	if x1 <= x0 || y1o <= y0o {
		return outputBox{}
	}
	return outputBox{X0: x0, Y0: y0o, W: x1 - x0, H: y1o - y0o}
}

// boxesOverlap reports whether two output boxes share at least one pixel.
func boxesOverlap(a, b outputBox) bool {
	if a.empty() || b.empty() {
		return false
	}
	return a.X0 < b.X0+b.W && b.X0 < a.X0+a.W && a.Y0 < b.Y0+b.H && b.Y0 < a.Y0+a.H
}

// workersForBudget returns how many workers fit a memory budget: at most cpu,
// at most budget/perWorker, and never fewer than floor (minimum 1).
func workersForBudget(cpu int, budget, perWorker int64, floor int) int {
	workers := cpu
	if perWorker > 0 {
		if byBudget := budget / perWorker; byBudget < int64(workers) {
			workers = int(byBudget)
		}
	}
	if floor > cpu {
		floor = cpu
	}
	if workers < floor {
		workers = floor
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

// parallelFor runs fn(i) for i in [0, n) on up to workers goroutines and
// waits for all of them. Indexes are handed out dynamically.
func parallelFor(n, workers int, fn func(i int)) {
	if n <= 0 {
		return
	}
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next int64 = -1
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for {
				i := int(atomic.AddInt64(&next, 1))
				if i >= n {
					return
				}
				fn(i)
			}
		}()
	}
	wg.Wait()
}

func cpuWorkers() int {
	if n := runtime.NumCPU(); n > 1 {
		return n
	}
	return 1
}
