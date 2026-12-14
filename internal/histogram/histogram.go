package histogram

import (
	"math"

	"gofitsv3/internal/parallel"
)

type Stats struct {
	Min   float64
	Max   float64
	Mean  float64
	Std   float64
	Count int
	Hist  [256]int
}

// Compute returns the statistics and a 256-bin histogram of the finite
// pixels. Large inputs are processed in parallel over fixed-size chunks whose
// partial sums are combined in chunk order, so the result does not depend on
// the number of CPUs.
func Compute(pixels []float32) Stats {
	var s Stats
	if len(pixels) == 0 {
		return s
	}

	type partial struct {
		min, max, sum float64
		count         int
	}
	parts := make([]partial, parallel.NumChunks(len(pixels)))
	parallel.Chunks(len(pixels), func(chunk, start, end int) {
		var p partial
		for _, v := range pixels[start:end] {
			fv := float64(v)
			if math.IsNaN(fv) || math.IsInf(fv, 0) {
				continue
			}
			if p.count == 0 {
				p.min, p.max = fv, fv
			} else {
				if fv < p.min {
					p.min = fv
				}
				if fv > p.max {
					p.max = fv
				}
			}
			p.sum += fv
			p.count++
		}
		parts[chunk] = p
	})

	var sum float64
	for _, p := range parts {
		if p.count == 0 {
			continue
		}
		if s.Count == 0 {
			s.Min, s.Max = p.min, p.max
		} else {
			s.Min = math.Min(s.Min, p.min)
			s.Max = math.Max(s.Max, p.max)
		}
		sum += p.sum
		s.Count += p.count
	}
	if s.Count == 0 {
		return s
	}
	s.Mean = sum / float64(s.Count)

	type binned struct {
		variance float64
		hist     [256]int
	}
	bins := make([]binned, len(parts))
	rangeVal := s.Max - s.Min
	parallel.Chunks(len(pixels), func(chunk, start, end int) {
		b := &bins[chunk]
		for _, v := range pixels[start:end] {
			fv := float64(v)
			if math.IsNaN(fv) || math.IsInf(fv, 0) {
				continue
			}
			diff := fv - s.Mean
			b.variance += diff * diff
			idx := 0
			if rangeVal > 0 {
				norm := (fv - s.Min) / rangeVal
				idx = int(norm * 255.0)
			}
			if idx < 0 {
				idx = 0
			} else if idx > 255 {
				idx = 255
			}
			b.hist[idx]++
		}
	})
	var variance float64
	for i := range bins {
		variance += bins[i].variance
		for j, c := range bins[i].hist {
			s.Hist[j] += c
		}
	}

	s.Std = math.Sqrt(variance / float64(s.Count))
	return s
}

// PercentileClip returns the pixel values at the given low and high percentiles
// (e.g. 0.1 and 99.9) using the histogram bins. Useful for setting display
// black/white points that ignore extreme outliers.
func PercentileClip(s Stats, lowPct, highPct float64) (float64, float64) {
	if s.Count == 0 || s.Max == s.Min {
		return s.Min, s.Max
	}

	if lowPct < 0 {
		lowPct = 0
	}
	if lowPct > 100 {
		lowPct = 100
	}
	if highPct < 0 {
		highPct = 0
	}
	if highPct > 100 {
		highPct = 100
	}
	if highPct < lowPct {
		lowPct, highPct = highPct, lowPct
	}

	lowTarget := int(math.Ceil(float64(s.Count) * lowPct / 100.0))
	highTarget := int(math.Ceil(float64(s.Count) * highPct / 100.0))

	if lowTarget < 1 {
		lowTarget = 1
	}
	if highTarget < 1 {
		highTarget = 1
	}
	if lowTarget > s.Count {
		lowTarget = s.Count
	}
	if highTarget > s.Count {
		highTarget = s.Count
	}

	rangeVal := s.Max - s.Min

	var cumulative int
	low := s.Min
	high := s.Max
	foundLow := false
	foundHigh := false

	for i, count := range s.Hist {
		cumulative += count
		binVal := s.Min + (float64(i)/255.0)*rangeVal

		if !foundLow && cumulative >= lowTarget {
			low = binVal
			foundLow = true
		}

		if !foundHigh && cumulative >= highTarget {
			high = binVal
			foundHigh = true
			break
		}
	}

	return low, high
}
