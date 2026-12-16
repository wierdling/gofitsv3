package processing

import (
	"math"
	"testing"
)

func nanImage(width, height int, value float32, holes ...int) []float32 {
	pix := make([]float32, width*height)
	for i := range pix {
		pix[i] = value
	}
	for _, i := range holes {
		pix[i] = float32(math.NaN())
	}
	return pix
}

func TestFillSmallNaNHolesFillsIsolatedPixelWithNeighbourMean(t *testing.T) {
	pix := nanImage(3, 3, 0, 4)
	for i, v := range []float32{1, 2, 3, 4, 0, 6, 7, 8, 9} {
		if i != 4 {
			pix[i] = v
		}
	}
	if got := FillSmallNaNHoles(pix, 3, 3, 1); got != 1 {
		t.Fatalf("filled = %d, want 1", got)
	}
	if pix[4] != 5 {
		t.Fatalf("pix[4] = %v, want mean 5", pix[4])
	}
}

func TestFillSmallNaNHolesFillsClusterFromRimInwards(t *testing.T) {
	// 3x3 hole in a 5x5 image of 10s: the centre has no finite neighbour on
	// the first pass and must be filled from the filled rim.
	var holes []int
	for y := 1; y <= 3; y++ {
		for x := 1; x <= 3; x++ {
			holes = append(holes, y*5+x)
		}
	}
	pix := nanImage(5, 5, 10, holes...)
	if got := FillSmallNaNHoles(pix, 5, 5, 9); got != 9 {
		t.Fatalf("filled = %d, want 9", got)
	}
	for _, i := range holes {
		if pix[i] != 10 {
			t.Fatalf("pix[%d] = %v, want 10", i, pix[i])
		}
	}
}

func TestFillSmallNaNHolesLeavesGroupsLargerThanLimit(t *testing.T) {
	pix := nanImage(5, 1, 1, 1, 2, 3)
	if got := FillSmallNaNHoles(pix, 5, 1, 2); got != 0 {
		t.Fatalf("filled = %d, want 0", got)
	}
	for _, i := range []int{1, 2, 3} {
		if !math.IsNaN(float64(pix[i])) {
			t.Fatalf("pix[%d] = %v, want NaN kept", i, pix[i])
		}
	}
}

func TestFillSmallNaNHolesDisabledAtZero(t *testing.T) {
	pix := nanImage(3, 3, 1, 4)
	if got := FillSmallNaNHoles(pix, 3, 3, 0); got != 0 || !math.IsNaN(float64(pix[4])) {
		t.Fatalf("filled = %d, pix[4] = %v; want no fill", got, pix[4])
	}
}

func TestFillSmallNaNHolesTreatsInfAsHole(t *testing.T) {
	pix := nanImage(3, 3, 2)
	pix[4] = float32(math.Inf(1))
	FillSmallNaNHoles(pix, 3, 3, 1)
	if pix[4] != 2 {
		t.Fatalf("pix[4] = %v, want 2", pix[4])
	}
}

func TestFillSmallNaNHolesBandSkipsGroupsTouchingOpenEdge(t *testing.T) {
	tests := []struct {
		name                string
		hole                int
		openTop, openBottom bool
		wantFilled          int
	}{
		{"top row, open top", 1, true, false, 0},
		{"top row, image edge", 1, false, false, 1},
		{"bottom row, open bottom", 7, false, true, 0},
		{"middle row, both open", 4, true, true, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pix := nanImage(3, 3, 1, tc.hole)
			if got := FillSmallNaNHolesBand(pix, 3, 3, 4, tc.openTop, tc.openBottom); got != tc.wantFilled {
				t.Fatalf("filled = %d, want %d", got, tc.wantFilled)
			}
		})
	}
}
