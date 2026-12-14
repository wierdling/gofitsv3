package mosaic

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/processing"
)

// romanGroupInput returns a pixel-less Roman WFI input named like a Level-2
// file of the given exposure root and detector.
func romanGroupInput(root string, detector int, filter string) Input {
	h := headerWithCRPIX(50, 50)
	h.Cards["DETECTOR"] = fmt.Sprintf("'WFI%02d'", detector)
	in := makeInput(fmt.Sprintf("%s_wfi%02d_%s_cal.asdf", root, detector, filter), 100, 100, nil, h)
	in.PrimaryHeader = fitsio.Header{Cards: map[string]string{"FILTER": "'" + filter + "'", "INSTRUME": "'WFI'", "EXPTIME": "100"}}
	return in
}

func TestRomanExposureGroupsReportsMissingAndExcluded(t *testing.T) {
	const a, b = "r0108303005001002004_0001", "r0108303005001002004_0002"
	var inputs []Input
	for d := 1; d <= 18; d++ {
		inputs = append(inputs, romanGroupInput(a, d, "F062"))
	}
	for d := 18; d >= 1; d-- { // out of order on purpose
		if d == 5 || d == 18 {
			continue
		}
		in := romanGroupInput(b, d, "F062")
		in.Excluded = d == 9
		inputs = append(inputs, in)
	}

	groups, ok := romanExposureGroups(inputs)
	if !ok || len(groups) != 2 {
		t.Fatalf("groups = %d ok=%t, want 2 groups", len(groups), ok)
	}
	if groups[0].exposure != a || len(groups[0].members) != 18 || len(groups[0].missing) != 0 {
		t.Fatalf("group 0 = %+v, want complete exposure %s", groups[0], a)
	}
	g := groups[1]
	if g.exposure != b || g.filter != "F062" {
		t.Fatalf("group 1 exposure/filter = %s/%s", g.exposure, g.filter)
	}
	if !reflect.DeepEqual(g.missing, []int{5, 18}) || !reflect.DeepEqual(g.excluded, []int{9}) {
		t.Fatalf("missing=%v excluded=%v, want [5 18] and [9]", g.missing, g.excluded)
	}
	for k := 1; k < len(g.detectors); k++ {
		if g.detectors[k] <= g.detectors[k-1] {
			t.Fatalf("detectors not sorted: %v", g.detectors)
		}
		if got := inputs[g.members[k]].Path; got != fmt.Sprintf("%s_wfi%02d_F062_cal.asdf", b, g.detectors[k]) {
			t.Fatalf("member %d path %s does not match detector %d", k, got, g.detectors[k])
		}
	}

	unreadable := func(idx int) bool { return idx == g.members[0] } // WFI01 of exposure b
	cov := []RomanExposureCoverage{groups[0].coverage(nil), g.coverage(unreadable)}
	if !cov[0].Complete() || cov[1].Complete() || cov[1].Present != 16 {
		t.Fatalf("coverage = %+v", cov)
	}
	lines := FormatRomanExposureCoverage(cov)
	want := []string{b + " F062: missing WFI05, WFI18; unreadable WFI01; excluded WFI09"}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("coverage lines = %q, want %q", lines, want)
	}
}

func TestRomanExposureGroupsRejectsNonRomanInputs(t *testing.T) {
	inputs := []Input{
		romanGroupInput("r0108303005001002004_0001", 1, "F062"),
		makeInput("hst_flc.fits", 100, 100, nil, headerWithCRPIX(50, 50)),
	}
	if _, ok := romanExposureGroups(inputs); ok {
		t.Fatal("a mixed Roman/HST list must not group")
	}
}

func TestRomanExposureGroupsSkipsExternalReference(t *testing.T) {
	ref := makeInput("f146_drizzle.fits", 100, 100, nil, headerWithCRPIX(50, 50))
	ref.ReferenceOnly = true
	inputs := []Input{ref, romanGroupInput("r0108303005001002004_0001", 3, "F062")}
	groups, ok := romanExposureGroups(inputs)
	if !ok || len(groups) != 1 || !reflect.DeepEqual(groups[0].members, []int{1}) {
		t.Fatalf("groups = %+v ok=%t, want one group holding input 1", groups, ok)
	}
}

