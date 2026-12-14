package ui

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"gofitsv3/internal/mosaic"
)

// alignmentStatus sorts a star-alignment result into a results tab.
type alignmentStatus int

const (
	alignmentOK alignmentStatus = iota
	alignmentReview
	alignmentFailed
)

// alignmentVerdict is the classification of one result, with the reasons a
// result needs review.
type alignmentVerdict struct {
	Status  alignmentStatus
	Reasons []string
}

// Needs-review limits. The RMS and correction limits are relative to the
// run itself, so a run whose data aligns well out of the box keeps a short
// review list; they apply only when the run has reviewMinRunSize fitted
// results to compare against.
const (
	reviewMinStars = 10
	// reviewChainMinStars is the corroboration that clears a chain fit.
	reviewChainMinStars = 30
	// reviewSupportRatio flags catalog support below this fraction of the
	// run's median support.
	reviewSupportRatio = 0.5
	reviewRMSRatio     = 3.0
	reviewMaxRMSPx     = 1.0
	// reviewRMSFloorPx keeps the run-relative RMS test from flagging noise
	// when the whole run fits to a few hundredths of a pixel.
	reviewRMSFloorPx    = 0.1
	reviewOutlierSigmas = 5.0
	reviewMinRunSize    = 5
	// Robust-scale floors for the correction outlier test: a run whose
	// corrections agree almost exactly (all detectors of one exposure share
	// one) would otherwise flag sub-pixel differences.
	reviewShiftScaleFloorPx  = 0.5
	reviewRotationFloorDeg   = 0.01
	reviewDetectorDisagreePx = 0.5
)

// reviewIgnoredWarnings are estimator notes that are not review reasons by
// themselves. The two fraction warnings divide matches by the whole source
// catalog, which is low whenever the frame's catalog is deeper than the
// reference's (another filter, an external baseline), however good the fit;
// support is judged against the run instead. The overfit warning fires on
// six or fewer final pairs, which the matched-star test already reports.
var reviewIgnoredWarnings = map[string]bool{
	"affine fit is not materially better than RScale": true,
	"low RANSAC inlier fraction":                      true,
	"low final support fraction":                      true,
	"general affine fit may be overfit":               true,
}

// alignmentFitted reports whether r carries a fit of its own (reference
// frames and reference-unit detectors are applied without one).
func alignmentFitted(r mosaic.StarAlignmentResult) bool {
	return r.Applied && (r.AlignedVia != "" || r.MatchedStars > 0 || r.RMS > 0)
}

// alignmentRotationDeg is the rotation part of the result's correction.
func alignmentRotationDeg(r mosaic.StarAlignmentResult) float64 {
	if !r.HasManualTransform {
		return 0
	}
	t := r.ManualTransform
	return math.Atan2(t.D-t.B, t.A+t.E) * 180 / math.Pi
}

