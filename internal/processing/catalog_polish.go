package processing

import (
	"math"
	"sort"
)

// polishMinPairs is the fewest pairs PolishCatalogFit refits from.
const polishMinPairs = 6

// PolishStats describes the pairs kept by PolishCatalogFit and their
// residuals under the polished transform (pixels).
type PolishStats struct {
	Used                                   int
	RMS, XRMS, YRMS, MedianError, MaxError float64
}

// PolishCatalogFit refines an accepted catalog fit t (projected -> reference
// pixel space) by least squares over every projected star that pairs with a
// reference star within the global support tolerance, clipping outliers
// iteratively at 3 sigma (sigma estimated from the median radial residual).
// A few blended or edge-cut centroids inside the RANSAC inlier threshold then
// no longer bias the transform. The fit keeps t's model: a similarity
// (rscale) unless fitgeom is "general" or t itself is a general affine. ok is
// false, and t is returned unchanged, when too few stars pair or the refit is
// not physical. Pairing uses a spatial grid, so large catalogs are cheap.
func PolishCatalogFit(projected, reference []Star, t AffineTransform, fitgeom string) (polished AffineTransform, stats PolishStats, ok bool) {
	pairs := PairByTransformGrid(projected, reference, t, tweakRegGlobalTolPx)
	if len(pairs) < polishMinPairs {
		return t, PolishStats{}, false
	}
	general := fitgeom == "general" || math.Abs(t.A-t.E) > 1e-9 || math.Abs(t.B+t.D) > 1e-9
	cur := t
	var kept []MatchedPair
	dist := make([]float64, len(pairs))
	sorted := make([]float64, len(pairs))
	keep := make([]MatchedPair, 0, len(pairs))
	for iter := 0; iter < 5; iter++ {
		for k, p := range pairs {
			x, y := ApplyAffineTransform(cur, p.RefX, p.RefY)
			dist[k] = math.Hypot(x-p.TargetX, y-p.TargetY)
		}
		copy(sorted, dist)
		sort.Float64s(sorted)
		// The median radial residual of a 2-D Gaussian is 1.1774 sigma.
		limit := math.Max(3*sorted[len(sorted)/2]/1.1774, 0.01)
		keep = keep[:0]
		for k, p := range pairs {
			if dist[k] <= limit {
				keep = append(keep, p)
			}
		}
		if len(keep) < polishMinPairs {
			break
		}
		var next AffineTransform
		var err error
		if general {
			next, err = solveLeastSquares(keep)
		} else {
			next, err = solveRScaleLeastSquares(keep)
		}
		if err != nil || !tweakRegTransformIsPhysical(next) {
			break
		}
		ok = true
		kept = append(kept[:0], keep...)
		if next == cur {
			break
		}
		cur = next
	}
	if !ok {
		return t, PolishStats{}, false
	}
	return cur, polishStats(kept, cur), true
}

func polishStats(pairs []MatchedPair, t AffineTransform) PolishStats {
	s := PolishStats{Used: len(pairs)}
	if len(pairs) == 0 {
		return s
	}
	values := make([]float64, len(pairs))
	var sx, sy float64
	for k, p := range pairs {
		x, y := ApplyAffineTransform(t, p.RefX, p.RefY)
		dx, dy := x-p.TargetX, y-p.TargetY
		sx += dx * dx
		sy += dy * dy
		values[k] = math.Hypot(dx, dy)
	}
	n := float64(len(pairs))
	s.XRMS, s.YRMS = math.Sqrt(sx/n), math.Sqrt(sy/n)
	s.RMS = math.Sqrt((sx + sy) / n)
	sort.Float64s(values)
	s.MaxError = values[len(values)-1]
	mid := len(values) / 2
	if len(values)%2 == 0 {
		s.MedianError = (values[mid-1] + values[mid]) / 2
	} else {
		s.MedianError = values[mid]
	}
	return s
}

