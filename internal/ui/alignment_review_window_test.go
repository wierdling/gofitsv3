package ui

import (
	"sync/atomic"
	"testing"

	"fyne.io/fyne/v2/test"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/mosaic"
)

func reviewTestInput(path string, crpix1 string) mosaic.Input {
	return mosaic.Input{
		Path: path,
		HDU: fitsio.HDU{
			Header: fitsio.Header{Cards: map[string]string{
				"CTYPE1": "'RA---TAN'", "CTYPE2": "'DEC--TAN'",
				"CRPIX1": crpix1, "CRPIX2": "100", "CRVAL1": "100", "CRVAL2": "22",
				"CD1_1": "-0.0001", "CD1_2": "0", "CD2_1": "0", "CD2_2": "0.0001",
			}},
			Data: fitsio.ImageData{Width: 200, Height: 200},
		},
	}
}

func TestReviewBasePicksOverlappingReferenceForPooledFits(t *testing.T) {
	ref := reviewTestInput("ref.fits", "100")
	far := reviewTestInput("far.fits", "-2000") // a reference-unit detector far away
	near := reviewTestInput("near.fits", "50")  // overlaps the target
	target := reviewTestInput("target.fits", "80")
	snapshot := alignmentInputSnapshot{inputs: []mosaic.Input{ref, far, near, target}}
	rows := []alignmentResultRow{
		{stateIdx: 0, result: mosaic.StarAlignmentResult{Applied: true}, target: ref},
		{stateIdx: 1, result: mosaic.StarAlignmentResult{Applied: true}, target: far},
		{stateIdx: 2, result: mosaic.StarAlignmentResult{Applied: true}, target: near},
		{stateIdx: 3, result: mosaic.StarAlignmentResult{Applied: true, AlignedVia: mosaic.AlignedViaGroup, OffsetX: 0}, target: target, base: alignmentBasePooled},
	}
	u := &alignmentResultsUI{model: newAlignmentResultsModel(rows, []string{"ref", "far", "near", "target"}), snapshot: snapshot}
	u.ref, u.hasRef = alignmentReference(rows, snapshot)
	if !u.hasRef || u.ref.Path != "ref.fits" {
		t.Fatalf("reference %q", u.ref.Path)
	}
	base, err := u.reviewBase(3)
	if err != nil {
		t.Fatal(err)
	}
	// ref covers 200 x 200 of the target; near covers less.
	if base.input.Path != "ref.fits" {
		t.Fatalf("base %q, want ref.fits", base.input.Path)
	}

	// A chain fit is compared with the frame it was fitted to, at that
	// frame's new placement.
	rows[3].base, rows[3].baseStateIdx = alignmentBaseInput, 2
	rows[2].result = mosaic.StarAlignmentResult{Applied: true, AlignedVia: mosaic.AlignedViaDirect, OffsetX: 4}
	u.model = newAlignmentResultsModel(rows, []string{"ref", "far", "near", "target"})
	base, err = u.reviewBase(3)
	if err != nil || base.input.Path != "near.fits" || base.placement.OffsetX != 4 {
		t.Fatalf("base %q offset %.0f err %v, want near.fits at its new offset 4", base.input.Path, base.placement.OffsetX, err)
	}
}

func TestAlignmentReviewCacheRendersOnce(t *testing.T) {
	test.NewTempApp(t)
	var calls atomic.Int32
	release := make(chan struct{})
	c := &alignmentReviewCache{frames: map[int]alignmentReviewFrame{}, wait: map[int]chan struct{}{}, render: func(int) alignmentReviewFrame {
		calls.Add(1)
		<-release
		return alignmentReviewFrame{baseName: "b"}
	}}
	c.get(1, nil)
	c.get(1, nil)
	close(release)
	got := make(chan string, 1)
	c.get(1, func(f alignmentReviewFrame) { got <- f.baseName })
	if name := <-got; name != "b" {
		t.Fatalf("frame %q", name)
	}
	c.get(1, func(alignmentReviewFrame) {})
	if n := calls.Load(); n != 1 {
		t.Fatalf("rendered %d times, want 1", n)
	}
}
