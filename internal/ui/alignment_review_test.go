package ui

import (
	"strings"
	"testing"

	"gofitsv3/internal/mosaic"
	"gofitsv3/internal/processing"
)

// goodAlignment is a clean direct fit with the given centre shift.
func goodAlignment(sx, sy float64) mosaic.StarAlignmentResult {
	return mosaic.StarAlignmentResult{
		Applied: true, AlignedVia: mosaic.AlignedViaDirect,
		ManualTransform: processing.IdentityTransform(), HasManualTransform: true,
		MatchedStars: 200, FinalSupportPercent: 90, RMS: 0.05,
		CenterShiftX: sx, CenterShiftY: sy, HasCenterShift: true,
	}
}

// goodRun returns n clean results with slightly varying shifts.
func goodRun(n int) []mosaic.StarAlignmentResult {
	out := make([]mosaic.StarAlignmentResult, n)
	for i := range out {
		out[i] = goodAlignment(2+0.1*float64(i%3), -1+0.1*float64(i%2))
	}
	return out
}

func TestClassifyAlignmentResultsCleanRunHasNoReview(t *testing.T) {
	results := goodRun(12)
	// A reference row (applied, nothing fitted) stays out of the statistics.
	results = append(results, mosaic.StarAlignmentResult{Applied: true})
	for i, v := range classifyAlignmentResults(results) {
		if v.Status != alignmentOK {
			t.Fatalf("row %d: status %d reasons %v, want ok", i, v.Status, v.Reasons)
		}
	}
}

func TestClassifyAlignmentResultsTriggers(t *testing.T) {
	rotated := goodAlignment(2, -1)
	rotated.ManualTransform = processing.AffineTransform{A: 0.99985, B: -0.01745, D: 0.01745, E: 0.99985} // 1 deg
	for _, tc := range []struct {
		name   string
		mutate func(*mosaic.StarAlignmentResult)
		status alignmentStatus
		reason string
	}{
		{"failed", func(r *mosaic.StarAlignmentResult) { *r = mosaic.StarAlignmentResult{Error: "no overlap"} }, alignmentFailed, "no overlap"},
		{"warning", func(r *mosaic.StarAlignmentResult) { r.Warnings = "matched stars are spatially clustered" }, alignmentReview, "clustered"},
		{"catalog-depth warnings", func(r *mosaic.StarAlignmentResult) {
			r.Warnings = "low RANSAC inlier fraction; low final support fraction"
		}, alignmentOK, ""},
		{"no final matches", func(r *mosaic.StarAlignmentResult) {
			r.MatchedStars, r.RMS, r.Warnings = 0, 0, "general affine fit may be overfit"
		}, alignmentReview, "only 0 matched stars"},
		{"ignored warning", func(r *mosaic.StarAlignmentResult) { r.Warnings = "affine fit is not materially better than RScale" }, alignmentOK, ""},
		{"few stars", func(r *mosaic.StarAlignmentResult) { r.MatchedStars = 7 }, alignmentReview, "only 7 matched stars"},
		{"low support", func(r *mosaic.StarAlignmentResult) { r.FinalSupportPercent = 30 }, alignmentReview, "30% catalog support"},
		{"support low but like the run", func(r *mosaic.StarAlignmentResult) { r.FinalSupportPercent = 60 }, alignmentOK, ""},
		{"absolute rms", func(r *mosaic.StarAlignmentResult) { r.RMS = 1.4 }, alignmentReview, "RMS 1.40 px"},
		{"relative rms", func(r *mosaic.StarAlignmentResult) { r.RMS = 0.4 }, alignmentReview, "run median"},
		{"rms below floor", func(r *mosaic.StarAlignmentResult) { r.RMS = 0.09 }, alignmentOK, ""},
		{"shift outlier", func(r *mosaic.StarAlignmentResult) { r.CenterShiftX = 25 }, alignmentReview, "unlike the run"},
		{"rotation outlier", func(r *mosaic.StarAlignmentResult) { *r = rotated }, alignmentReview, "rotation"},
		{"chain", func(r *mosaic.StarAlignmentResult) { r.AlignedVia, r.MatchedStars = mosaic.AlignedViaChain, 25 }, alignmentReview, "chain"},
		{"well-supported chain", func(r *mosaic.StarAlignmentResult) { r.AlignedVia = mosaic.AlignedViaChain }, alignmentOK, ""},
		{"exposure chain", func(r *mosaic.StarAlignmentResult) {
			r.AlignedVia, r.GroupMatchedStars, r.GroupRMS = mosaic.AlignedViaGroupChain, 24, 0.05
		}, alignmentReview, "chain"},
		{"raw retry", func(r *mosaic.StarAlignmentResult) { r.ProvisionalRetry = true }, alignmentReview, "raw-catalog retry"},
		{"refined detector", func(r *mosaic.StarAlignmentResult) { r.DetectorRefined, r.DetectorOffsetPx = true, 0.8 }, alignmentReview, "refined on its own"},
		{"disagreeing detector", func(r *mosaic.StarAlignmentResult) { r.DetectorOffsetPx = 0.7 }, alignmentReview, "disagrees with its exposure"},
		{"agreeing detector", func(r *mosaic.StarAlignmentResult) { r.DetectorOffsetPx = 0.2 }, alignmentOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results := goodRun(10)
			tc.mutate(&results[4])
			v := classifyAlignmentResults(results)[4]
			if v.Status != tc.status {
				t.Fatalf("status %d reasons %v, want %d", v.Status, v.Reasons, tc.status)
			}
			if tc.reason != "" && !strings.Contains(strings.Join(v.Reasons, "|"), tc.reason) {
				t.Fatalf("reasons %v, want one containing %q", v.Reasons, tc.reason)
			}
		})
	}
}

