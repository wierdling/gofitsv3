package histogram

import (
	"math"
	"testing"

	"gofitsv3/internal/parallel"
)

// referenceCompute is the serial implementation Compute had before.
func referenceCompute(pixels []float32) Stats {
	var s Stats
	var sum float64
	for _, v := range pixels {
		fv := float64(v)
		if math.IsNaN(fv) || math.IsInf(fv, 0) {
			continue
		}
		if s.Count == 0 {
			s.Min, s.Max = fv, fv
		}
		s.Min, s.Max = math.Min(s.Min, fv), math.Max(s.Max, fv)
		sum += fv
		s.Count++
	}
	if s.Count == 0 {
		return s
	}
	s.Mean = sum / float64(s.Count)
	var variance float64
	rangeVal := s.Max - s.Min
	for _, v := range pixels {
		fv := float64(v)
		if math.IsNaN(fv) || math.IsInf(fv, 0) {
			continue
		}
		variance += (fv - s.Mean) * (fv - s.Mean)
		idx := 0
		if rangeVal > 0 {
			idx = int((fv - s.Min) / rangeVal * 255.0)
		}
		s.Hist[min(max(idx, 0), 255)]++
	}
	s.Std = math.Sqrt(variance / float64(s.Count))
	return s
}

func TestComputeMatchesSerialAcrossChunks(t *testing.T) {
	for _, n := range []int{1, 1000, parallel.ChunkSize, 3*parallel.ChunkSize + 911} {
		pixels := make([]float32, n)
		for i := range pixels {
			pixels[i] = float32((i*7919)%10007)*0.37 - 800
		}
		pixels[0] = float32(math.NaN())
		if n > 2 {
			pixels[n/2] = float32(math.Inf(-1))
		}
		got, want := Compute(pixels), referenceCompute(pixels)
		if got.Count != want.Count || got.Min != want.Min || got.Max != want.Max {
			t.Fatalf("n=%d: count/min/max = %d %v %v, want %d %v %v", n, got.Count, got.Min, got.Max, want.Count, want.Min, want.Max)
		}
		if n == 1 {
			continue // only a NaN
		}
		if math.Abs(got.Mean-want.Mean) > 1e-9*math.Abs(want.Mean) || math.Abs(got.Std-want.Std) > 1e-9*want.Std {
			t.Fatalf("n=%d: mean/std = %v %v, want %v %v", n, got.Mean, got.Std, want.Mean, want.Std)
		}
		// Bins depend only on min and max, which are exact, so they match.
		if got.Hist != want.Hist {
			t.Fatalf("n=%d: histogram differs", n)
		}
	}
	if got := Compute([]float32{float32(math.NaN())}); got.Count != 0 {
		t.Fatalf("all-NaN count = %d", got.Count)
	}
}