func TestRomanExposureGroupsSplitsFiltersOfOneRoot(t *testing.T) {
	inputs := []Input{
		romanGroupInput("r0108303005001002004_0001", 1, "F062"),
		romanGroupInput("r0108303005001002004_0001", 1, "F146"),
	}
	groups, ok := romanExposureGroups(inputs)
	if !ok || len(groups) != 2 {
		t.Fatalf("groups = %d ok=%t, want one group per filter", len(groups), ok)
	}
}

// romanSynthExposure describes one synthetic Roman exposure: the nominal
// pointing (canvas shift of every detector) and the true pointing error the
// WCS does not know about, a rotation about (450, 300) followed by a shift.
type romanSynthExposure struct {
	root          string
	dx, dy        float64
	angleDeg      float64
	errDX, errDY  float64
	detectorError map[int][2]float64 // extra per-detector WCS error
}

// errorMap returns E: true canvas position -> position the WCS projects it to.
func (e romanSynthExposure) errorMap() processing.AffineTransform {
	rot := processing.RotationAround(450, 300, e.angleDeg*math.Pi/180)
	return processing.ComposeAffineTransforms(processing.AffineTransform{A: 1, C: e.errDX, E: 1, F: e.errDY}, rot)
}

const (
	romanSynthSize  = 256
	romanSynthGap   = 300
	romanSynthSigma = 1.5
)

func romanSynthOrigin(detector int) (float64, float64) {
	k := detector - 1
	return float64((k % 3) * romanSynthGap), float64((k / 3) * romanSynthGap)
}

// romanSynthStars scatters stars over the canvas with distinct fluxes.
func romanSynthStars(seed int64, minX, minY, maxX, maxY float64, n int) []processing.Star {
	rng := rand.New(rand.NewSource(seed))
	stars := make([]processing.Star, n)
	for i := range stars {
		stars[i] = processing.Star{
			X:    minX + rng.Float64()*(maxX-minX),
			Y:    minY + rng.Float64()*(maxY-minY),
			Flux: 300 + rng.Float64()*2000,
		}
	}
	return stars
}

// renderRomanSynthDetector renders the sky stars into one detector with a
// sub-pixel Gaussian PSF (sigma 1 px) and a TAN WCS that places detector
// pixel q at canvas q + origin + dither (CD 0.0001 deg/px, 0.36"/px).
func renderRomanSynthDetector(sky []processing.Star, e romanSynthExposure, detector int) Input {
	ox, oy := romanSynthOrigin(detector)
	ox += e.dx
	oy += e.dy
	E := e.errorMap()
	extra := e.detectorError[detector]
	const n = romanSynthSize
	pixels := make([]float32, n*n)
	for _, s := range sky {
		px, py := processing.ApplyAffineTransform(E, s.X, s.Y)
		qx, qy := px-ox+extra[0], py-oy+extra[1]
		if qx < -4 || qy < -4 || qx > n+4 || qy > n+4 {
			continue
		}
		amp := s.Flux / (2 * math.Pi * romanSynthSigma * romanSynthSigma)
		for y := int(qy) - 6; y <= int(qy)+6; y++ {
			for x := int(qx) - 6; x <= int(qx)+6; x++ {
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				d2 := (float64(x)-qx)*(float64(x)-qx) + (float64(y)-qy)*(float64(y)-qy)
				pixels[y*n+x] += float32(amp * math.Exp(-d2/(2*romanSynthSigma*romanSynthSigma)))
			}
		}
	}
	h := fitsio.Header{Cards: map[string]string{
		// FITS CRPIX is 1-based: canvas (0,0) is the tangent point.
		"CRPIX1": strconv.FormatFloat(1-ox, 'f', -1, 64),
		"CRPIX2": strconv.FormatFloat(1-oy, 'f', -1, 64),
		"CRVAL1": "100", "CRVAL2": "22",
		"CD1_1": "0.0001", "CD1_2": "0", "CD2_1": "0", "CD2_2": "0.0001",
		"CTYPE1": "'RA---TAN'", "CTYPE2": "'DEC--TAN'",
		"DETECTOR": fmt.Sprintf("'WFI%02d'", detector),
	}}
	in := makeInput(fmt.Sprintf("%s_wfi%02d_f146_cal.asdf", e.root, detector), n, n, pixels, h)
	in.PrimaryHeader = fitsio.Header{Cards: map[string]string{"FILTER": "'F146'", "INSTRUME": "'WFI'", "TELESCOP": "'ROMAN'", "EXPTIME": "100"}}
	return in
}

