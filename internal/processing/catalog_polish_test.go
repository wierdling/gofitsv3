package processing

import (
	"math"
	"math/rand"
	"testing"
)

func TestPolishCatalogFitRemovesBiasFromOutliersInsideRANSACThreshold(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	truth := ComposeAffineTransforms(AffineTransform{A: 1, C: 2.5, E: 1, F: -1.25}, RotationAround(500, 400, 0.0004))
	var projected, reference []Star
	for i := 0; i < 200; i++ {
		x, y := rng.Float64()*1000, rng.Float64()*800
		projected = append(projected, Star{X: x, Y: y})
		rx, ry := ApplyAffineTransform(truth, x, y)
		if i%10 == 0 { // blended centroids: biased by 1.2 px, inside RANSAC's 1.5 px
			rx += 1.2
		}
		reference = append(reference, Star{X: rx, Y: ry})
	}
	// Start from a fit that absorbed the outliers' bias.
	start := truth
	start.C += 0.12
	polished, stats, ok := PolishCatalogFit(projected, reference, start, "rscale")
	if !ok {
		t.Fatal("polish refused a well-paired catalog")
	}
	if stats.Used != 180 || stats.RMS > 1e-6 || stats.MaxError > 1e-6 {
		t.Fatalf("polish stats = %+v, want the 180 unbiased pairs with zero residual", stats)
	}
	for _, p := range [][2]float64{{0, 0}, {1000, 0}, {0, 800}, {1000, 800}} {
		gx, gy := ApplyAffineTransform(polished, p[0], p[1])
		wx, wy := ApplyAffineTransform(truth, p[0], p[1])
		if d := math.Hypot(gx-wx, gy-wy); d > 1e-6 {
			t.Fatalf("polished fit off by %.2e px at %v", d, p)
		}
	}
}

func TestPolishCatalogFitRefusesTooFewPairs(t *testing.T) {
	stars := []Star{{X: 1, Y: 1}, {X: 50, Y: 1}, {X: 1, Y: 50}}
	got, stats, ok := PolishCatalogFit(stars, stars, IdentityTransform(), "rscale")
	if ok || stats.Used != 0 || got != IdentityTransform() {
		t.Fatalf("got %+v stats=%+v ok=%t, want the input back with ok=false", got, stats, ok)
	}
}

func TestPairByTransformGridMatchesPairByTransform(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	shift := AffineTransform{A: 1, C: 0.7, E: 1, F: -0.4}
	for _, n := range []int{0, 1, 50, 2000} {
		var target, ref []Star
		for i := 0; i < n; i++ {
			x, y := rng.Float64()*3000-500, rng.Float64()*2000
			target = append(target, Star{X: x, Y: y})
			// Dense, overlapping candidates so "nearest unused" really matters.
			ref = append(ref, Star{X: x + 0.7 + rng.NormFloat64()*0.8, Y: y - 0.4 + rng.NormFloat64()*0.8})
			if i%7 == 0 {
				ref = append(ref, Star{X: x + 0.7 + rng.Float64()*3, Y: y - 0.4})
			}
		}
		ref = append(ref, Star{X: math.NaN(), Y: 1})
		want := pairByTransform(target, ref, shift, 2)
		got := PairByTransformGrid(target, ref, shift, 2)
		if len(got) != len(want) {
			t.Fatalf("n=%d: %d pairs, want %d", n, len(got), len(want))
		}
		for k := range want {
			if got[k] != want[k] {
				t.Fatalf("n=%d pair %d = %+v, want %+v", n, k, got[k], want[k])
			}
		}
	}
	// A sparse catalog over a huge area keeps the grid small.
	sparse := []Star{{X: 0, Y: 0}, {X: 1e7, Y: 1e7}}
	if got := PairByTransformGrid(sparse, sparse, IdentityTransform(), 2); len(got) != 2 {
		t.Fatalf("sparse pairs = %d, want 2", len(got))
	}
}
