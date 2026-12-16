package ui

import (
	"math"
	"path/filepath"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/processing"
)

func TestParseComposeHoleFill(t *testing.T) {
	tests := []struct {
		text   string
		want   int
		wantOK bool
	}{
		{"25", 25, true},
		{" 0 ", 0, true},
		{"500", 500, true},
		{"501", 0, false},
		{"-1", 0, false},
		{"abc", 0, false},
		{"", 0, false},
	}
	for _, tc := range tests {
		got, ok := parseComposeHoleFill(tc.text)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("parseComposeHoleFill(%q) = %d, %v; want %d, %v", tc.text, got, ok, tc.want, tc.wantOK)
		}
	}
}

// The banded large-file fill must give exactly the whole-image result, also
// for holes that straddle a band boundary and for a large uncovered region.
func TestFillRawArtifactHolesMatchesWholeImageFill(t *testing.T) {
	const w, h, maxGroup = 37, 700, 6
	old := composeHoleFillPixels.Load()
	composeHoleFillPixels.Store(maxGroup)
	t.Cleanup(func() { composeHoleFillPixels.Store(old) })

	nan := float32(math.NaN())
	pix := make([]float32, w*h)
	for i := range pix {
		pix[i] = float32((i*7919)%1013) / 10
	}
	set := func(x, y int) { pix[y*w+x] = nan }
	set(3, 0)                    // image top edge
	set(10, 255)                 // straddles the 256-row band boundary
	set(10, 256)                 //
	set(11, 257)                 //
	set(20, 512)                 // next boundary
	set(5, 699)                  // image bottom edge
	for y := 300; y < 304; y++ { // 2x4 = 8 px: above the limit
		set(30, y)
		set(31, y)
	}
	for y := 600; y < 680; y++ { // large uncovered region
		for x := 0; x < 15; x++ {
			set(x, y)
		}
	}

	path := filepath.Join(t.TempDir(), "plane.raw")
	a, err := fitsio.CreateFloat32Artifact(path, w, h)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.WriteRows(0, h, pix); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	want := append([]float32(nil), pix...)
	processing.FillSmallNaNHoles(want, w, h, maxGroup)

	if err := fillRawArtifactHoles(path); err != nil {
		t.Fatal(err)
	}
	r, err := fitsio.OpenFloat32ArtifactReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := make([]float32, w*h)
	if err := r.ReadRows(0, h, got); err != nil {
		t.Fatal(err)
	}
	for i := range want {
		if math.Float32bits(got[i]) != math.Float32bits(want[i]) {
			t.Fatalf("pixel (%d,%d) = %v, want %v", i%w, i/w, got[i], want[i])
		}
	}
	if math.IsNaN(float64(got[256*w+10])) || !math.IsNaN(float64(got[300*w+30])) || !math.IsNaN(float64(got[640*w+5])) {
		t.Fatal("expected small straddling hole filled and large groups kept")
	}
}
