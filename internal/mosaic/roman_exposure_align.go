package mosaic

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gofitsv3/internal/asdfio"
	"gofitsv3/internal/debuglog"
	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/processing"
)

// romanWFIDetectorCount is the number of detectors (SCAs) in the Roman WFI
// focal plane; one exposure produces one Level-2 file per detector.
const romanWFIDetectorCount = 18

// RomanExposureCoverage reports which of an exposure's 18 WFI detectors took
// part in an alignment run. Detector numbers are 1-based (WFI01 = 1).
type RomanExposureCoverage struct {
	// Exposure is the file-name root shared by the exposure's detector files,
	// for example "r0108303005001002004_0001".
	Exposure string
	Filter   string
	// Present counts the detectors with an input, including excluded and
	// unreadable ones.
	Present    int
	Missing    []int
	Unreadable []int
	Excluded   []int
}

// Complete reports whether every detector was present, readable and included.
func (c RomanExposureCoverage) Complete() bool {
	return len(c.Missing) == 0 && len(c.Unreadable) == 0 && len(c.Excluded) == 0
}

// romanExposureGroup is one Roman WFI exposure: the inputs holding its
// detectors. Members are input indices sorted by detector number.
type romanExposureGroup struct {
	key       string
	exposure  string
	filter    string
	members   []int
	detectors []int
	excluded  []int // detector numbers of excluded inputs (not members)
	missing   []int
}

// romanExposureKey returns the grouping key of a Roman WFI input (its path
// with the _wfiNN token removed, lower-cased), the display root of the
// exposure (the base name before _wfiNN) and the detector number. ok is false
// for any input that is not a Roman WFI detector.
func romanExposureKey(in Input) (key, exposure string, detector int, ok bool) {
	name := strings.ToUpper(strings.TrimSpace(fitsio.HeaderString(in.HDU.Header, "DETECTOR")))
	if !asdfio.IsRomanWFIDetector(name) {
		return "", "", 0, false
	}
	n, err := strconv.Atoi(name[3:])
	if err != nil {
		return "", "", 0, false
	}
	base := filepath.Base(in.Path)
	key = strings.ToLower(filepath.Join(filepath.Dir(in.Path), romanWFIDetectorToken.ReplaceAllString(base, "")))
	exposure = strings.TrimSuffix(base, filepath.Ext(base))
	if loc := romanWFIDetectorToken.FindStringIndex(base); loc != nil {
		exposure = base[:loc[0]]
	}
	return key, exposure, n, true
}

// romanExposureGroups groups the inputs by Roman WFI exposure. A leading
// reference-only input (an external baseline) is not grouped. ok is false
// when any other input is not a Roman WFI detector, so mixed or non-Roman
// lists keep per-frame alignment. Groups are returned in input order of
// their first detector.
func romanExposureGroups(inputs []Input) ([]romanExposureGroup, bool) {
	var groups []romanExposureGroup
	byKey := map[string]int{}
	for i, in := range inputs {
		if i == 0 && in.ReferenceOnly {
			continue
		}
		key, exposure, detector, ok := romanExposureKey(in)
		if !ok {
			return nil, false
		}
		filter := FilterNameForInput(in)
		gk := key + "\x00" + strings.ToUpper(filter)
		gi, seen := byKey[gk]
		if !seen {
			gi = len(groups)
			byKey[gk] = gi
			groups = append(groups, romanExposureGroup{key: key, exposure: exposure, filter: filter})
		}
		g := &groups[gi]
		if in.Excluded {
			g.excluded = append(g.excluded, detector)
			continue
		}
		g.members = append(g.members, i)
		g.detectors = append(g.detectors, detector)
	}
	if len(groups) == 0 {
		return nil, false
	}
	for gi := range groups {
		g := &groups[gi]
		order := make([]int, len(g.members))
		for k := range order {
			order[k] = k
		}
		sort.SliceStable(order, func(a, b int) bool { return g.detectors[order[a]] < g.detectors[order[b]] })
		members := make([]int, len(order))
		detectors := make([]int, len(order))
		for k, o := range order {
			members[k], detectors[k] = g.members[o], g.detectors[o]
		}
		g.members, g.detectors = members, detectors
		sort.Ints(g.excluded)
		present := map[int]bool{}
		for _, d := range g.detectors {
			present[d] = true
		}
		for _, d := range g.excluded {
			present[d] = true
		}
		for d := 1; d <= romanWFIDetectorCount; d++ {
			if !present[d] {
				g.missing = append(g.missing, d)
			}
		}
	}
	return groups, true
}

// coverage returns the group's detector coverage; unreadable lists the input
// indices that failed to load.
func (g romanExposureGroup) coverage(unreadable func(int) bool) RomanExposureCoverage {
	c := RomanExposureCoverage{
		Exposure: g.exposure,
		Filter:   g.filter,
		Present:  romanWFIDetectorCount - len(g.missing),
		Missing:  append([]int(nil), g.missing...),
		Excluded: append([]int(nil), g.excluded...),
	}
	for k, idx := range g.members {
		if unreadable != nil && unreadable(idx) {
			c.Unreadable = append(c.Unreadable, g.detectors[k])
		}
	}
	return c
}