func romanSynthInputs(sky []processing.Star, exposures []romanSynthExposure, detectors int) []Input {
	var inputs []Input
	for _, e := range exposures {
		for d := 1; d <= detectors; d++ {
			inputs = append(inputs, renderRomanSynthDetector(sky, e, d))
		}
	}
	return inputs
}

// assertRomanRecovered checks that each input's transform undoes its
// exposure's (and detector's) error at points spread over its footprint.
// Reference pixel space is canvas space here: input 0 has no dither or error.
func assertRomanRecovered(t *testing.T, inputs []Input, results []StarAlignmentResult, exposures []romanSynthExposure, detectors int, tol float64) {
	t.Helper()
	for k, in := range inputs {
		e := exposures[k/detectors]
		detector := k%detectors + 1
		res := results[k]
		if !res.Applied {
			t.Fatalf("%s not aligned: %s", in.Path, res.Error)
		}
		ox, oy := romanSynthOrigin(detector)
		E := e.errorMap()
		extra := e.detectorError[detector]
		for _, f := range [][2]float64{{0.1, 0.1}, {0.9, 0.1}, {0.5, 0.5}, {0.1, 0.9}, {0.9, 0.9}} {
			px := ox + e.dx + f[0]*romanSynthSize
			py := oy + e.dy + f[1]*romanSynthSize
			wx, wy := processing.ApplyAffineTransform(E, px, py)
			wx, wy = wx+extra[0], wy+extra[1] // where the WCS projects this star
			mt := processing.IdentityTransform()
			if res.HasManualTransform {
				mt = res.ManualTransform
			}
			gx, gy := processing.ApplyAffineTransform(mt, wx, wy)
			if d := math.Hypot(gx-px, gy-py); d > tol {
				t.Fatalf("%s: corrected position off by %.3f px at (%.0f,%.0f), want <= %.3f", in.Path, d, px, py, tol)
			}
		}
	}
}

func TestRomanExposureGroupAlignmentRecoversSharedTransform(t *testing.T) {
	const detectors = 6
	sky := romanSynthStars(1, -200, -200, 1100, 800, 900)
	exposures := []romanSynthExposure{
		{root: "r0000000000000000001_0001"},
		{root: "r0000000000000000001_0002", dx: 40, dy: 25, angleDeg: 0.05, errDX: 3, errDY: -2},
		{root: "r0000000000000000001_0003", dx: -30, dy: 50, errDX: -2.5, errDY: 1.5},
	}
	inputs := romanSynthInputs(sky, exposures, detectors)

	report, err := AlignInputsByStarsReport(inputs, 1, AlignmentModeTweakRegRScale, 2.0, AlignOptions{ByExposure: true})
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	results := report.Results
	assertRomanRecovered(t, inputs, results, exposures, detectors, 0.02)
	for k := range inputs {
		e := exposures[k/detectors]
		if results[k].ExposureGroup != e.root || results[k].GroupMembers != detectors {
			t.Fatalf("%s: group %q/%d, want %q/%d", inputs[k].Path, results[k].ExposureGroup, results[k].GroupMembers, e.root, detectors)
		}
		if results[k].DetectorRefined {
			t.Fatalf("%s refined although its WCS has no detector error (offset %.3f px)", inputs[k].Path, results[k].DetectorOffsetPx)
		}
		// One transform per exposure.
		if first := results[k/detectors*detectors]; results[k].ManualTransform != first.ManualTransform {
			t.Fatalf("%s transform differs from its exposure's first detector", inputs[k].Path)
		}
		wantVia := AlignedViaGroup
		if k < detectors {
			wantVia = "" // reference unit
		}
		if e := exposures[k/detectors]; k >= detectors {
			got := math.Hypot(results[k].CenterShiftX, results[k].CenterShiftY)
			if want := math.Hypot(e.errDX, e.errDY); !results[k].HasCenterShift || math.Abs(got-want) > 0.5 {
				t.Fatalf("%s: centre shift %.2f px (has=%t), want about %.2f", inputs[k].Path, got, results[k].HasCenterShift, want)
			}
		}
		if results[k].AlignedVia != wantVia || results[k].BaseIndex != -1 {
			t.Fatalf("%s: route %q base %d, want %q base -1", inputs[k].Path, results[k].AlignedVia, results[k].BaseIndex, wantVia)
		}
	}
	if len(report.Coverage) != 3 || report.Coverage[0].Present != detectors {
		t.Fatalf("coverage = %+v", report.Coverage)
	}
}

