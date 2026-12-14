package mosaic

import (
	"runtime/debug"
	"testing"
)

func TestMemoryLimitForIsFourFifthsOfPhysicalMemory(t *testing.T) {
	if got := memoryLimitFor(0); got != 0 {
		t.Fatalf("memoryLimitFor(0) = %d, want 0", got)
	}
	const ram = 32 << 30
	if got, want := memoryLimitFor(ram), int64(ram/5*4); got != want {
		t.Fatalf("memoryLimitFor(32 GiB) = %d, want %d", got, want)
	}
}

func TestApplyMemoryLimitUsesSystemMemoryAndSkipsUnknown(t *testing.T) {
	origMem := systemMemoryBytes
	origLimit := debug.SetMemoryLimit(-1)
	t.Cleanup(func() {
		systemMemoryBytes = origMem
		debug.SetMemoryLimit(origLimit)
	})
	t.Setenv("GOMEMLIMIT", "")

	systemMemoryBytes = func() uint64 { return 0 }
	if got := ApplyMemoryLimit(); got != 0 {
		t.Fatalf("unknown memory: limit = %d, want 0", got)
	}
	if got := debug.SetMemoryLimit(-1); got != origLimit {
		t.Fatalf("unknown memory changed the runtime limit to %d", got)
	}

	systemMemoryBytes = func() uint64 { return 10 << 30 }
	want := int64(8 << 30)
	if got := ApplyMemoryLimit(); got != want {
		t.Fatalf("limit = %d, want %d", got, want)
	}
	if got := debug.SetMemoryLimit(-1); got != want {
		t.Fatalf("runtime limit = %d, want %d", got, want)
	}

	debug.SetMemoryLimit(origLimit)
	t.Setenv("GOMEMLIMIT", "4GiB")
	if got := ApplyMemoryLimit(); got != 0 {
		t.Fatalf("GOMEMLIMIT set: limit = %d, want 0", got)
	}
}

func TestEstimateBuildMemory(t *testing.T) {
	const w, h, frames = 20000, 10000, 200
	const framePixels = 4088 * 4088
	plane := int64(w) * int64(h) * 4

	tests := []struct {
		name       string
		options    Options
		wantResult int64
		wantCR     bool
	}{
		{"no CR, no weights", Options{}, plane, false},
		{"keep weights", Options{KeepWeights: true}, 2 * plane, false},
		{"CR drizzle", Options{CRMethod: CRMethodDrizzle}, plane, true},
		{"diagnostics", Options{DiagnosticProducts: true}, (2 + 6 + 7) * plane, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			est := EstimateBuildMemory(w, h, frames, framePixels, tt.options)
			if est.Result != tt.wantResult {
				t.Errorf("Result = %d, want %d", est.Result, tt.wantResult)
			}
			if (est.CRPasses > 0) != tt.wantCR {
				t.Errorf("CRPasses = %d, want non-zero: %v", est.CRPasses, tt.wantCR)
			}
			if tt.wantCR && est.CRPasses < plane {
				t.Errorf("CRPasses = %d, want at least the model plane %d", est.CRPasses, plane)
			}
			if est.FinalPass < 2*plane {
				t.Errorf("FinalPass = %d, want at least two planes %d", est.FinalPass, 2*plane)
			}
			if est.Peak < est.FinalPass || est.Peak < est.CRPasses || est.Peak < est.Result {
				t.Errorf("Peak = %d is below a stage: %+v", est.Peak, est)
			}
		})
	}

	one := EstimateBuildMemory(w, h, 1, framePixels, Options{CRMethod: CRMethodDrizzle})
	if one.CRPasses != 0 {
		t.Errorf("single frame CRPasses = %d, want 0", one.CRPasses)
	}
}

func TestBuildKeepsWeightsOnlyWhenAsked(t *testing.T) {
	build := func(options Options) *Result {
		t.Helper()
		options.Scale = 1
		result, err := Build(drizzleGoldenInputs(16), options)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return result
	}
	plain := build(Options{})
	if plain.Weights != nil {
		t.Fatalf("Weights kept without KeepWeights: %d values", len(plain.Weights))
	}
	for _, options := range []Options{{KeepWeights: true}, {DiagnosticProducts: true}} {
		kept := build(options)
		if len(kept.Weights) != kept.Width*kept.Height {
			t.Fatalf("options %+v: %d weights, want %d", options, len(kept.Weights), kept.Width*kept.Height)
		}
		if len(kept.Pixels) != len(plain.Pixels) {
			t.Fatalf("pixel count differs: %d vs %d", len(kept.Pixels), len(plain.Pixels))
		}
	}
	withWeights := build(Options{KeepWeights: true})
	for i, v := range plain.Pixels {
		w := withWeights.Pixels[i]
		if v != w && !(v != v && w != w) {
			t.Fatalf("pixel %d = %v with weights dropped, %v with weights kept", i, v, w)
		}
	}
}
