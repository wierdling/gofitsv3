package processing

import (
	"math"
	"math/rand"
	"testing"
)

// ransacBenchPairs returns n matched pairs under a known affine, with the
// given fraction of gross outliers and 0.1 px centroid noise.
func ransacBenchPairs(n int, outliers float64) []MatchedPair {
	rng := rand.New(rand.NewSource(5))
	truth := AffineTransform{A: 1.0002, B: -0.0005, C: 3.2, D: 0.0005, E: 1.0002, F: -1.7}
	pairs := make([]MatchedPair, n)
	for i := range pairs {
		x, y := rng.Float64()*4000, rng.Float64()*4000
		tx, ty := ApplyAffineTransform(truth, x, y)
		if rng.Float64() < outliers {
			tx, ty = rng.Float64()*4000, rng.Float64()*4000
		} else {
			tx += rng.NormFloat64() * 0.1
			ty += rng.NormFloat64() * 0.1
		}
		pairs[i] = MatchedPair{RefX: x, RefY: y, TargetX: tx, TargetY: ty}
	}
	return pairs
}

func BenchmarkSolveTransformationRANSAC(b *testing.B) {
	for _, tc := range []struct {
		name     string
		n        int
		outliers float64
	}{{"500_10pct", 500, 0.1}, {"2000_10pct", 2000, 0.1}, {"2000_50pct", 2000, 0.5}} {
		pairs := ransacBenchPairs(tc.n, tc.outliers)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, _, err := SolveTransformationRANSACWithInliers(pairs, 2000, 1.5); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSolveRScaleTransformationRANSAC(b *testing.B) {
	pairs := ransacBenchPairs(2000, 0.5)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := SolveRScaleTransformationRANSACWithInliers(pairs, 300, 1.5); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRANSACRecoversTransformAcrossOutlierFractions(t *testing.T) {
	truth := AffineTransform{A: 1.0002, B: -0.0005, C: 3.2, D: 0.0005, E: 1.0002, F: -1.7}
	for _, tc := range []struct {
		n        int
		outliers float64
	}{{8, 0}, {40, 0.3}, {500, 0.1}, {2000, 0.5}, {600, 0.8}} {
		pairs := ransacBenchPairs(tc.n, tc.outliers)
		for name, solve := range map[string]func() (AffineTransform, []MatchedPair, error){
			"general": func() (AffineTransform, []MatchedPair, error) {
				return SolveTransformationRANSACWithInliers(pairs, 2000, 1.5)
			},
			"rscale": func() (AffineTransform, []MatchedPair, error) {
				return SolveRScaleTransformationRANSACWithInliers(pairs, 300, 1.5)
			},
		} {
			if name == "rscale" && tc.outliers > 0.5 {
				continue // 300 rscale samples are not meant for 80% outliers
			}
			got, inliers, err := solve()
			if err != nil {
				t.Fatalf("n=%d outliers=%.1f %s: %v", tc.n, tc.outliers, name, err)
			}
			want := int(float64(tc.n) * (1 - tc.outliers))
			if len(inliers) < want*9/10 {
				t.Fatalf("n=%d outliers=%.1f %s: %d inliers, want about %d", tc.n, tc.outliers, name, len(inliers), want)
			}
			for _, p := range [][2]float64{{0, 0}, {4000, 0}, {0, 4000}, {4000, 4000}} {
				gx, gy := ApplyAffineTransform(got, p[0], p[1])
				wx, wy := ApplyAffineTransform(truth, p[0], p[1])
				// 0.1 px noise over a 4000 px lever arm: the corner error of
				// the least-squares fit shrinks with the square root of the
				// inlier count.
				tol := math.Max(0.1, 1.5/math.Sqrt(float64(len(inliers))))
				if d := math.Hypot(gx-wx, gy-wy); d > tol {
					t.Fatalf("n=%d outliers=%.1f %s: off by %.3f px at %v", tc.n, tc.outliers, name, d, p)
				}
			}
		}
	}
}

func TestRANSACIsDeterministicOnLargeCatalog(t *testing.T) {
	pairs := ransacBenchPairs(800, 0.4)
	first, _, err := SolveTransformationRANSACWithInliers(pairs, 2000, 1.5)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if again, _, _ := SolveTransformationRANSACWithInliers(pairs, 2000, 1.5); again != first {
			t.Fatalf("run %d = %+v, want %+v", i, again, first)
		}
	}
}

func TestSolveAffineThreePointsMatchesLeastSquares(t *testing.T) {
	p := []MatchedPair{{RefX: 10, RefY: 20, TargetX: 13.1, TargetY: 18.4}, {RefX: 900, RefY: 35, TargetX: 903.5, TargetY: 33.2}, {RefX: 400, RefY: 700, TargetX: 402.6, TargetY: 699.9}}
	got, ok := solveAffineThreePoints(p[0], p[1], p[2])
	want, err := solveLeastSquares(p)
	if !ok || err != nil {
		t.Fatalf("ok=%t err=%v", ok, err)
	}
	for _, d := range []float64{got.A - want.A, got.B - want.B, got.C - want.C, got.D - want.D, got.E - want.E, got.F - want.F} {
		if math.Abs(d) > 1e-9 {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	collinear := []MatchedPair{{RefX: 0, RefY: 0}, {RefX: 10, RefY: 10}, {RefX: 20, RefY: 20}}
	if _, ok := solveAffineThreePoints(collinear[0], collinear[1], collinear[2]); ok {
		t.Fatal("collinear sample accepted")
	}
}