// FormatRomanExposureCoverage returns one line per incomplete exposure, for
// example "r0108303005001002004_0001 F062: missing WFI18; unreadable WFI06".
// Complete exposures are left out; an empty result means every exposure had
// all 18 detectors.
func FormatRomanExposureCoverage(coverage []RomanExposureCoverage) []string {
	var lines []string
	for _, c := range coverage {
		if c.Complete() {
			continue
		}
		var parts []string
		if len(c.Missing) > 0 {
			parts = append(parts, "missing "+romanDetectorList(c.Missing))
		}
		if len(c.Unreadable) > 0 {
			parts = append(parts, "unreadable "+romanDetectorList(c.Unreadable))
		}
		if len(c.Excluded) > 0 {
			parts = append(parts, "excluded "+romanDetectorList(c.Excluded))
		}
		name := c.Exposure
		if c.Filter != "" {
			name += " " + c.Filter
		}
		lines = append(lines, name+": "+strings.Join(parts, "; "))
	}
	return lines
}

func romanDetectorList(detectors []int) string {
	names := make([]string, len(detectors))
	for i, d := range detectors {
		names[i] = fmt.Sprintf("WFI%02d", d)
	}
	return strings.Join(names, ", ")
}

// Exposure-group alignment (docs/roman-exposure-align-plan.md). Every
// alignment correction is an affine in reference (inputs[0]) pixel space,
// applied after each input's exact WCS/GWCS placement. All detectors of one
// Roman exposure therefore land in the same space, and one affine fitted to
// their pooled stars is valid for every detector of the exposure.

const (
	// romanGroupCatalogCap bounds the pooled exposure catalog (and the
	// reference stars inside its footprint) handed to the estimator's RANSAC
	// match; the polish that follows uses every star in the footprint.
	romanGroupCatalogCap = 2000
	// romanDetectorCheckMinStars and romanDetectorCheckMaxOffsetPx flag a
	// detector whose own stars disagree with its exposure's transform: at
	// least this many matched stars and a median offset above this size.
	romanDetectorCheckMinStars    = 5
	romanDetectorCheckMaxOffsetPx = 0.5
	// romanGroupFootprintPadPx pads a pooled catalog's bounding box when
	// selecting reference stars, matching the estimator's physical residual
	// gate (referenceStarsForTarget uses the same pad).
	// romanGroupMinPairs and romanGroupMaxRMSPx gate a pooled exposure fit:
	// stars paired after the clipped refit, and their RMS in reference
	// pixels.
	romanGroupMinPairs       = 12
	romanGroupMaxRMSPx       = 1.0
	romanGroupFootprintPadPx = 150.0
	// romanEdgeMarginPx drops stars this close to a detector edge from the
	// group fits: a star cut by the edge has a biased centroid (up to ~2 px
	// in tests), which still passes the 1.5 px RANSAC inlier threshold.
	romanEdgeMarginPx = 3.0
)

// interiorStars returns the stars at least romanEdgeMarginPx inside a
// width x height detector.
func interiorStars(stars []processing.Star, width, height int) []processing.Star {
	if width <= 0 || height <= 0 {
		return stars
	}
	maxX := float64(width-1) - romanEdgeMarginPx
	maxY := float64(height-1) - romanEdgeMarginPx
	out := make([]processing.Star, 0, len(stars))
	for _, s := range stars {
		if s.X >= romanEdgeMarginPx && s.Y >= romanEdgeMarginPx && s.X <= maxX && s.Y <= maxY {
			out = append(out, s)
		}
	}
	return out
}

type romanGroupState int

const (
	romanGroupPending     romanGroupState = iota
	romanGroupFixed                       // holds a designated reference; never moved
	romanGroupAligned                     // fitted as one unit
	romanGroupProvisional                 // fitted only on the raw-catalog retry
	romanGroupFailed                      // members fall back to per-detector alignment
)

// romanGroupAligner holds the state the group passes share with the
// per-frame alignment in alignInputsByStars.
type romanGroupAligner struct {
	inputs            []Input
	groups            []romanExposureGroup
	state             []romanGroupState
	catalogs          [][]processing.Star
	candidateCatalogs [][]processing.Star
	results           []StarAlignmentResult
	aligned           []bool
	lastErr           []string
	numRefs           int
	external          bool // inputs[0] is a reference-only baseline
	fitgeom           string
	radiusPx          float64
	skip              func(i int) bool // excluded or unreadable inputs
	// project maps an input's catalog into reference pixel space; corrected
	// also applies its current ManualTransform.
	project func(idx int, source []processing.Star, corrected bool) ([]processing.Star, bool)
	// provisional holds group fits that passed only on the raw-catalog retry.
	provisional map[int]romanGroupFit
	// groupIndex maps each input index to its group index, or -1.
	groupIndex []int
	// pools caches the corrected consensus (0) and raw (1) pooled catalogs
	// of groups whose transform no longer changes (fixed or aligned).
	pools map[[2]int][]processing.Star
	// diagRef caches the reference catalog for the final diagnostics.
	diagRef []processing.Star
}