func TestRomanExposureGroupAlignmentChainsThroughOverlappingExposure(t *testing.T) {
	const detectors = 6
	sky := romanSynthStars(2, -200, -200, 2100, 800, 1600)
	// Exposure 3 overlaps exposure 2 but not the reference exposure.
	exposures := []romanSynthExposure{
		{root: "r0000000000000000002_0001"},
		{root: "r0000000000000000002_0002", dx: 525, dy: 10, angleDeg: 0.03, errDX: 2, errDY: 1},
		{root: "r0000000000000000002_0003", dx: 1050, dy: -15, errDX: -1.5, errDY: 2.5},
	}
	inputs := romanSynthInputs(sky, exposures, detectors)

	results, err := AlignInputsByStarsWithMode(inputs, 1, AlignmentModeTweakRegRScale, 2.0)
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	// Each exposure meets the next only in a 331 px strip, and exposure 3 is
	// two fits from the reference, so small rotation errors grow with
	// distance from the strips.
	assertRomanRecovered(t, inputs, results, exposures, detectors, 0.03)
	for k := 2 * detectors; k < len(inputs); k++ {
		if results[k].ExposureGroup != exposures[2].root {
			t.Fatalf("%s aligned outside its exposure group (%q)", inputs[k].Path, results[k].ExposureGroup)
		}
		if base := results[k].BaseIndex; results[k].AlignedVia != AlignedViaGroupChain || base < detectors || base >= 2*detectors {
			t.Fatalf("%s: route %q base %d, want a chain through exposure 2", inputs[k].Path, results[k].AlignedVia, base)
		}
	}
}

func TestRomanExposureGroupAlignmentRefinesDetectorWithBadWCS(t *testing.T) {
	const detectors = 6
	sky := romanSynthStars(3, -200, -200, 1100, 800, 900)
	exposures := []romanSynthExposure{
		{root: "r0000000000000000003_0001"},
		{root: "r0000000000000000003_0002", dx: 40, dy: 25, angleDeg: 0.05, errDX: 3, errDY: -2,
			detectorError: map[int][2]float64{3: {-3, 22}}},
		{root: "r0000000000000000003_0003", dx: -30, dy: 50, errDX: -2.5, errDY: 1.5},
	}
	inputs := romanSynthInputs(sky, exposures, detectors)

	results, err := AlignInputsByStarsWithMode(inputs, 1, AlignmentModeTweakRegRScale, 2.0)
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	assertRomanRecovered(t, inputs, results, exposures, detectors, 0.02)
	bad := detectors + 2 // exposure 2, WFI03
	if !results[bad].DetectorRefined || results[bad].DetectorOffsetPx < 20 {
		t.Fatalf("WFI03 refined=%t offset=%.2f, want refined with ~22 px offset", results[bad].DetectorRefined, results[bad].DetectorOffsetPx)
	}
	for k := detectors; k < 2*detectors; k++ {
		if k == bad {
			continue
		}
		if results[k].DetectorRefined || results[k].ManualTransform != results[detectors].ManualTransform {
			t.Fatalf("%s left its exposure transform (refined=%t)", inputs[k].Path, results[k].DetectorRefined)
		}
	}
}

func TestRomanExposureGroupAlignmentOffKeepsPerDetectorPath(t *testing.T) {
	const detectors = 6
	sky := romanSynthStars(1, -200, -200, 1100, 800, 900)
	exposures := []romanSynthExposure{
		{root: "r0000000000000000004_0001"},
		{root: "r0000000000000000004_0002", dx: 40, dy: 25, errDX: 3, errDY: -2},
	}
	inputs := romanSynthInputs(sky, exposures, detectors)
	report, err := AlignInputsByStarsReport(inputs, 1, AlignmentModeTweakRegRScale, 2.0, AlignOptions{ByExposure: false})
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	for k, r := range report.Results {
		if r.ExposureGroup != "" || r.DetectorCheckStars != 0 {
			t.Fatalf("%s grouped although ByExposure is off: %+v", inputs[k].Path, r)
		}
		if k > 0 && r.Applied && (r.AlignedVia == "" || r.AlignedVia == AlignedViaGroup || r.AlignedVia == AlignedViaGroupChain) {
			t.Fatalf("%s: per-detector route %q", inputs[k].Path, r.AlignedVia)
		}
	}
	if len(report.Coverage) != 2 {
		t.Fatalf("coverage is reported whether or not grouping is on; got %d entries", len(report.Coverage))
	}
}

