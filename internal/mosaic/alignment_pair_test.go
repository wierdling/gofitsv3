package mosaic

import (
	"image"
	"math"
	"testing"

	"gofitsv3/internal/fitsio"
)

// pairTestInput renders a 300 x 300 star field whose stars sit shiftX px
// right of where its WCS (shared with the other frame) puts them.
func pairTestInput(path string, stars [][2]float64, shiftX float64) Input {
	const n = 300
	pix := make([]float32, n*n)
	for _, s := range stars {
		for y := 0; y < n; y++ {
			for x := 0; x < n; x++ {
				dx, dy := float64(x)-(s[0]+shiftX), float64(y)-s[1]
				pix[y*n+x] += float32(1000 * math.Exp(-(dx*dx+dy*dy)/(2*1.5*1.5)))
			}
		}
	}
	hdr := fitsio.Header{Cards: map[string]string{
		"CTYPE1": "'RA---TAN'", "CTYPE2": "'DEC--TAN'",
		"CRPIX1": "150", "CRPIX2": "150", "CRVAL1": "100", "CRVAL2": "22",
		"CD1_1": "-0.0001", "CD1_2": "0", "CD2_1": "0", "CD2_2": "0.0001",
	}}
	return makeInput(path, n, n, pix, hdr)
}

// stampCentroid is the brightness-weighted centroid of a stamp's bright
// pixels.
func stampCentroid(img *image.Gray) (float64, float64) {
	var sx, sy, sw float64
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if v := float64(img.GrayAt(x, y).Y); v > 128 {
				sx += v * float64(x)
				sy += v * float64(y)
				sw += v
			}
		}
	}
	return sx / sw, sy / sw
}

func TestRenderAlignmentPairShowsCorrectedFrameOnBase(t *testing.T) {
	stars := [][2]float64{{60, 60}, {150, 70}, {240, 65}, {70, 150}, {150, 150}, {230, 160}, {65, 235}, {155, 240}, {235, 230}}
	base := pairTestInput("base.fits", stars, 0)
	target := pairTestInput("target.fits", stars, 3) // WCS 3 px off
	ref := base

	measure := func(tp AlignmentPlacement) float64 {
		out, err := RenderAlignmentPair(ref, target, tp, base, PlacementOfInput(base), stars, 1000)
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		if len(out.TargetStamps) != len(stars) || out.Target.Bounds() != out.Base.Bounds() {
			t.Fatalf("%d stamps, bounds %v / %v", len(out.TargetStamps), out.Target.Bounds(), out.Base.Bounds())
		}
		worst := 0.0
		for k := range out.TargetStamps {
			tx, ty := stampCentroid(out.TargetStamps[k])
			bx, by := stampCentroid(out.BaseStamps[k])
			worst = math.Max(worst, math.Hypot(tx-bx, ty-by))
		}
		return worst
	}
	if d := measure(AlignmentPlacement{}); math.Abs(d-3) > 0.3 {
		t.Fatalf("uncorrected stamps differ by %.2f px, want about 3", d)
	}
	if d := measure(AlignmentPlacement{OffsetX: -3}); d > 0.2 {
		t.Fatalf("corrected stamps differ by %.2f px, want about 0", d)
	}
}

func TestRenderAlignmentPairRejectsDisjointFrames(t *testing.T) {
	a := pairTestInput("a.fits", nil, 0)
	b := pairTestInput("b.fits", nil, 0)
	_, err := RenderAlignmentPair(a, b, AlignmentPlacement{OffsetX: 500}, a, PlacementOfInput(a), nil, 500)
	if err == nil {
		t.Fatal("disjoint frames rendered")
	}
}

func TestPickSpreadStarsCoversTheBox(t *testing.T) {
	var stars [][2]float64
	for y := 5.0; y < 300; y += 10 {
		for x := 5.0; x < 300; x += 10 {
			stars = append(stars, [2]float64{x, y})
		}
	}
	got := pickSpreadStars(stars, 0, 0, 300, 300, 9)
	if len(got) != 9 {
		t.Fatalf("%d stars", len(got))
	}
	cells := map[[2]int]bool{}
	for _, s := range got {
		cells[[2]int{int(s[0] / 100), int(s[1] / 100)}] = true
	}
	if len(cells) != 9 {
		t.Fatalf("stars fill %d of 9 cells: %v", len(cells), got)
	}
}

func TestAlignmentOverlapArea(t *testing.T) {
	a := pairTestInput("a.fits", nil, 0)
	b := pairTestInput("b.fits", nil, 0)
	if got := AlignmentOverlapArea(a, a, PlacementOfInput(a), b, AlignmentPlacement{OffsetX: 100}); math.Abs(got-200*300) > 2*300 {
		t.Fatalf("overlap %.0f, want about %d", got, 200*300)
	}
	if got := AlignmentOverlapArea(a, a, PlacementOfInput(a), b, AlignmentPlacement{OffsetX: 400}); got != 0 {
		t.Fatalf("disjoint overlap %.0f", got)
	}
}