type romanGroupFit struct {
	t     processing.AffineTransform
	stats processing.AlignStats
}

func newRomanGroupAligner(inputs []Input, groups []romanExposureGroup, numRefs int) *romanGroupAligner {
	a := &romanGroupAligner{
		inputs:      inputs,
		groups:      groups,
		state:       make([]romanGroupState, len(groups)),
		numRefs:     numRefs,
		external:    len(inputs) > 0 && inputs[0].ReferenceOnly,
		provisional: map[int]romanGroupFit{},
		pools:       map[[2]int][]processing.Star{},
	}
	a.groupIndex = make([]int, len(inputs))
	for i := range a.groupIndex {
		a.groupIndex[i] = -1
	}
	for gi, g := range groups {
		for _, m := range g.members {
			a.groupIndex[m] = gi
		}
	}
	return a
}

// settledPool returns the corrected pooled catalog of a fixed or aligned
// group, cached: its transform no longer changes during the group passes.
func (a *romanGroupAligner) settledPool(gi int, raw bool) []processing.Star {
	key := [2]int{gi, 0}
	if raw {
		key[1] = 1
	}
	if p, ok := a.pools[key]; ok {
		return p
	}
	p := a.pool(gi, raw, true)
	a.pools[key] = p
	return p
}

// diagnosticsReference returns the reference catalog for the final
// diagnostics of grouped input i, clipped to its corrected catalog's
// footprint (stars farther than the pairing tolerance cannot pair), or
// ok=false when i is not in a fitted group. The reference pool is built once.
func (a *romanGroupAligner) diagnosticsReference(i int, corrected []processing.Star) ([]processing.Star, bool) {
	gi := a.groupIndex[i]
	if gi < 0 || a.external {
		return nil, false
	}
	if a.diagRef == nil {
		a.diagRef = a.referencePool(false)
	}
	return clipStars(a.diagRef, starBounds(corrected), 2*romanDedupeRadiusPx), true
}

// markFixedGroups holds every group that contains a designated reference
// (an input index below numRefs) as a reference unit: its members keep their
// current placement and count as aligned.
func (a *romanGroupAligner) markFixedGroups() {
	for gi, g := range a.groups {
		fixed := false
		for _, m := range g.members {
			if m < a.numRefs && !a.inputs[m].ReferenceOnly {
				fixed = true
			}
		}
		if !fixed {
			continue
		}
		a.state[gi] = romanGroupFixed
		for _, m := range g.members {
			if a.skip(m) {
				continue
			}
			a.results[m] = StarAlignmentResult{
				OffsetX:            a.inputs[m].OffsetX,
				OffsetY:            a.inputs[m].OffsetY,
				ManualTransform:    a.inputs[m].ManualTransform,
				HasManualTransform: a.inputs[m].HasManualTransform,
				Applied:            true,
				ExposureGroup:      g.exposure,
				GroupMembers:       len(g.members),
				BaseIndex:          -1,
			}
			a.aligned[m] = true
		}
		debuglog.Log(fmt.Sprintf("alignRomanExposures: exposure %s %s is the reference unit (%d detectors)", g.exposure, g.filter, len(g.members)))
	}
}

// pool returns the group's catalogs projected into reference pixel space.
func (a *romanGroupAligner) pool(gi int, raw, corrected bool) []processing.Star {
	var out []processing.Star
	for _, m := range a.groups[gi].members {
		if a.skip(m) {
			continue
		}
		src := a.catalogs[m]
		if raw {
			src = a.candidateCatalogs[m]
		}
		src = interiorStars(src, a.inputs[m].HDU.Data.Width, a.inputs[m].HDU.Data.Height)
		if p, ok := a.project(m, src, corrected); ok {
			out = append(out, p...)
		}
	}
	return out
}

// referencePool returns the reference catalog in reference pixel space: the
// external baseline's catalog, or the pooled catalogs of the fixed groups.
func (a *romanGroupAligner) referencePool(raw bool) []processing.Star {
	if a.external {
		if raw {
			return a.candidateCatalogs[0]
		}
		return a.catalogs[0]
	}
	var out []processing.Star
	for gi := range a.groups {
		if a.state[gi] == romanGroupFixed {
			out = append(out, a.settledPool(gi, raw)...)
		}
	}
	return out
}