func TestRomanExposureGroupAlignmentAgainstExternalReference(t *testing.T) {
	const detectors = 6
	sky := romanSynthStars(5, -200, -200, 1100, 800, 900)
	// A reference-only baseline covering canvas [0,1000) x [0,700) with
	// canvas (0,0) at its pixel (0,0), so reference pixels are canvas pixels.
	const rw, rh = 1000, 700
	refPixels := make([]float32, rw*rh)
	for _, s := range sky {
		amp := s.Flux / (2 * math.Pi * romanSynthSigma * romanSynthSigma)
		for y := int(s.Y) - 6; y <= int(s.Y)+6; y++ {
			for x := int(s.X) - 6; x <= int(s.X)+6; x++ {
				if x < 0 || y < 0 || x >= rw || y >= rh {
					continue
				}
				d2 := (float64(x)-s.X)*(float64(x)-s.X) + (float64(y)-s.Y)*(float64(y)-s.Y)
				refPixels[y*rw+x] += float32(amp * math.Exp(-d2/(2*romanSynthSigma*romanSynthSigma)))
			}
		}
	}
	refHeader := fitsio.Header{Cards: map[string]string{
		"CRPIX1": "1", "CRPIX2": "1", "CRVAL1": "100", "CRVAL2": "22",
		"CD1_1": "0.0001", "CD1_2": "0", "CD2_1": "0", "CD2_2": "0.0001",
		"CTYPE1": "'RA---TAN'", "CTYPE2": "'DEC--TAN'",
	}}
	ref := makeInput("f146_drizzle.fits", rw, rh, refPixels, refHeader)
	ref.ReferenceOnly = true

	exposures := []romanSynthExposure{
		{root: "r0000000000000000005_0001", dx: 60, dy: 40, angleDeg: -0.04, errDX: 1.5, errDY: 2},
		{root: "r0000000000000000005_0002", dx: 90, dy: 70, errDX: -2, errDY: -1},
	}
	inputs := append([]Input{ref}, romanSynthInputs(sky, exposures, detectors)...)
	results, err := AlignInputsByStarsWithMode(inputs, 1, AlignmentModeTweakRegRScale, 2.0)
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	assertRomanRecovered(t, inputs[1:], results[1:], exposures, detectors, 0.02)
	for k := 1; k < len(inputs); k++ {
		if results[k].ExposureGroup == "" {
			t.Fatalf("%s was not aligned with its exposure", inputs[k].Path)
		}
	}
}

func TestRomanExposureGroupAlignmentUnfittableExposureFallsBack(t *testing.T) {
	const detectors = 6
	sky := romanSynthStars(6, -200, -200, 1100, 800, 900)
	exposures := []romanSynthExposure{
		{root: "r0000000000000000006_0001"},
		{root: "r0000000000000000006_0002", dx: 40, dy: 25, errDX: 3, errDY: -2},
		// Far from every star and every other exposure: no fit is possible.
		{root: "r0000000000000000006_0003", dx: 5000, dy: 5000},
	}
	inputs := romanSynthInputs(sky, exposures, detectors)
	results, err := AlignInputsByStarsWithMode(inputs, 1, AlignmentModeTweakRegRScale, 2.0)
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	assertRomanRecovered(t, inputs[:2*detectors], results[:2*detectors], exposures[:2], detectors, 0.02)
	for k := 2 * detectors; k < len(inputs); k++ {
		if results[k].Applied || results[k].ExposureGroup != "" || results[k].Error == "" {
			t.Fatalf("%s: applied=%t group=%q error=%q, want an unaligned per-detector result", inputs[k].Path, results[k].Applied, results[k].ExposureGroup, results[k].Error)
		}
	}
}