// PairByTransformGrid returns the same pairs as pairByTransform: each target
// star in order takes the nearest unused reference star closer than radius
// under t (ties go to the lower reference index). A spatial grid over the
// reference stars makes it O(N + M) instead of O(N x M).
func PairByTransformGrid(targetStars, refStars []Star, t AffineTransform, radius float64) []MatchedPair {
	if len(targetStars) == 0 || len(refStars) == 0 || !(radius > 0) {
		return nil
	}
	grid := newStarGrid(refStars, radius)
	r2 := radius * radius
	used := make([]bool, len(refStars))
	pairs := make([]MatchedPair, 0, min(len(targetStars), len(refStars)))
	for _, ts := range targetStars {
		px := t.A*ts.X + t.B*ts.Y + t.C
		py := t.D*ts.X + t.E*ts.Y + t.F
		best := -1
		bestD := r2
		grid.visit(px, py, func(j int) {
			if used[j] {
				return
			}
			dx := px - refStars[j].X
			dy := py - refStars[j].Y
			if d := dx*dx + dy*dy; d < bestD || (d == bestD && best >= 0 && j < best) {
				bestD = d
				best = j
			}
		})
		if best >= 0 {
			used[best] = true
			pairs = append(pairs, MatchedPair{RefX: ts.X, RefY: ts.Y, TargetX: refStars[best].X, TargetY: refStars[best].Y})
		}
	}
	return pairs
}

// starGrid buckets stars into square cells of the search radius, stored as
// one index slice ordered by cell (counting sort), so a lookup scans the 3x3
// cells around a point without per-cell allocations.
type starGrid struct {
	minX, minY float64
	cell       float64
	cols, rows int
	start      []int32 // cell -> first entry in idx; len cols*rows+1
	idx        []int32
}

func newStarGrid(stars []Star, cell float64) *starGrid {
	g := &starGrid{cell: cell, minX: math.Inf(1), minY: math.Inf(1)}
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, s := range stars {
		if !isFiniteStar(s) {
			continue
		}
		g.minX, maxX = math.Min(g.minX, s.X), math.Max(maxX, s.X)
		g.minY, maxY = math.Min(g.minY, s.Y), math.Max(maxY, s.Y)
	}
	if math.IsInf(g.minX, 1) {
		g.cols, g.rows = 1, 1
		g.start = make([]int32, 2)
		return g
	}
	// Bound the cell count for sparse catalogs spread over a wide area.
	span := math.Max(maxX-g.minX, maxY-g.minY)
	if limit := 4 * math.Sqrt(float64(len(stars))+1); span/g.cell > limit {
		g.cell = span / limit
	}
	g.cols = int((maxX-g.minX)/g.cell) + 1
	g.rows = int((maxY-g.minY)/g.cell) + 1
	g.start = make([]int32, g.cols*g.rows+1)
	cellOf := make([]int32, len(stars))
	for j, s := range stars {
		if !isFiniteStar(s) {
			cellOf[j] = -1
			continue
		}
		c := int32(int((s.Y-g.minY)/g.cell)*g.cols + int((s.X-g.minX)/g.cell))
		cellOf[j] = c
		g.start[c+1]++
	}
	for c := 1; c < len(g.start); c++ {
		g.start[c] += g.start[c-1]
	}
	g.idx = make([]int32, g.start[len(g.start)-1])
	fill := append([]int32(nil), g.start[:len(g.start)-1]...)
	for j, c := range cellOf {
		if c < 0 {
			continue
		}
		g.idx[fill[c]] = int32(j)
		fill[c]++
	}
	return g
}

// visit calls fn for every star index in the 3x3 cells around (x, y). Every
// star within one cell size of (x, y) is visited.
func (g *starGrid) visit(x, y float64, fn func(j int)) {
	if !(x == x) || !(y == y) || g.idx == nil {
		return
	}
	cx := int(math.Floor((x - g.minX) / g.cell))
	cy := int(math.Floor((y - g.minY) / g.cell))
	for yy := cy - 1; yy <= cy+1; yy++ {
		if yy < 0 || yy >= g.rows {
			continue
		}
		for xx := cx - 1; xx <= cx+1; xx++ {
			if xx < 0 || xx >= g.cols {
				continue
			}
			c := yy*g.cols + xx
			for _, j := range g.idx[g.start[c]:g.start[c+1]] {
				fn(int(j))
			}
		}
	}
}

func isFiniteStar(s Star) bool {
	return !math.IsNaN(s.X) && !math.IsInf(s.X, 0) && !math.IsNaN(s.Y) && !math.IsInf(s.Y, 0)
}