// classifyAlignmentResults sorts results into failed, needs-review and
// succeeded, using the triggers in docs/alignment-review-plan.md.
func classifyAlignmentResults(results []mosaic.StarAlignmentResult) []alignmentVerdict {
	verdicts := make([]alignmentVerdict, len(results))
	var rms, sx, sy, rot, support []float64
	for _, r := range results {
		if !alignmentFitted(r) {
			continue
		}
		rms = append(rms, fitRMS(r))
		if r.FinalSupportPercent > 0 && r.GroupMatchedStars == 0 {
			support = append(support, r.FinalSupportPercent)
		}
		if r.HasCenterShift {
			sx = append(sx, r.CenterShiftX)
			sy = append(sy, r.CenterShiftY)
		}
		rot = append(rot, alignmentRotationDeg(r))
	}
	runRelative := len(rms) >= reviewMinRunSize
	medRMS := medianOf(rms)
	medSupport := medianOf(support)
	shiftsRelative := len(sx) >= reviewMinRunSize
	medX, sclX := robustCentre(sx, reviewShiftScaleFloorPx)
	medY, sclY := robustCentre(sy, reviewShiftScaleFloorPx)
	medRot, sclRot := robustCentre(rot, reviewRotationFloorDeg)

	for i, r := range results {
		if !r.Applied {
			if r.Error != "" {
				verdicts[i] = alignmentVerdict{Status: alignmentFailed, Reasons: []string{r.Error}}
			}
			continue
		}
		if !alignmentFitted(r) {
			continue
		}
		var reasons []string
		add := func(format string, args ...any) { reasons = append(reasons, fmt.Sprintf(format, args...)) }

		for _, w := range strings.Split(r.Warnings, ";") {
			if w = strings.TrimSpace(w); w != "" && !reviewIgnoredWarnings[w] && !containsString(reasons, w) {
				reasons = append(reasons, w)
			}
		}
		if stars := fitStars(r); stars < reviewMinStars {
			add("only %d matched stars", stars)
		}
		if r.GroupMatchedStars == 0 && len(support) >= reviewMinRunSize && r.FinalSupportPercent < reviewSupportRatio*medSupport {
			add("%.0f%% catalog support (run median %.0f%%)", r.FinalSupportPercent, medSupport)
		}
		switch rr := fitRMS(r); {
		case rr > reviewMaxRMSPx:
			add("RMS %.2f px", rr)
		case runRelative && medRMS > 0 && rr > reviewRMSRatio*medRMS && rr > reviewRMSFloorPx:
			add("RMS %.1fx run median", rr/medRMS)
		}
		if shiftsRelative && r.HasCenterShift {
			if dev := math.Max(math.Abs(r.CenterShiftX-medX)/sclX, math.Abs(r.CenterShiftY-medY)/sclY); dev > reviewOutlierSigmas {
				add("shift (%.1f, %.1f) px unlike the run", r.CenterShiftX, r.CenterShiftY)
			}
		}
		if runRelative {
			if rd := alignmentRotationDeg(r); math.Abs(rd-medRot)/sclRot > reviewOutlierSigmas {
				add("rotation %.3f deg unlike the run", rd)
			}
		}
		// A chain fit inherits its intermediate's error, so it needs review
		// unless it is well corroborated; Roman exposures chained through an
		// overlapping exposure usually share thousands of stars.
		if stars := fitStars(r); (r.AlignedVia == mosaic.AlignedViaChain || r.AlignedVia == mosaic.AlignedViaGroupChain) && stars < reviewChainMinStars {
			add("aligned through another frame (chain, %d stars)", stars)
		}
		if r.ProvisionalRetry {
			add("accepted on the raw-catalog retry")
		}
		if r.DetectorRefined {
			add("detector refined on its own (%.2f px)", r.DetectorOffsetPx)
		} else if r.DetectorOffsetPx > reviewDetectorDisagreePx {
			add("detector disagrees with its exposure by %.2f px", r.DetectorOffsetPx)
		}
		if len(reasons) > 0 {
			verdicts[i] = alignmentVerdict{Status: alignmentReview, Reasons: reasons}
		}
	}
	return verdicts
}

// fitStars and fitRMS are the star count and RMS that judge a fit: for a
// detector aligned with its Roman exposure, the exposure's pooled fit (its
// own footprint may hold only a few reference stars).
func fitStars(r mosaic.StarAlignmentResult) int {
	if r.GroupMatchedStars > 0 {
		return r.GroupMatchedStars
	}
	return r.MatchedStars
}

func fitRMS(r mosaic.StarAlignmentResult) float64 {
	if r.GroupMatchedStars > 0 {
		return r.GroupRMS
	}
	return r.RMS
}

// robustCentre returns the median of v and 1.4826 x its median absolute
// deviation, never below floor.
func robustCentre(v []float64, floor float64) (centre, scale float64) {
	if len(v) == 0 {
		return 0, floor
	}
	centre = medianOf(v)
	dev := make([]float64, len(v))
	for i, x := range v {
		dev[i] = math.Abs(x - centre)
	}
	return centre, math.Max(1.4826*medianOf(dev), floor)
}

func medianOf(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if n := len(s); n%2 == 1 {
		return s[n/2]
	} else {
		return (s[n/2-1] + s[n/2]) / 2
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
