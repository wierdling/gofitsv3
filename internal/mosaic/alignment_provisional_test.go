package mosaic

import (
	"testing"

	"gofitsv3/internal/processing"
)

func TestResolveProvisionalFitsKeepsChainFitOverProvisional(t *testing.T) {
	inputs := []Input{{Path: "ref"}, {Path: "a"}}
	chain := StarAlignmentResult{Applied: true, ManualTransform: processing.IdentityTransform(), MatchedStars: 178}
	falseFit := StarAlignmentResult{Applied: true, ManualTransform: processing.AffineTransform{A: 1, C: -72, E: 1, F: -18}, MatchedStars: 4}
	results := []StarAlignmentResult{{}, chain}
	aligned := []bool{true, true}
	lastErr := []string{"", ""}
	provisional := map[int]StarAlignmentResult{1: falseFit}

	if resolveProvisionalFits(inputs, []int{1}, provisional, aligned, results, lastErr) {
		t.Fatal("reported a newly aligned frame, want none")
	}
	if results[1].MatchedStars != chain.MatchedStars || results[1].ManualTransform != chain.ManualTransform {
		t.Fatalf("result = %+v, want the chain fit kept", results[1])
	}
	if len(provisional) != 0 {
		t.Fatalf("provisional still holds %d fit(s)", len(provisional))
	}
}

func TestResolveProvisionalFitsAcceptsProvisionalWhenChainFailed(t *testing.T) {
	inputs := []Input{{Path: "ref"}, {Path: "a"}, {Path: "b"}}
	fit := StarAlignmentResult{Applied: true, ManualTransform: processing.AffineTransform{A: 1, C: 0.4, E: 1, F: -0.2}, MatchedStars: 5}
	results := make([]StarAlignmentResult, 3)
	aligned := []bool{true, false, false}
	lastErr := []string{"", "raw-catalog retry fit held until chain fallback", "no overlap"}
	provisional := map[int]StarAlignmentResult{1: fit}

	if !resolveProvisionalFits(inputs, []int{1, 2}, provisional, aligned, results, lastErr) {
		t.Fatal("reported no newly aligned frame, want frame 1")
	}
	if !aligned[1] || results[1].ManualTransform != fit.ManualTransform || lastErr[1] != "" {
		t.Fatalf("frame 1 aligned=%v result=%+v err=%q, want the provisional fit accepted", aligned[1], results[1], lastErr[1])
	}
	if aligned[2] || lastErr[2] != "no overlap" {
		t.Fatalf("frame 2 changed: aligned=%v err=%q", aligned[2], lastErr[2])
	}
}