// fitPooled fits the residual mapping the projected source catalog onto the
// reference catalog. The fit runs in a local frame over the source's
// bounding box, so the estimator's gates (corner shift, spread, clustering)
// see the exposure's true extent rather than the reference detector's; the
// result is returned in reference pixel space. The estimator matches a
// spatially capped subset; the polish then refits over every star in the
// footprint, with gridded pairing.
func fitPooled(source, reference []processing.Star, radiusPx float64, fitgeom string) (processing.AffineTransform, processing.AlignStats, error) {
	if len(source) < 2 {
		return processing.AffineTransform{}, processing.AlignStats{}, fmt.Errorf("too few source stars (%d)", len(source))
	}
	box := starBounds(source)
	pad := math.Max(romanGroupFootprintPadPx, radiusPx)
	ox, oy := box.minX-pad, box.minY-pad
	w := int(math.Ceil(box.maxX - box.minX + 2*pad))
	h := int(math.Ceil(box.maxY - box.minY + 2*pad))
	src := localStars(source, ox, oy, w, h, false)
	ref := localStars(reference, ox, oy, w, h, true)
	if len(ref) < 2 {
		return processing.AffineTransform{}, processing.AlignStats{}, fmt.Errorf("too few reference stars in the exposure footprint (%d)", len(ref))
	}
	t, stats, err := processing.FitCatalogResidual(capStars(src, w, h), capStars(ref, w, h), w, h, radiusPx, fitgeom)
	if err != nil {
		return processing.AffineTransform{}, stats, err
	}
	// The estimator's final fit uses its RANSAC inliers (1.5 px threshold);
	// refit over every paired star with 3-sigma clipping for full precision.
	polished, ps, ok := processing.PolishCatalogFit(src, ref, t, fitgeom)
	// One transform moves up to 18 detectors, so a pooled fit must be
	// corroborated by far more stars than the estimator's per-frame floor of
	// 3: a handful of chance pairs against a sparse reference catalog can
	// pass every per-frame gate.
	if !ok || ps.Used < romanGroupMinPairs {
		return processing.AffineTransform{}, stats, fmt.Errorf("exposure fit corroborated by too few stars (%d, need %d)", ps.Used, romanGroupMinPairs)
	}
	if ps.RMS > romanGroupMaxRMSPx {
		return processing.AffineTransform{}, stats, fmt.Errorf("exposure fit residual too large (RMS %.2f px > %.1f)", ps.RMS, romanGroupMaxRMSPx)
	}
	t = polished
	stats.MatchedStars = ps.Used
	stats.RMS, stats.RadialRMS, stats.XRMS, stats.YRMS = ps.RMS, ps.RMS, ps.XRMS, ps.YRMS
	stats.MedianError, stats.MaxError = ps.MedianError, ps.MaxError
	toLocal := processing.AffineTransform{A: 1, C: -ox, E: 1, F: -oy}
	fromLocal := processing.AffineTransform{A: 1, C: ox, E: 1, F: oy}
	return processing.ComposeAffineTransforms(fromLocal, processing.ComposeAffineTransforms(t, toLocal)), stats, nil
}

type starBox struct{ minX, minY, maxX, maxY float64 }

// starBounds returns the bounding box of the finite stars (an empty box,
// min > max, when there are none).
func starBounds(stars []processing.Star) starBox {
	b := starBox{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, s := range stars {
		if !finite(s.X) || !finite(s.Y) {
			continue
		}
		b.minX, b.maxX = math.Min(b.minX, s.X), math.Max(b.maxX, s.X)
		b.minY, b.maxY = math.Min(b.minY, s.Y), math.Max(b.maxY, s.Y)
	}
	return b
}

// intersects reports whether two boxes, each grown by pad, overlap.
func (b starBox) intersects(o starBox, pad float64) bool {
	return b.minX-pad <= o.maxX+pad && o.minX-pad <= b.maxX+pad &&
		b.minY-pad <= o.maxY+pad && o.minY-pad <= b.maxY+pad
}

// clipStars returns the stars inside the box grown by pad.
func clipStars(stars []processing.Star, b starBox, pad float64) []processing.Star {
	return appendClipped(nil, stars, b, pad)
}

// appendClipped appends to dst the stars inside the box grown by pad.
func appendClipped(dst, stars []processing.Star, b starBox, pad float64) []processing.Star {
	for _, s := range stars {
		if s.X >= b.minX-pad && s.X <= b.maxX+pad && s.Y >= b.minY-pad && s.Y <= b.maxY+pad {
			dst = append(dst, s)
		}
	}
	return dst
}

// localStars shifts stars into a frame with origin (ox, oy), dropping
// non-finite ones and, with clip, those outside [0,w] x [0,h]; the result is
// sorted brightest first.
func localStars(stars []processing.Star, ox, oy float64, w, h int, clip bool) []processing.Star {
	out := make([]processing.Star, 0, len(stars))
	for _, s := range stars {
		x, y := s.X-ox, s.Y-oy
		if !finite(x) || !finite(y) {
			continue
		}
		if clip && (x < 0 || y < 0 || x > float64(w) || y > float64(h)) {
			continue
		}
		out = append(out, processing.Star{X: x, Y: y, Flux: s.Flux})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Flux > out[j].Flux })
	return out
}

// capStars keeps at most romanGroupCatalogCap brightest-per-cell stars
// (stars must be sorted brightest first).
func capStars(stars []processing.Star, w, h int) []processing.Star {
	return processing.SelectSpatiallyDistributedStars(stars, w, h, romanGroupCatalogCap)
}

