package mosaic

import (
	"math"
	"testing"
)

func TestAlignExtractionFrameBytesByFormat(t *testing.T) {
	const mib = int64(1) << 20
	tests := []struct {
		name        string
		w, h        int
		asdf        bool
		wantWorkers int // on a 16-CPU machine with the 768 MiB budget
	}{
		{"Roman ASDF detector", 4088, 4088, true, 6},
		{"same size FITS chip", 4088, 4088, false, 3},
		{"WFC3 FITS chip", 4096, 2051, false, 5},
		{"small frame uses every CPU", 512, 512, false, 16},
		{"unknown size uses every CPU", 0, 0, true, 16},
		{"huge frame keeps one worker", 30000, 30000, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			per := alignExtractionFrameBytes(tt.w, tt.h, tt.asdf)
			if got := workersForBudget(16, 768*mib, per, 1); got != tt.wantWorkers {
				t.Fatalf("workers = %d (per-frame %d MiB), want %d", got, per/mib, tt.wantWorkers)
			}
		})
	}
	inputs := []Input{makeInput("a_cal.asdf", 4088, 4088, nil, headerWithCRPIX(1, 1))}
	if got := alignExtractionWorkers(inputs); got < 1 || got > 6 {
		t.Fatalf("alignExtractionWorkers = %d for a Roman frame, want 1..6", got)
	}
}

// Sample maps for a row of frames: frame i covers cells [3i, 3i+4), so only
// neighbours overlap.
func chainedSkyMaps(n int) ([]plannedInput, []map[int64]float64) {
	planned := make([]plannedInput, n)
	maps := make([]map[int64]float64, n)
	for i := range planned {
		planned[i].input = makeInput("f.fits", 8, 8, nil, headerWithCRPIX(1, 1))
		maps[i] = map[int64]float64{}
		for cx := 3 * i; cx < 3*i+4; cx++ {
			for cy := 0; cy < 12; cy++ {
				x, y := (float64(cx)+0.5)*skyOverlapCellSize, (float64(cy)+0.5)*skyOverlapCellSize
				maps[i][overlapCellKey(x, y)] = 100 + 5*float64(i) + 0.01*float64(cy)
			}
		}
	}
	return planned, maps
}

func TestSkyOverlapPairsSkipsDisjointMaps(t *testing.T) {
	planned, maps := chainedSkyMaps(6)
	planned[2].input.ReferenceOnly = true
	maps[4] = nil
	pairs := skyOverlapPairs(planned, maps)
	want := [][2]int{{0, 1}}
	if len(pairs) != len(want) {
		t.Fatalf("pairs = %v, want %v", pairs, want)
	}
	for k := range want {
		if pairs[k] != want[k] {
			t.Fatalf("pairs = %v, want %v", pairs, want)
		}
	}
	// Every skipped pair really shares no cell.
	planned, maps = chainedSkyMaps(6)
	listed := map[[2]int]bool{}
	for _, p := range skyOverlapPairs(planned, maps) {
		listed[p] = true
	}
	for i := range maps {
		for j := i + 1; j < len(maps); j++ {
			shared := len(overlapDiffsForEdge(maps[i], maps[j]))
			if shared > 0 && !listed[[2]int{i, j}] {
				t.Fatalf("pair (%d,%d) shares %d cells but was skipped", i, j, shared)
			}
			if listed[[2]int{i, j}] != (j == i+1) {
				t.Fatalf("pair (%d,%d) listed=%v, want only neighbours", i, j, listed[[2]int{i, j}])
			}
		}
	}
}

// The prefiltered, parallel pair loop must give the offsets the full pair loop
// gave: neighbouring frames differ by 5, so offsets step by 5 along the chain.
func TestMatchedSkyOffsetsOnChain(t *testing.T) {
	planned, maps := chainedSkyMaps(7)
	offsets, matched, components := computeMatchedSkyOffsetsWithComponents(planned, maps, SkysubOptions{})
	if len(components) != 1 || len(components[0]) != 7 {
		t.Fatalf("components = %v, want one component of 7 frames", components)
	}
	for i := range offsets {
		if !matched[i] {
			t.Fatalf("frame %d not matched", i)
		}
		if i > 0 {
			if step := offsets[i] - offsets[i-1]; math.Abs(step-5) > 1e-6 {
				t.Fatalf("offset step %d->%d = %v, want 5", i-1, i, step)
			}
		}
	}
	again, _, _ := computeMatchedSkyOffsetsWithComponents(planned, maps, SkysubOptions{})
	for i := range offsets {
		if math.Abs(again[i]-offsets[i]) > 1e-9 {
			t.Fatalf("offset %d differs between runs: %v vs %v", i, offsets[i], again[i])
		}
	}
}