func TestDedupeStarsKeepsBrightestOfEachCluster(t *testing.T) {
	stars := []processing.Star{
		{X: 10, Y: 10, Flux: 5},
		{X: 10.5, Y: 10.2, Flux: 9}, // same star seen by another exposure
		{X: 30, Y: 10, Flux: 1},
		{X: 11.9, Y: 10, Flux: 2}, // within 2 px of the bright copy
	}
	got := dedupeStars(stars, 2)
	want := []processing.Star{{X: 10.5, Y: 10.2, Flux: 9}, {X: 30, Y: 10, Flux: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dedupeStars = %+v, want %+v", got, want)
	}
}

func TestRomanCoverageForStateCountsInputsOutsideTheRun(t *testing.T) {
	const root = "r0108303005001002004_0001"
	var state []Input
	for d := 1; d <= 17; d++ { // WFI18 never downloaded
		in := romanGroupInput(root, d, "F062")
		in.Excluded = d == 4
		state = append(state, in)
	}
	// The run aligned only some detectors (others had saved alignments) and
	// could not read WFI06.
	run := []RomanExposureCoverage{{Exposure: root, Filter: "F062", Unreadable: []int{6}}}
	got := RomanCoverageForState(state, run)
	if len(got) != 1 {
		t.Fatalf("coverage = %+v", got)
	}
	c := got[0]
	if !reflect.DeepEqual(c.Missing, []int{18}) || !reflect.DeepEqual(c.Excluded, []int{4}) || !reflect.DeepEqual(c.Unreadable, []int{6}) {
		t.Fatalf("coverage = %+v, want missing [18], excluded [4], unreadable [6]", c)
	}
}

// TestRealRomanExposureAlignsAsOneUnit runs exposure-group alignment on the
// real 18-detector F146 fixture with WFI18 left out. It is the reference
// exposure, so this exercises grouping and coverage on real files and
// headers, not a fit.
func TestRealRomanExposureAlignsAsOneUnit(t *testing.T) {
	if testing.Short() {
		t.Skip("real Roman alignment reads 17 full detectors")
	}
	var inputs []Input
	for d := 1; d <= 17; d++ {
		path := romanFixturePath(t, fmt.Sprintf("wfi%02d", d))
		loaded, err := LoadInputsMetadataFromPath(path)
		if err != nil {
			t.Fatalf("LoadInputsMetadataFromPath(%s): %v", path, err)
		}
		inputs = append(inputs, loaded...)
	}
	report, err := AlignInputsByStarsReport(inputs, 1, AlignmentModeTweakRegRScale, 1.5, AlignOptions{ByExposure: true})
	if err != nil {
		t.Fatalf("align: %v", err)
	}
	const root = "r0102808009001001001_0001"
	want := []string{root + " F146: missing WFI18"}
	if got := FormatRomanExposureCoverage(report.Coverage); !reflect.DeepEqual(got, want) {
		t.Fatalf("coverage = %q, want %q", got, want)
	}
	for k, r := range report.Results {
		if !r.Applied || r.ExposureGroup != root || r.GroupMembers != 17 {
			t.Fatalf("%s: applied=%t group=%q members=%d error=%q", inputs[k].Path, r.Applied, r.ExposureGroup, r.GroupMembers, r.Error)
		}
	}
}

func TestFitPooledRefusesThinlyCorroboratedFit(t *testing.T) {
	// 400 source stars against a reference with only 6 stars in the
	// footprint: even an exact match of all six is too little to move a
	// whole exposure.
	src := romanSynthStars(7, 0, 0, 2000, 2000, 400)
	ref := append([]processing.Star(nil), src[:6]...)
	if _, _, err := fitPooled(src, ref, 3, "rscale"); err == nil || !strings.Contains(err.Error(), "too few stars") {
		t.Fatalf("err = %v, want a too-few-stars refusal", err)
	}
	if _, stats, err := fitPooled(src, src[:200], 3, "rscale"); err != nil || stats.MatchedStars < romanGroupMinPairs {
		t.Fatalf("well-corroborated fit refused: %v (matched %d)", err, stats.MatchedStars)
	}
}

func TestAlignStarExtractOptionsTreatsRomanDrizzleAsUndersampled(t *testing.T) {
	drizzle := Input{HDU: fitsio.HDU{Header: fitsio.Header{Cards: map[string]string{"TELESCOP": "'ROMAN'"}}}}
	if !alignStarExtractOptions(drizzle).UndersampledPSF {
		t.Fatal("Roman drizzle not treated as undersampled")
	}
	hst := Input{HDU: fitsio.HDU{Header: fitsio.Header{Cards: map[string]string{"TELESCOP": "'HST'"}}}}
	if alignStarExtractOptions(hst).UndersampledPSF {
		t.Fatal("HST frame treated as undersampled")
	}
}