// fitGroup fits a group's pooled source catalog against target (both in
// reference pixel space) with the consensus catalogs, retrying with the raw
// candidate catalogs when the consensus fit fails, as the per-frame path
// does. provisional reports a fit that passed only on that retry. It touches
// no shared state, so groups can be fitted concurrently.
func (a *romanGroupAligner) fitGroup(source, rawSource, target, rawTarget []processing.Star) (fit romanGroupFit, provisional bool, err error) {
	t, stats, err := fitPooled(source, target, a.radiusPx, a.fitgeom)
	if err == nil {
		return romanGroupFit{t: t, stats: stats}, false, nil
	}
	if !shouldRetryRawCatalog(source, rawSource, target, rawTarget) || len(rawTarget) == 0 {
		return romanGroupFit{}, false, err
	}
	t, stats, rawErr := fitPooled(rawSource, rawTarget, a.radiusPx, a.fitgeom)
	if rawErr != nil {
		return romanGroupFit{}, false, fmt.Errorf("%v; raw catalog retry: %v", err, rawErr)
	}
	return romanGroupFit{t: t, stats: stats}, true, nil
}

// apply stores fit for every member of group gi. via is the route
// (AlignedViaGroup or AlignedViaGroupChain), base the input index of one
// detector of the base exposure or -1 for the pooled reference, and
// provisional marks a raw-catalog-retry fit.
func (a *romanGroupAligner) apply(gi int, fit romanGroupFit, via string, base int, provisional bool) {
	g := a.groups[gi]
	for _, m := range g.members {
		if a.skip(m) {
			continue
		}
		res := alignResultFromStats(a.inputs[m], fit.t, fit.stats)
		res.ExposureGroup = g.exposure
		res.GroupMembers = len(g.members)
		res.AlignedVia, res.BaseIndex, res.ProvisionalRetry = via, base, provisional
		res.GroupMatchedStars, res.GroupRMS = fit.stats.MatchedStars, fit.stats.RMS
		a.results[m] = res
		a.aligned[m] = true
		a.lastErr[m] = ""
	}
	a.state[gi] = romanGroupAligned
}

// firstMember returns the first usable member of group gi, or -1.
func (a *romanGroupAligner) firstMember(gi int) int {
	for _, m := range a.groups[gi].members {
		if !a.skip(m) {
			return m
		}
	}
	return -1
}

