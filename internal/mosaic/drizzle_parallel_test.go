package mosaic

import (
	"fmt"
	"math"
	"sync/atomic"
	"testing"

	"gofitsv3/internal/processing"
)

func relDiffFloat32(a, b []float32, rel float32) (int, bool) {
	if len(a) != len(b) {
		return -1, false
	}
	for i := range a {
		an, bn := math.IsNaN(float64(a[i])), math.IsNaN(float64(b[i]))
		if an || bn {
			if an != bn {
				return i, false
			}
			continue
		}
		// The absolute term covers Lanczos sums, where signed weights of order
		// 100 cancel to values near zero.
		if abs32(a[i]-b[i]) > rel*(abs32(a[i])+abs32(b[i]))+1e-3 {
			return i, false
		}
	}
	return -1, true
}

// The banded parallel drizzle changes only the order in which contributions to
// an output pixel are summed, so it must match the serial row loop within
// float32 rounding (relative 1e-5 plus 1e-3 absolute on values of order 100)
// and be bit-identical from run to run.
func TestDrizzlePlannedInputParallelMatchesSerial(t *testing.T) {
	const srcW, srcH, width, height = 300, 520, 700, 700
	p, pixels := affinePlanned("big.fits", srcW, srcH, rotatedShift(27, 250.3, 40.7))
	mask := NewBitMask(srcW * srcH)
	for i := 0; i < srcW*srcH; i += 37 {
		mask.Set(i)
	}
	kernels := []DrizzleKernel{KernelPoint, KernelTurbo, KernelSquare, KernelGaussian, KernelTophat, KernelLanczos2, KernelLanczos3}
	for _, kernel := range kernels {
		t.Run(fmt.Sprintf("kernel%d", kernel), func(t *testing.T) {
			const scale, drop = 1.0, 0.8
			if _, ok := drizzleParallelBandRows(&p, 2, srcH-2, scale, drop); !ok {
				t.Fatal("rotated frame was not accepted for parallel drizzle")
			}
			serialS, serialW := make([]float32, width*height), make([]float32, width*height)
			drizzlePlannedInputRows(&p, serialS, serialW, width, height, 0, 0, scale, drop, kernel, WeightUniform, mask, pixels, 3, 2, 2, srcH-2, nil)

			var first []float32
			for run := 0; run < 3; run++ {
				s, w := make([]float32, width*height), make([]float32, width*height)
				drizzlePlannedInput(p, s, w, width, height, 0, 0, scale, drop, kernel, WeightUniform, mask, pixels, 3, 2, nil)
				if idx, ok := relDiffFloat32(serialS, s, 1e-5); !ok {
					t.Fatalf("sums differ at %d: serial=%v parallel=%v", idx, sampleAt(serialS, idx), sampleAt(s, idx))
				}
				if idx, ok := relDiffFloat32(serialW, w, 1e-5); !ok {
					t.Fatalf("weights differ at %d: serial=%v parallel=%v", idx, sampleAt(serialW, idx), sampleAt(w, idx))
				}
				if first == nil {
					first = s
				} else if idx, ok := equalFloat32(first, s, 0); !ok {
					t.Fatalf("run %d is not bit-identical to run 0 at %d", run, idx)
				}
			}
			covered := 0
			for _, v := range serialW {
				if v > 0 {
					covered++
				}
			}
			if covered < srcW*srcH/3 {
				t.Fatalf("only %d covered output pixels", covered)
			}
		})
	}
}

func TestDrizzleParallelBandRowsFallbacks(t *testing.T) {
	tests := []struct {
		name   string
		w, h   int
		t      processing.AffineTransform
		scale  float64
		drop   float64
		wantOK bool
		rows   int
	}{
		{"plain frame", 400, 400, rotatedShift(10, 5, 5), 1, 1, true, drizzleBandRows},
		{"small frame stays serial", 400, 4*drizzleBandRows - 1, rotatedShift(0, 0, 0), 1, 1, false, 0},
		{"strong shear stays serial", 400, 400, processing.AffineTransform{A: 1, B: 3, D: 0, E: 1}, 1, 1, false, 0},
		{"anisotropic scale stays serial", 400, 400, processing.AffineTransform{A: 1, E: 0.3}, 1, 1, false, 0},
		{"degenerate mapping stays serial", 400, 400, processing.AffineTransform{}, 1, 1, false, 0},
		{"NaN mapping stays serial", 400, 400, processing.AffineTransform{A: math.NaN(), E: 1}, 1, 1, false, 0},
		// Output shrunk 4x: a band must be taller to keep the same output gap.
		{"downscaled output uses taller bands", 400, 1200, rotatedShift(0, 0, 0), 0.25, 1, true, 112},
		{"downscaled frame too short for tall bands", 400, 400, rotatedShift(0, 0, 0), 0.25, 1, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := affinePlanned("f.fits", tt.w, tt.h, tt.t)
			rows, ok := drizzleParallelBandRows(&p, 0, tt.h, tt.scale, tt.drop)
			if ok != tt.wantOK || rows != tt.rows {
				t.Fatalf("drizzleParallelBandRows = %d, %v; want %d, %v", rows, ok, tt.rows, tt.wantOK)
			}
		})
	}
}

// With diagnostics the serial loop must be used so provenance planes are
// written without races; the science result is the serial one exactly.
func TestDrizzlePlannedInputWithDiagnosticsIsSerial(t *testing.T) {
	const srcW, srcH, width, height = 280, 300, 400, 400
	p, pixels := affinePlanned("diag.fits", srcW, srcH, rotatedShift(8, 60, 20))
	serialS, serialW := make([]float32, width*height), make([]float32, width*height)
	drizzlePlannedInputRows(&p, serialS, serialW, width, height, 0, 0, 1, 1, KernelSquare, WeightUniform, nil, pixels, 0, 0, 0, srcH, nil)
	diag := &drizzleDiagnostics{ncontrib: make([]int32, width*height), context: make([]uint32, width*height), inputBit: 1}
	s, w := make([]float32, width*height), make([]float32, width*height)
	drizzlePlannedInput(p, s, w, width, height, 0, 0, 1, 1, KernelSquare, WeightUniform, nil, pixels, 0, 0, diag)
	if idx, ok := equalFloat32(serialS, s, 0); !ok {
		t.Fatalf("diagnostic run differs from serial at %d", idx)
	}
	if idx, ok := equalFloat32(serialW, w, 0); !ok {
		t.Fatalf("diagnostic weights differ from serial at %d", idx)
	}
}

// Cancelling partway through a frame stops every band promptly.
func TestDrizzlePlannedInputParallelCancels(t *testing.T) {
	const srcW, srcH, width, height = 300, 2000, 400, 2100
	p, pixels := affinePlanned("cancel.fits", srcW, srcH, rotatedShift(0, 10, 10))
	var polls int32
	p.cancel = func() bool { return atomic.AddInt32(&polls, 1) > 3 }
	s, w := make([]float32, width*height), make([]float32, width*height)
	drizzlePlannedInput(p, s, w, width, height, 0, 0, 1, 1, KernelTurbo, WeightUniform, nil, pixels, 0, 0, nil)
	covered := 0
	for _, v := range w {
		if v > 0 {
			covered++
		}
	}
	if covered == 0 || covered > srcW*srcH/2 {
		t.Fatalf("cancelled drizzle covered %d output pixels, want a partial frame", covered)
	}
}
