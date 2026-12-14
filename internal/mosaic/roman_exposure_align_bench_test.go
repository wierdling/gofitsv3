package mosaic

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"testing"
	"time"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/processing"
)

// romanBenchScene builds a real-scale Roman alignment state without pixels:
// exposures x 18 detectors of 4088 px in a 6x3 focal plane, each with its
// own small pointing error, and per-detector catalogs (consensus capped at
// 500, raw at 2000 stars) in detector pixels.
type romanBenchScene struct {
	inputs        []Input
	catalogs, raw [][]processing.Star
	groups        []romanExposureGroup
}

func newRomanBenchScene(exposures int) romanBenchScene {
	const det = 4088
	const pitch = 4400.0
	rng := rand.New(rand.NewSource(11))
	// Sky density giving ~2000 stars per detector.
	minX, minY, maxX, maxY := -2000.0, -2000.0, 6*pitch+2000, 3*pitch+2000
	n := int((maxX - minX) * (maxY - minY) * 2000 / (det * det))
	sky := make([]processing.Star, n)
	for i := range sky {
		sky[i] = processing.Star{X: minX + rng.Float64()*(maxX-minX), Y: minY + rng.Float64()*(maxY-minY), Flux: 100 + rng.Float64()*5000}
	}
	var sc romanBenchScene
	for e := 0; e < exposures; e++ {
		dx, dy := float64(e%4)*900-1300, float64(e/4)*700-700
		if e == 0 {
			dx, dy = 0, 0
		}
		errX, errY := 0.0, 0.0
		if e > 0 {
			errX, errY = rng.Float64()*6-3, rng.Float64()*6-3
		}
		for d := 1; d <= romanWFIDetectorCount; d++ {
			ox := float64((d-1)%6)*pitch + dx
			oy := float64((d-1)/6)*pitch + dy
			h := fitsio.Header{Cards: map[string]string{
				"CRPIX1": strconv.FormatFloat(1-ox, 'f', -1, 64), "CRPIX2": strconv.FormatFloat(1-oy, 'f', -1, 64),
				"CRVAL1": "100", "CRVAL2": "22",
				"CD1_1": "0.00003", "CD1_2": "0", "CD2_1": "0", "CD2_2": "0.00003",
				"CTYPE1": "'RA---TAN'", "CTYPE2": "'DEC--TAN'",
				"DETECTOR": fmt.Sprintf("'WFI%02d'", d),
			}}
			in := makeInput(fmt.Sprintf("r%019d_0001_wfi%02d_f062_cal.asdf", e, d), det, det, nil, h)
			in.PrimaryHeader = fitsio.Header{Cards: map[string]string{"FILTER": "'F062'", "INSTRUME": "'WFI'"}}
			var cat []processing.Star
			for _, s := range sky {
				qx, qy := s.X+errX-ox, s.Y+errY-oy
				if qx >= 0 && qy >= 0 && qx < det && qy < det {
					cat = append(cat, processing.Star{X: qx, Y: qy, Flux: s.Flux})
				}
			}
			sortStarsByFlux(cat)
			raw := cat
			if len(raw) > 2000 {
				raw = raw[:2000]
			}
			cons := raw
			if len(cons) > 500 {
				cons = processing.SelectSpatiallyDistributedStars(raw, det, det, 500)
			}
			sc.inputs = append(sc.inputs, in)
			sc.raw = append(sc.raw, raw)
			sc.catalogs = append(sc.catalogs, cons)
		}
	}
	sc.groups, _ = romanExposureGroups(sc.inputs)
	return sc
}

func sortStarsByFlux(stars []processing.Star) {
	for i := 1; i < len(stars); i++ {
		for j := i; j > 0 && stars[j].Flux > stars[j-1].Flux; j-- {
			stars[j], stars[j-1] = stars[j-1], stars[j]
		}
	}
}

// aligner wires a romanGroupAligner the way alignInputsByStars does.
func (sc romanBenchScene) aligner() *romanGroupAligner {
	inputs := sc.inputs
	a := newRomanGroupAligner(inputs, sc.groups, 1)
	a.catalogs, a.candidateCatalogs = sc.catalogs, sc.raw
	a.results = make([]StarAlignmentResult, len(inputs))
	a.aligned = make([]bool, len(inputs))
	a.lastErr = make([]string, len(inputs))
	a.fitgeom, a.radiusPx = "rscale", 1.5/0.108
	a.skip = func(int) bool { return false }
	mappers := map[int]*processing.WCSMapper{}
	a.project = func(idx int, source []processing.Star, corrected bool) ([]processing.Star, bool) {
		m, ok := mappers[idx]
		if !ok {
			var err error
			if m, err = newInputMapper(inputs[idx], inputs[0]); err != nil {
				return nil, false
			}
			mappers[idx] = m
		}
		out := make([]processing.Star, len(source))
		for k, s := range source {
			x, y := m.MapPixel(s.X, s.Y)
			if corrected && a.results[idx].HasManualTransform {
				x, y = processing.ApplyAffineTransform(a.results[idx].ManualTransform, x, y)
			}
			out[k] = processing.Star{X: x, Y: y, Flux: s.Flux}
		}
		return out, true
	}
	return a
}

// TestRomanGroupPassTimings reports the time of each exposure-group pass at
// real scale (go test -run RomanGroupPassTimings -v). Skipped with -short.
func TestRomanGroupPassTimings(t *testing.T) {
	if testing.Short() {
		t.Skip("timing report")
	}
	sc := newRomanBenchScene(10)
	a := sc.aligner()
	a.markFixedGroups()
	start := time.Now()
	if err := a.directPass(AlignProgress{}); err != nil {
		t.Fatal(err)
	}
	t.Logf("directPass   %v", time.Since(start))
	start = time.Now()
	if err := a.chainPass(AlignProgress{}); err != nil {
		t.Fatal(err)
	}
	t.Logf("chainPass    %v", time.Since(start))
	start = time.Now()
	if err := a.checkDetectors(AlignProgress{}); err != nil {
		t.Fatal(err)
	}
	t.Logf("checkDetect  %v", time.Since(start))
	start = time.Now()
	n := a.benchDiagnostics()
	t.Logf("diagnostics  %v (%d inputs)", time.Since(start), n)
	aligned := 0
	for _, ok := range a.aligned {
		if ok {
			aligned++
		}
	}
	if aligned != len(sc.inputs) {
		t.Fatalf("aligned %d of %d", aligned, len(sc.inputs))
	}
	_ = math.Pi
}

// benchDiagnostics repeats the final per-input diagnostics of
// alignInputsByStars for grouped inputs.
func (a *romanGroupAligner) benchDiagnostics() int {
	n := 0
	for i := 1; i < len(a.inputs); i++ {
		gi := a.groupIndex[i]
		if gi < 0 || a.state[gi] == romanGroupFixed {
			continue
		}
		corrected, _ := a.project(i, a.catalogs[i], true)
		ref, _ := a.diagnosticsReference(i, corrected)
		processing.RecomputeAlignmentDiagnostics(corrected, ref, processing.IdentityTransform())
		n++
	}
	return n
}