// directPass fits every pending group against the reference catalog,
// concurrently; results are stored by group index so completion order cannot
// change the outcome.
func (a *romanGroupAligner) directPass(prog AlignProgress) error {
	var pending []int
	for gi := range a.groups {
		if a.state[gi] == romanGroupPending {
			pending = append(pending, gi)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	target := a.referencePool(false)
	rawTarget := a.referencePool(true)
	type outcome struct {
		fit         romanGroupFit
		provisional bool
		err         error
	}
	out := make([]outcome, len(a.groups))
	// Pools are built here, not in the workers: projection fills a shared
	// mapper cache.
	sources := make([][]processing.Star, len(a.groups))
	rawSources := make([][]processing.Star, len(a.groups))
	for _, gi := range pending {
		sources[gi] = a.pool(gi, false, false)
		rawSources[gi] = a.pool(gi, true, false)
	}
	sem := make(chan struct{}, runtime.NumCPU())
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	prog.report(0, len(pending))
	for _, gi := range pending {
		if prog.cancelled() {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(gi int) {
			defer wg.Done()
			defer func() { <-sem }()
			fit, provisional, err := a.fitGroup(sources[gi], rawSources[gi], target, rawTarget)
			out[gi] = outcome{fit: fit, provisional: provisional, err: err}
			mu.Lock()
			done++
			if !prog.cancelled() {
				prog.report(done, len(pending))
			}
			mu.Unlock()
		}(gi)
	}
	wg.Wait()
	if prog.cancelled() {
		return ErrCancelled
	}
	for _, gi := range pending {
		g := a.groups[gi]
		o := out[gi]
		switch {
		case o.err != nil:
			a.state[gi] = romanGroupFailed
			for _, m := range g.members {
				a.lastErr[m] = "exposure fit: " + o.err.Error()
			}
			debuglog.Log(fmt.Sprintf("alignRomanExposures: exposure %s %s direct fit failed: %v", g.exposure, g.filter, o.err))
		case o.provisional:
			a.state[gi] = romanGroupProvisional
			a.provisional[gi] = o.fit
			debuglog.Log(fmt.Sprintf("alignRomanExposures: exposure %s %s direct fit is provisional (raw-catalog retry); trying chain fallback first", g.exposure, g.filter))
		default:
			a.apply(gi, o.fit, AlignedViaGroup, -1, false)
			logRomanGroupFit("direct-aligned", g, o.fit)
		}
	}
	return nil
}

// groupsMayOverlap reports whether the footprint of group ga's projected
// stars, padded by the fit's footprint pad, meets that of aligned group gb.
// Stars are already in reference pixels, so no WCS is re-parsed here.
func (a *romanGroupAligner) groupsMayOverlap(source []processing.Star, gb int) bool {
	pad := math.Max(romanGroupFootprintPadPx, a.radiusPx)
	return starBounds(source).intersects(starBounds(a.settledPool(gb, false)), pad)
}

// chainPass aligns groups whose direct fit failed (or is only provisional)
// to an already aligned overlapping group, choosing the intermediate with the
// most supporting stars (ties: lower RMS, then lower index). It iterates to a
// fixed point, then accepts provisional fits the chain could not replace and
// lets them seed another pass.
func (a *romanGroupAligner) chainPass(prog AlignProgress) error {
	evaluated := map[[2]int]bool{}
	for progressed := true; progressed; {
		progressed = false
		for gi, g := range a.groups {
			if a.state[gi] != romanGroupFailed && a.state[gi] != romanGroupProvisional {
				continue
			}
			if prog.cancelled() {
				return ErrCancelled
			}
			source := a.pool(gi, false, false)
			best := -1
			var bestFit romanGroupFit
			for hi := range a.groups {
				if hi == gi || (a.state[hi] != romanGroupAligned && a.state[hi] != romanGroupFixed) {
					continue
				}
				if evaluated[[2]int{gi, hi}] {
					continue
				}
				evaluated[[2]int{gi, hi}] = true
				if !a.groupsMayOverlap(source, hi) {
					continue
				}
				t, stats, err := fitPooled(source, a.settledPool(hi, false), a.radiusPx, a.fitgeom)
				if err != nil {
					rawSource := a.pool(gi, true, false)
					t, stats, err = fitPooled(rawSource, a.settledPool(hi, true), a.radiusPx, a.fitgeom)
				}
				if err != nil {
					debuglog.Log(fmt.Sprintf("alignRomanExposures: chain exposure %s via %s failed: %v", g.exposure, a.groups[hi].exposure, err))
					continue
				}
				if best < 0 || stats.GlobalInliers > bestFit.stats.GlobalInliers ||
					(stats.GlobalInliers == bestFit.stats.GlobalInliers && stats.RMS < bestFit.stats.RMS) {
					best, bestFit = hi, romanGroupFit{t: t, stats: stats}
				}
			}
			if best >= 0 {
				delete(a.provisional, gi)
				a.apply(gi, bestFit, AlignedViaGroupChain, a.firstMember(best), false)
				logRomanGroupFit("chain-aligned via "+a.groups[best].exposure, g, bestFit)
				progressed = true
			}
		}
		if !progressed {
			for gi := range a.groups {
				fit, ok := a.provisional[gi]
				if !ok {
					continue
				}
				delete(a.provisional, gi)
				a.apply(gi, fit, AlignedViaGroup, -1, true)
				logRomanGroupFit("provisional fit accepted", a.groups[gi], fit)
				progressed = true
			}
		}
	}
	return nil
}

// bundleUnits returns, per input, the bundle-adjustment unit it moves with:
// all members of a group-aligned or fixed exposure share one unit; every
// other input is its own unit. held reports the units the adjustment must not
// move: grouped exposures. Their polished pooled fits are already precise
// (about 0.003 px on synthetic data), while the adjustment's residual is not
// outlier-robust and moved them by up to 0.1 px chasing blended stars. They
// still anchor the per-detector fallback frames.
func (a *romanGroupAligner) bundleUnits() (unit []int, held []bool) {
	unit = make([]int, len(a.inputs))
	for i := range unit {
		unit[i] = -1
	}
	next := 0
	for gi, g := range a.groups {
		if a.state[gi] != romanGroupAligned && a.state[gi] != romanGroupFixed {
			continue
		}
		for _, m := range g.members {
			unit[m] = next
		}
		held = append(held, true)
		next++
	}
	for i := range unit {
		if unit[i] < 0 {
			unit[i] = next
			held = append(held, false)
			next++
		}
	}
	return unit, held
}

// checkDetectors measures each grouped detector's own stars against
// independent stars under its current transform: the external baseline, or
// the corrected catalogs of other exposures. A detector with at least
// romanDetectorCheckMinStars matches whose median offset exceeds
// romanDetectorCheckMaxOffsetPx gets its own residual on top of the group
// transform, but only if that fit passes the estimator's gates and lowers
// the detector's residual. Designated references are never moved.
//
// Most detectors agree with their exposure, so a gridded pairing under the
// current transform settles them; only a detector that disagrees (or pairs
// too few stars) pays for a full catalog fit.
func (a *romanGroupAligner) checkDetectors(prog AlignProgress) error {
	groupOf := a.groupIndex
	var members []int
	for gi, g := range a.groups {
		if a.state[gi] != romanGroupAligned && a.state[gi] != romanGroupFixed {
			continue
		}
		for _, m := range g.members {
			if !a.skip(m) && a.aligned[m] && m >= a.numRefs {
				members = append(members, m)
			}
		}
	}
	if len(members) == 0 {
		return nil
	}
	// Corrected catalogs and their footprints, built here because projection
	// fills a shared mapper cache.
	corrected := make([][]processing.Star, len(a.inputs))
	boxes := make([]starBox, len(a.inputs))
	for i := range a.inputs {
		if a.skip(i) || !a.aligned[i] || (a.external && i == 0) {
			continue
		}
		src := interiorStars(a.catalogs[i], a.inputs[i].HDU.Data.Width, a.inputs[i].HDU.Data.Height)
		if c, ok := a.project(i, src, true); ok {
			corrected[i] = c
			boxes[i] = starBounds(c)
		}
	}
	pad := math.Max(romanGroupFootprintPadPx, a.radiusPx)
	type outcome struct {
		checked bool
		stars   int
		offset  float64
		refine  bool
		fit     romanGroupFit
	}
	out := make([]outcome, len(a.inputs))
	sem := make(chan struct{}, runtime.NumCPU())
	var wg sync.WaitGroup
	for _, m := range members {
		if prog.cancelled() {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(m int) {
			defer wg.Done()
			defer func() { <-sem }()
			src := corrected[m]
			if len(src) < romanDetectorCheckMinStars {
				return
			}
			box := boxes[m]
			var target []processing.Star
			if a.external {
				target = clipStars(a.catalogs[0], box, pad)
			} else {
				for j := range a.inputs {
					if corrected[j] == nil || groupOf[j] == groupOf[m] || !box.intersects(boxes[j], pad) {
						continue
					}
					target = appendClipped(target, corrected[j], box, pad)
				}
				// Overlapping exposures see the same star; keep one copy so
				// the matcher's nearest-neighbour ratio tests stay unambiguous.
				target = dedupeStars(target, romanDedupeRadiusPx)
			}
			if len(target) < romanDetectorCheckMinStars {
				return
			}
			// Fast path: pair under the current transform and take the median
			// offset; agreement within the limit needs no fit.
			pairs := processing.PairByTransformGrid(src, target, processing.IdentityTransform(), romanDedupeRadiusPx)
			idOffset, idRMS := pairOffset(pairs)
			if len(pairs) >= romanDetectorCheckMinStars && idOffset <= romanDetectorCheckMaxOffsetPx {
				out[m] = outcome{checked: true, stars: len(pairs), offset: idOffset}
				return
			}
			t, stats, err := fitPooled(src, target, a.radiusPx, a.fitgeom)
			if err != nil {
				debuglog.Log(fmt.Sprintf("alignRomanExposures: detector %s check not measured (%d stars, %d reference stars): %v", InputKey(a.inputs[m]), len(src), len(target), err))
				return
			}
			var cx, cy float64
			for _, s := range src {
				cx += s.X
				cy += s.Y
			}
			cx /= float64(len(src))
			cy /= float64(len(src))
			tx, ty := processing.ApplyAffineTransform(t, cx, cy)
			o := outcome{checked: true, stars: stats.MatchedStars, offset: math.Hypot(tx-cx, ty-cy), fit: romanGroupFit{t: t, stats: stats}}
			if o.stars >= romanDetectorCheckMinStars && o.offset > romanDetectorCheckMaxOffsetPx {
				o.refine = len(pairs) < romanDetectorCheckMinStars || stats.RMS < idRMS
			}
			out[m] = o
		}(m)
	}
	wg.Wait()
	if prog.cancelled() {
		return ErrCancelled
	}
	refined := 0
	for _, m := range members {
		o := out[m]
		if !o.checked {
			continue
		}
		res := a.results[m]
		res.DetectorCheckStars = o.stars
		res.DetectorOffsetPx = o.offset
		if o.refine {
			res.ManualTransform = processing.ComposeAffineTransforms(o.fit.t, res.ManualTransform)
			res.HasManualTransform = true
			res.DetectorRefined = true
			refined++
			debuglog.Log(fmt.Sprintf("alignRomanExposures: detector %s refined: offset %.3f px from %d stars, rms %.3f", InputKey(a.inputs[m]), o.offset, o.stars, o.fit.stats.RMS))
		} else if o.offset > romanDetectorCheckMaxOffsetPx {
			debuglog.Log(fmt.Sprintf("alignRomanExposures: detector %s disagrees by %.3f px from %d stars; left on the exposure transform", InputKey(a.inputs[m]), o.offset, o.stars))
		}
		a.results[m] = res
	}
	if refined > 0 {
		// Refined detectors change their group's corrected catalog.
		a.pools = map[[2]int][]processing.Star{}
		a.diagRef = nil
	}
	debuglog.Log(fmt.Sprintf("alignRomanExposures: checked %d detector(s), refined %d", len(members), refined))
	return nil
}

// pairOffset returns the length of the median (dx, dy) of the pairs (target
// minus projected source) and their radial RMS; +Inf for no pairs.
func pairOffset(pairs []processing.MatchedPair) (offset, rms float64) {
	if len(pairs) == 0 {
		return math.Inf(1), math.Inf(1)
	}
	dx := make([]float64, len(pairs))
	dy := make([]float64, len(pairs))
	var sum float64
	for k, p := range pairs {
		dx[k], dy[k] = p.TargetX-p.RefX, p.TargetY-p.RefY
		sum += dx[k]*dx[k] + dy[k]*dy[k]
	}
	return math.Hypot(medianFloat(dx), medianFloat(dy)), math.Sqrt(sum / float64(len(pairs)))
}

func medianFloat(v []float64) float64 {
	sort.Float64s(v)
	mid := len(v) / 2
	if len(v)%2 == 0 {
		return (v[mid-1] + v[mid]) / 2
	}
	return v[mid]
}

// romanDedupeRadiusPx merges stars of different exposures closer than this
// (the estimator's global support tolerance) into one reference star.
const romanDedupeRadiusPx = 2.0

// dedupeStars keeps the first star of every cluster closer than radius,
// preferring brighter stars (input order is kept otherwise).
func dedupeStars(stars []processing.Star, radius float64) []processing.Star {
	if len(stars) < 2 || radius <= 0 {
		return stars
	}
	order := make([]int, len(stars))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return stars[order[a]].Flux > stars[order[b]].Flux })
	type cell struct{ x, y int64 }
	grid := map[cell][]processing.Star{}
	keep := make([]bool, len(stars))
	r2 := radius * radius
	for _, i := range order {
		s := stars[i]
		if !finite(s.X) || !finite(s.Y) {
			continue
		}
		cx, cy := int64(math.Floor(s.X/radius)), int64(math.Floor(s.Y/radius))
		dup := false
		for dy := int64(-1); dy <= 1 && !dup; dy++ {
			for dx := int64(-1); dx <= 1 && !dup; dx++ {
				for _, o := range grid[cell{cx + dx, cy + dy}] {
					if (o.X-s.X)*(o.X-s.X)+(o.Y-s.Y)*(o.Y-s.Y) < r2 {
						dup = true
						break
					}
				}
			}
		}
		if dup {
			continue
		}
		grid[cell{cx, cy}] = append(grid[cell{cx, cy}], s)
		keep[i] = true
	}
	out := make([]processing.Star, 0, len(stars))
	for i, s := range stars {
		if keep[i] {
			out = append(out, s)
		}
	}
	return out
}

func logRomanGroupFit(what string, g romanExposureGroup, fit romanGroupFit) {
	t := fit.t
	debuglog.Log(fmt.Sprintf("alignRomanExposures: exposure %s %s %s detectors=%d matched=%d support=%d rms=%.3f max=%.3f transform=[%.8f %.8f %.3f; %.8f %.8f %.3f]", g.exposure, g.filter, what, len(g.members), fit.stats.MatchedStars, fit.stats.GlobalInliers, fit.stats.RMS, fit.stats.MaxError, t.A, t.B, t.C, t.D, t.E, t.F))
}

// alignResultFromStats builds an applied alignment result from a fit.
func alignResultFromStats(in Input, t processing.AffineTransform, s processing.AlignStats) StarAlignmentResult {
	return StarAlignmentResult{
		OffsetX:             in.OffsetX,
		OffsetY:             in.OffsetY,
		ManualTransform:     t,
		HasManualTransform:  true,
		Applied:             true,
		MatchedStars:        s.MatchedStars,
		RMS:                 s.RMS,
		MedianError:         s.MedianError,
		MaxError:            s.MaxError,
		DetectedSourceStars: s.DetectedSourceStars, DetectedReferenceStars: s.DetectedReferenceStars,
		AcceptedStars: s.AcceptedStars, RejectedStars: s.RejectedStars, RANSACInlierPercent: s.RANSACInlierPercent, FinalSupport: s.FinalSupport, FinalSupportPercent: s.FinalSupportPercent,
		XRMS: s.XRMS, YRMS: s.YRMS, RadialRMS: s.RadialRMS, Residuals: s.Residuals,
		RScaleTransform: s.RScaleTransform, RScaleRMS: s.RScaleRMS, RScaleMaxError: s.RScaleMaxError, Warnings: s.Warnings,
	}
}

// RomanCoverageForState returns the detector coverage of every Roman WFI
// exposure in the workspace's full input list. The alignment run sees only
// the inputs it aligns (inputs with a saved alignment or a locked offset are
// left out), so missing and excluded detectors are counted from the full
// list, and unreadable detectors are taken from the run's own coverage. It
// returns nil when the list is not all Roman WFI.
func RomanCoverageForState(state []Input, run []RomanExposureCoverage) []RomanExposureCoverage {
	groups, ok := romanExposureGroups(state)
	if !ok {
		return nil
	}
	unreadable := map[string]map[int]bool{}
	for _, c := range run {
		key := c.Exposure + "\x00" + strings.ToUpper(c.Filter)
		for _, d := range c.Unreadable {
			if unreadable[key] == nil {
				unreadable[key] = map[int]bool{}
			}
			unreadable[key][d] = true
		}
	}
	out := make([]RomanExposureCoverage, 0, len(groups))
	for _, g := range groups {
		bad := unreadable[g.exposure+"\x00"+strings.ToUpper(g.filter)]
		out = append(out, g.coverage(func(i int) bool {
			_, _, d, ok := romanExposureKey(state[i])
			return ok && bad[d]
		}))
	}
	return out
}