func TestClassifyAlignmentResultsSmallRunUsesAbsoluteLimitsOnly(t *testing.T) {
	results := goodRun(3)
	results[1].RMS = 0.6         // 12x the others, but the run is too small to compare
	results[2].CenterShiftX = 40 // likewise
	for i, v := range classifyAlignmentResults(results) {
		if v.Status != alignmentOK {
			t.Fatalf("row %d flagged in a 3-result run: %v", i, v.Reasons)
		}
	}
	results[1].RMS = 1.2
	if v := classifyAlignmentResults(results)[1]; v.Status != alignmentReview {
		t.Fatalf("RMS above 1 px not flagged in a small run: %+v", v)
	}
}

func TestAlignmentResultsModelTabsAndChecks(t *testing.T) {
	results := goodRun(8)
	results[1].RMS = 0.07
	results[2] = mosaic.StarAlignmentResult{Error: "no overlapping aligned image found"}
	results[3].AlignedVia, results[3].MatchedStars = mosaic.AlignedViaChain, 20
	results = append(results, mosaic.StarAlignmentResult{Applied: true}) // reference
	rows := make([]alignmentResultRow, len(results))
	names := make([]string, len(results))
	for i, r := range results {
		rows[i] = alignmentResultRow{stateIdx: i, result: r}
	}
	m := newAlignmentResultsModel(rows, names)
	if len(m.failed) != 1 || m.failed[0] != 2 {
		t.Fatalf("failed = %v, want [2]", m.failed)
	}
	if len(m.review) != 1 || m.review[0] != 3 {
		t.Fatalf("review = %v, want [3]", m.review)
	}
	// The reference row is applied as before (with no change of its own).
	if len(m.ok) != 7 || m.ok[0] != 1 {
		t.Fatalf("ok = %v, want 7 rows with the worst RMS (row 1) first", m.ok)
	}
	if m.checked[2] || m.checked[3] || !m.checked[1] || !m.checked[8] {
		t.Fatalf("checked = %v: failed and review rows start unchecked, succeeded checked", m.checked)
	}
	if m.initialTab() != alignmentFailed {
		t.Fatalf("initial tab %d, want Failed", m.initialTab())
	}
	m.setAll(alignmentReview, true)
	m.setAll(alignmentFailed, true)
	if !m.checked[3] || m.checked[2] {
		t.Fatalf("select all: checked = %v; failed rows must stay unchecked", m.checked)
	}
	m.failed = nil
	if m.initialTab() != alignmentReview {
		t.Fatal("initial tab without failures should be Needs review")
	}
	m.review = nil
	if m.initialTab() != alignmentOK {
		t.Fatal("initial tab of a clean run should be Succeeded")
	}
}

func TestAlignmentBaseFor(t *testing.T) {
	stateIndices := []int{-1, 4, 7}
	for _, tc := range []struct {
		r    mosaic.StarAlignmentResult
		kind alignmentBaseKind
		idx  int
	}{
		{mosaic.StarAlignmentResult{Applied: true, AlignedVia: mosaic.AlignedViaDirect, BaseIndex: 0}, alignmentBaseExternal, -1},
		{mosaic.StarAlignmentResult{Applied: true, AlignedVia: mosaic.AlignedViaChain, BaseIndex: 2}, alignmentBaseInput, 7},
		{mosaic.StarAlignmentResult{Applied: true, AlignedVia: mosaic.AlignedViaGroup, BaseIndex: -1}, alignmentBasePooled, -1},
		{mosaic.StarAlignmentResult{Applied: true}, alignmentBaseUnknown, -1},
		{mosaic.StarAlignmentResult{Error: "x", AlignedVia: mosaic.AlignedViaDirect}, alignmentBaseUnknown, -1},
	} {
		if kind, idx := alignmentBaseFor(tc.r, stateIndices); kind != tc.kind || idx != tc.idx {
			t.Fatalf("%+v: got %d/%d, want %d/%d", tc.r, kind, idx, tc.kind, tc.idx)
		}
	}
}

func TestClassifyAlignmentResultsJudgesGroupedDetectorsByTheirExposure(t *testing.T) {
	results := goodRun(10)
	for i := range results {
		results[i].ExposureGroup, results[i].GroupMatchedStars, results[i].GroupRMS = "e", 120, 0.08
		results[i].MatchedStars, results[i].RMS, results[i].FinalSupportPercent = i%3, 0, float64(i%3)
	}
	for i, v := range classifyAlignmentResults(results) {
		if v.Status != alignmentOK {
			t.Fatalf("row %d: grouped detector with a well-supported exposure fit flagged: %v", i, v.Reasons)
		}
	}
	results[3].GroupMatchedStars = 8
	if v := classifyAlignmentResults(results)[3]; v.Status != alignmentReview || !strings.Contains(strings.Join(v.Reasons, "|"), "only 8 matched stars") {
		t.Fatalf("weak exposure fit not flagged: %+v", v)
	}
}
