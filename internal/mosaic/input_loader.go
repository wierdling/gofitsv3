package mosaic

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gofitsv3/internal/astroio"
	"gofitsv3/internal/badpix"
	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/instrument"
	"gofitsv3/internal/processing"
)

// LoadInputsFromPath loads one or more mosaic inputs from a FITS file.
// Each SCI extension is returned as its own input so drizzle can treat
// multi-chip files the same way AstroDrizzle does.
func LoadInputsFromPath(path string) ([]Input, error) {
	if isASDFPath(path) {
		return loadASDFInputs(path, true)
	}
	file, err := fitsio.LoadFile(path)
	if err != nil {
		return nil, err
	}
	if len(file.HDUs) == 0 {
		return nil, fmt.Errorf("no HDUs found in %s", path)
	}

	primary := file.HDUs[0].Header
	if fitsio.HeaderString(primary, "PRODUCT") == "STARMAP" {
		return nil, fmt.Errorf("star-map FITS is a derived mask, not a science exposure")
	}
	inst, _ := instrument.FromHeader(primary)
	sci := scienceHDUs(file, primary)
	if len(sci) == 0 {
		excluded, repaired := diagnosticDQMasks(file.HDUs[0], file, inst)
		hdu := cleanSCIWithMatchingDQ(file.HDUs[0], file, inst)
		return []Input{{
			Path:          path,
			PrimaryHeader: primary,
			HDU:           hdu,
			ExposureTime:  loadExposureTime(primary, hdu.Header),
			DateObs:       loadDateObs(primary, hdu.Header),
			BUnit:         loadBUnit(hdu.Header, primary),
			WeightPixels:  loadWHTPixels(file),
			DQExcluded:    excluded, DQRepaired: repaired,
		}}, nil
	}

	inputs := make([]Input, 0, len(sci))
	for i := range sci {
		excluded, repaired := diagnosticDQMasks(sci[i], file, inst)
		hdu := cleanSCIWithMatchingDQ(sci[i], file, inst)
		if IsGeminiHeader(primary) {
			var prepErr error
			hdu, prepErr = prepareGMOSHDU(hdu)
			if prepErr != nil {
				return nil, prepErr
			}
		}
		extver := i + 1
		if !IsGeminiHeader(primary) || strings.TrimSpace(hdu.ExtName) != "" {
			extver = sciExtNumber(hdu.Header, i+1)
		}
		d2iX, d2iY := loadD2ITables(file, extver)
		inputs = append(inputs, Input{
			Path:          path,
			SCIExt:        extver,
			PrimaryHeader: primary,
			HDU:           hdu,
			ExposureTime:  loadExposureTime(primary, hdu.Header),
			DateObs:       loadDateObs(primary, hdu.Header),
			BUnit:         loadBUnit(hdu.Header, primary),
			D2IX:          d2iX,
			D2IY:          d2iY,
			ERRPixels:     loadERRPixels(file, extver, fitsio.HeaderString(hdu.Header, "EXTVER") == ""),
			DQExcluded:    excluded, DQRepaired: repaired,
		})
	}
	return inputs, nil
}

// LoadInputsMetadataFromPath builds mosaic Inputs from a FITS file's headers and
// distortion tables only, without decoding the large SCI/ERR pixel arrays. Each
// returned Input carries its dimensions (HDU.Data.Width/Height), WCS header,
// exposure/date/BUnit metadata, and D2IMARR distortion tables, but HDU.Data.Pixels
// and ERRPixels are nil.
//
// This is the lazy "load by filter" path: pixels are streamed back on demand at
// align time (ensureInputPixelsLoaded) and build time (loadFrameFromDisk), both
// of which re-run LoadInputsFromPath so DQ cleaning/repair is applied identically.
// D2IMARR tables are loaded here because the build planner reads them from the
// in-memory Input and does not reload them per frame.
func LoadInputsMetadataFromPath(path string) ([]Input, error) {
	if isASDFPath(path) {
		return loadASDFInputs(path, false)
	}
	file, err := fitsio.LoadFileMetadata(path)
	if err != nil {
		return nil, err
	}
	if len(file.HDUs) == 0 {
		return nil, fmt.Errorf("no HDUs found in %s", path)
	}

	primary := file.HDUs[0].Header
	if fitsio.HeaderString(primary, "PRODUCT") == "STARMAP" {
		return nil, fmt.Errorf("star-map FITS is a derived mask, not a science exposure")
	}
	sci := scienceHDUs(file, primary)
	if len(sci) == 0 {
		hdu := file.HDUs[0]
		return []Input{{
			Path:          path,
			PrimaryHeader: primary,
			HDU:           hdu,
			ExposureTime:  loadExposureTime(primary, hdu.Header),
			DateObs:       loadDateObs(primary, hdu.Header),
			BUnit:         loadBUnit(hdu.Header, primary),
		}}, nil
	}

	inputs := make([]Input, 0, len(sci))
	for i := range sci {
		hdu := sci[i]
		if IsGeminiHeader(primary) {
			var prepErr error
			hdu, prepErr = prepareGMOSMetadata(hdu)
			if prepErr != nil {
				return nil, prepErr
			}
		}
		extver := i + 1
		if !IsGeminiHeader(primary) || strings.TrimSpace(hdu.ExtName) != "" {
			extver = sciExtNumber(hdu.Header, i+1)
		}
		d2iX, d2iY := loadD2ITables(file, extver)
		inputs = append(inputs, Input{
			Path:          path,
			SCIExt:        extver,
			PrimaryHeader: primary,
			HDU:           hdu,
			ExposureTime:  loadExposureTime(primary, hdu.Header),
			DateObs:       loadDateObs(primary, hdu.Header),
			BUnit:         loadBUnit(hdu.Header, primary),
			D2IX:          d2iX,
			D2IY:          d2iY,
		})
	}
	return inputs, nil
}

// chipDecodePredicate selects which HDUs to decode when reading a single chip:
// the SCI extension matching sciExtVer (and any SCI lacking an EXTVER), all DQ
// extensions (small, and matchingDQHDU may match by size rather than EXTVER, so
// loading all reproduces the full-load cleaning exactly), the matching ERR (and
// the WHT plane of a combined working file) when needAux is set, and the primary
// image of a single-HDU file. Skipped extensions are not decoded, so multi-chip
// exposures are not re-decoded in full per chip.
func chipDecodePredicate(sciExtVer int, needAux bool, gemini ...bool) func(fitsio.Header) bool {
	want := fmt.Sprintf("%d", sciExtVer)
	matchesChip := func(hdr fitsio.Header) bool {
		ev := fitsio.HeaderString(hdr, "EXTVER")
		return ev == "" || ev == want
	}
	return func(hdr fitsio.Header) bool {
		switch strings.ToUpper(strings.TrimSpace(fitsio.HeaderString(hdr, "EXTNAME"))) {
		case "DQ":
			return true
		case "SCI":
			return matchesChip(hdr)
		case "ERR":
			return needAux && matchesChip(hdr)
		case "WHT":
			return needAux
		case "":
			// Primary image of a single-HDU file (multi-extension primaries have
			// NAXIS=0 and are filtered out by the data-size guard in fitsio).
			// Unnamed GMOS chips may all carry EXTVER=-1 (or no EXTVER), so
			// decode all unnamed images and select the ordinal after parsing.
			return true
		}
		return false
	}
}

// scienceHDUs recognizes the unnamed image extensions emitted by raw GMOS
// three-chip files. Other instruments retain the strict SCI convention.
func scienceHDUs(file *fitsio.File, primary fitsio.Header) []fitsio.HDU {
	if sci := file.SelectSCI(); len(sci) > 0 || !IsGeminiHeader(primary) {
		return sci
	}
	result := make([]fitsio.HDU, 0, len(file.HDUs)-1)
	for i := 1; i < len(file.HDUs); i++ {
		h := file.HDUs[i]
		if h.Data.Width > 0 && h.Data.Height > 0 && strings.TrimSpace(h.ExtName) == "" {
			result = append(result, h)
		}
	}
	return result
}

// loadChipFromDisk loads only the one SCI chip matching in.SCIExt (plus the DQ
// extensions needed to clean it, and — when needAux is set — the matching ERR
// plus the WHT plane of a combined working file), skipping the other chips. It
// returns the cleaned SCI pixels (and aux planes when requested) byte-identical
// to a full LoadInputsFromPath for that chip, using a fraction of the transient
// memory and I/O and without re-decoding the whole file once per chip for
// multi-chip exposures.
func loadChipFromDisk(in Input, needAux bool) (sci, errPix, whtPix []float32, w, h int, err error) {
	if isASDFPath(in.Path) {
		sci, errPix, _, err = loadASDFPlanesFill(in.Path, true, needAux, in.FillSaturated)
		if err != nil {
			return nil, nil, nil, 0, 0, err
		}
		return sci, errPix, nil, in.HDU.Data.Width, in.HDU.Data.Height, nil
	}
	gemini := IsGeminiHeader(in.PrimaryHeader)
	file, err := fitsio.LoadFileSelectiveIndexed(in.Path, func(index int, hdr fitsio.Header) bool {
		if gemini && strings.TrimSpace(fitsio.HeaderString(hdr, "EXTNAME")) == "" {
			return index == in.SCIExt
		}
		return chipDecodePredicate(in.SCIExt, needAux, gemini)(hdr)
	})
	if err != nil {
		return nil, nil, nil, 0, 0, err
	}
	if len(file.HDUs) == 0 {
		return nil, nil, nil, 0, 0, fmt.Errorf("no HDUs found in %s", in.Path)
	}

	inst, _ := instrument.FromHeader(file.HDUs[0].Header)
	sciHDUs := scienceHDUs(file, file.HDUs[0].Header)
	if len(sciHDUs) == 0 {
		hdu := cleanSCIWithMatchingDQ(file.HDUs[0], file, inst)
		if needAux {
			whtPix = loadWHTPixels(file)
		}
		return hdu.Data.Pixels, nil, whtPix, hdu.Data.Width, hdu.Data.Height, nil
	}

	target := sciHDUs[0]
	matched := false
	for i := range sciHDUs {
		chipNumber := sciExtNumber(sciHDUs[i].Header, i+1)
		if IsGeminiHeader(file.HDUs[0].Header) && strings.TrimSpace(sciHDUs[i].ExtName) == "" {
			chipNumber = i + 1
		}
		if chipNumber == in.SCIExt {
			target = sciHDUs[i]
			matched = true
			break
		}
	}
	if !matched && len(sciHDUs) > 1 {
		return nil, nil, nil, 0, 0, fmt.Errorf("frame loader: no SCI ext %d in %s", in.SCIExt, in.Path)
	}
	if target.Data.Pixels == nil {
		return nil, nil, nil, 0, 0, fmt.Errorf("SCI ext %d not loaded from %s", in.SCIExt, in.Path)
	}
	hdu := cleanSCIWithMatchingDQ(target, file, inst)
	if IsGeminiHeader(file.HDUs[0].Header) && strings.TrimSpace(target.ExtName) == "" {
		var prepErr error
		hdu, prepErr = prepareGMOSHDU(hdu)
		if prepErr != nil {
			return nil, nil, nil, 0, 0, prepErr
		}
	}
	if needAux {
		errPix = loadERRPixels(file, in.SCIExt, fitsio.HeaderString(target.Header, "EXTVER") == "")
	}
	return hdu.Data.Pixels, errPix, whtPix, hdu.Data.Width, hdu.Data.Height, nil
}

// loadCleanedSCIForExtraction loads just the cleaned SCI pixels (no aux planes)
// for the chip in.SCIExt — the minimal read for building an alignment star
// catalog.
func loadCleanedSCIForExtraction(in Input) ([]float32, int, int, error) {
	sci, _, _, w, h, err := loadChipFromDisk(in, false)
	return sci, w, h, err
}

// LoadInputFromPath is retained for callers that expect exactly one input.
func LoadInputFromPath(path string) (Input, error) {
	inputs, err := LoadInputsFromPath(path)
	if err != nil {
		return Input{}, err
	}
	if len(inputs) == 0 {
		return Input{}, fmt.Errorf("no mosaic inputs found in %s", path)
	}
	return inputs[0], nil
}

func isASDFPath(path string) bool { return strings.EqualFold(filepath.Ext(path), ".asdf") }

func loadASDFInputs(path string, pixels bool) ([]Input, error) {
	src, err := astroio.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	meta, err := src.Metadata(context.Background())
	if err != nil {
		return nil, err
	}
	var data astroio.PlaneInfo
	for _, plane := range meta.Planes {
		if plane.ID == astroio.PlaneID("asdf:data") {
			data = plane
			break
		}
	}
	if data.Width <= 0 || data.Height <= 0 {
		return nil, fmt.Errorf("ASDF %s has no supported 2-D data plane", path)
	}
	if meta.NativeGWCS == nil || (meta.Cards["GWCSMODEL"] != "MIRI_NATIVE_GWCS" && meta.Cards["GWCSMODEL"] != "NIRCAM_NATIVE_GWCS" && meta.Cards["GWCSMODEL"] != "ROMAN_NATIVE_GWCS") {
		return nil, fmt.Errorf("ASDF %s is Examine-only for Mosaic: embedded GWCS is not a registered native imaging pipeline", path)
	}
	header, err := asdfMosaicHeader(meta.Cards)
	if err != nil {
		return nil, fmt.Errorf("ASDF %s is Examine-only for Mosaic: %w", path, err)
	}
	if _, ok := asdfFluxScale(meta.Cards); ok {
		// Pixels are converted on load (loadASDFPlanes), so every Roman
		// detector arrives on one physical scale.
		// Quoted: an unquoted "/" starts a FITS card comment.
		header.Cards["BUNIT"] = "'MJy/sr'"
	}
	in := Input{Path: path, PrimaryHeader: header, NativeGWCS: meta.NativeGWCS, NativeGWCSProfile: meta.NativeGWCSProfile, HDU: fitsio.HDU{Header: header, ExtName: "SCI", Data: fitsio.ImageData{Width: data.Width, Height: data.Height}},
		ExposureTime: loadExposureTime(header), DateObs: loadDateObs(header), BUnit: loadBUnit(header)}
	if pixels {
		in.HDU.Data.Pixels, in.ERRPixels, in.DQExcluded, err = loadASDFPlanes(path, true, true)
		if err != nil {
			return nil, err
		}
	}
	return []Input{in}, nil
}

func asdfMosaicHeader(cards map[string]string) (fitsio.Header, error) {
	h := fitsio.Header{Cards: map[string]string{}}
	// The header below is an internal compiled representation of the native
	// forward evaluator. It is never treated as an input fallback: planInputs
	// requires NativeGWCS and invokes the native mapper explicitly.
	keys := []string{"CRPIX1", "CRPIX2", "CRVAL1", "CRVAL2"}
	for _, key := range keys {
		value := cards[key]
		if value == "" {
			return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo is missing %s", key)
		}
		h.Cards[key] = value
	}
	for key, value := range cards {
		if key == "GWCSMODEL" || key == "TELESCOP" || strings.HasPrefix(key, "A_") || strings.HasPrefix(key, "B_") || strings.HasPrefix(key, "AP_") || strings.HasPrefix(key, "BP_") || key == "CD1_1" || key == "CD1_2" || key == "CD2_1" || key == "CD2_2" || key == "CDELT1" || key == "CDELT2" || key == "CTYPE1" || key == "CTYPE2" || key == "FILTER" || key == "INSTRUME" || key == "DETECTOR" || key == "EXPTIME" || key == "DATE-OBS" || key == "BUNIT" {
			h.Cards[key] = value
		}
	}
	for _, key := range []string{"PC1_1", "PC1_2", "PC2_1", "PC2_2", "CTYPE1", "CTYPE2", "FILTER", "INSTRUME", "DETECTOR", "EXPTIME", "DATE-OBS", "BUNIT", "RA_V1", "DEC_V1"} {
		if value := cards[key]; value != "" {
			h.Cards[key] = value
		}
	}
	for _, key := range keys {
		v, ok := fitsio.HeaderFloat(h, key)
		if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
			return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo has invalid %s", key)
		}
	}
	valid := func(key string) bool {
		v, ok := fitsio.HeaderFloat(h, key)
		return ok && math.IsNaN(v) == false && math.IsInf(v, 0) == false
	}
	hasCD11, hasCD12 := valid("CD1_1"), valid("CD1_2")
	hasCD21, hasCD22 := valid("CD2_1"), valid("CD2_2")
	hasCDELT1, hasCDELT2 := valid("CDELT1"), valid("CDELT2")
	if !(hasCD11 && hasCD12 && hasCD21 && hasCD22) && !(hasCDELT1 && hasCDELT2) {
		return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo requires complete CD or CDELT terms")
	}
	if h.Cards["CTYPE1"] != "" && h.Cards["CTYPE2"] == "" || h.Cards["CTYPE1"] == "" && h.Cards["CTYPE2"] != "" {
		return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo requires both CTYPE1 and CTYPE2")
	}
	if h.Cards["CD1_1"] != "" {
		for _, key := range []string{"CD1_2", "CD2_1", "CD2_2"} {
			if h.Cards[key] == "" {
				return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo has incomplete CD matrix")
			}
		}
		if a, _ := fitsio.HeaderFloat(h, "CD1_1"); true {
			b, _ := fitsio.HeaderFloat(h, "CD1_2")
			c, _ := fitsio.HeaderFloat(h, "CD2_1")
			d, _ := fitsio.HeaderFloat(h, "CD2_2")
			if math.Abs(a*d-b*c) < 1e-15 {
				return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo has singular CD matrix")
			}
		}
	} else {
		pc11, pc12, pc21, pc22 := 1.0, 0.0, 0.0, 1.0
		if h.Cards["PC1_1"] != "" {
			pc11, _ = fitsio.HeaderFloat(h, "PC1_1")
		}
		if h.Cards["PC1_2"] != "" {
			pc12, _ = fitsio.HeaderFloat(h, "PC1_2")
		}
		if h.Cards["PC2_1"] != "" {
			pc21, _ = fitsio.HeaderFloat(h, "PC2_1")
		}
		if h.Cards["PC2_2"] != "" {
			pc22, _ = fitsio.HeaderFloat(h, "PC2_2")
		}
		if math.Abs(pc11*pc22-pc12*pc21) < 1e-12 {
			return fitsio.Header{}, fmt.Errorf("supported meta.wcsinfo has singular PC matrix")
		}
	}
	return h, nil
}

// asdfFluxScale returns the factor that converts ASDF science and error
// pixels to MJy/sr. Roman WFI data are DN/s with a per-detector PHOTMJSR
// (meta.photometry.conversion_megajanskys); converting at load removes the
// detector-to-detector gain steps before alignment and drizzle. JWST _cal data
// are already MJy/sr and are not scaled.
func asdfFluxScale(cards map[string]string) (float32, bool) {
	if !strings.EqualFold(fitsio.HeaderString(fitsio.Header{Cards: cards}, "BUNIT"), "DN/s") {
		return 1, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(cards["PHOTMJSR"]), 64)
	if err != nil || !(v > 0) || math.IsInf(v, 0) {
		return 1, false
	}
	return float32(v), true
}

// asdfDQExcluded marks pixels flagged DO_NOT_USE (1) or NON_SCIENCE (512).
// JWST and Roman share these bit values.
const asdfDQExcluded = uint32(1) | uint32(512)

// asdfDQSaturated (2) and asdfDQNonScience (512) are the JWST/Roman SATURATED
// and NON_SCIENCE bits. A pixel saturated in every read is flagged
// SATURATED|DO_NOT_USE and has no usable slope.
const (
	asdfDQSaturated  = uint32(2)
	asdfDQNonScience = uint32(512)
)

// rowWriterFunc adapts a function to astroio.RowWriter.
type rowWriterFunc func(context.Context, astroio.Row) error

func (f rowWriterFunc) WriteRow(ctx context.Context, row astroio.Row) error { return f(ctx, row) }

// loadASDFPlanes reads the requested planes of an ASDF input. DQ is streamed
// row by row straight into the exclusion mask (no float or uint32 DQ plane is
// held), excluded science pixels become NaN, and Roman DN/s planes are scaled
// to MJy/sr in place. Peak memory is the science plane, the ERR plane when
// needAux is set, and a one-byte-per-pixel mask.
func loadASDFPlanes(path string, needSci, needAux bool) (sci, errPix []float32, excluded []bool, err error) {
	return loadASDFPlanesFill(path, needSci, needAux, false)
}

// fillSaturatedCores gives each 8-connected group of saturated pixels the
// value, and the ERR, of the brightest usable pixel touching the group, and
// clears its exclusion flags. A usable pixel is not excluded and has a finite
// value and, when errPix is present, a finite positive ERR. A group with no
// usable neighbour stays excluded. saturated is consumed.
//
// The frame maximum is not used: on real WFI data it is a bad edge pixel far
// brighter than any star, and isolated flagged hot pixels would become stars.
func fillSaturatedCores(sci, errPix []float32, excluded, saturated []bool, width, height int) {
	var stack, group []int
	for start := range saturated {
		if !saturated[start] {
			continue
		}
		saturated[start] = false
		stack, group = append(stack[:0], start), group[:0]
		best := -1
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			group = append(group, i)
			x, y := i%width, i/width
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := x+dx, y+dy
					if nx < 0 || ny < 0 || nx >= width || ny >= height {
						continue
					}
					j := ny*width + nx
					if saturated[j] {
						saturated[j] = false
						stack = append(stack, j)
						continue
					}
					if excluded[j] || !isFinite32(sci[j]) {
						continue
					}
					if errPix != nil && !(errPix[j] > 0 && isFinite32(errPix[j])) {
						continue
					}
					if best < 0 || sci[j] > sci[best] {
						best = j
					}
				}
			}
		}
		if best < 0 {
			continue
		}
		for _, i := range group {
			sci[i] = sci[best]
			if errPix != nil {
				errPix[i] = errPix[best]
			}
			excluded[i] = false
		}
	}
}

// loadASDFPlanesFill is loadASDFPlanes with optional saturated-core filling.
// With fillSaturated set, science pixels flagged SATURATED|DO_NOT_USE (and not
// NON_SCIENCE) are filled by fillSaturatedCores instead of excluded, so a
// saturated star core is drizzled as a flat top instead of a hole.
func loadASDFPlanesFill(path string, needSci, needAux, fillSaturated bool) (sci, errPix []float32, excluded []bool, err error) {
	ctx := context.Background()
	src, meta, err := openASDFForPixels(ctx, path)
	if err != nil {
		return nil, nil, nil, err
	}
	scale, scaled := asdfFluxScale(meta.Cards)
	var dataInfo astroio.PlaneInfo
	hasDQ, hasErr := false, false
	for _, plane := range meta.Planes {
		switch plane.ID {
		case "asdf:data":
			dataInfo = plane
		case "asdf:dq":
			hasDQ = true
		case "asdf:err":
			hasErr = true
		}
	}
	if dataInfo.Width <= 0 || dataInfo.Height <= 0 {
		return nil, nil, nil, fmt.Errorf("ASDF %s has no supported 2-D data plane", path)
	}
	width, height := dataInfo.Width, dataInfo.Height

	// The DQ, science and ERR blocks are independent, so they are decoded at
	// the same time; the exclusion mask and flux scale are applied afterwards.
	var wg sync.WaitGroup
	var dqErr, sciErr, auxErr error
	var saturated []bool
	if hasDQ {
		excluded = make([]bool, width*height)
		if fillSaturated {
			saturated = make([]bool, width*height)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			dqErr = src.StreamPlane(ctx, "asdf:dq", astroio.ReadOptions{ExactIntegerDQ: true}, rowWriterFunc(func(_ context.Context, row astroio.Row) error {
				if len(row.ExactDQ) != width || row.Y >= height {
					return fmt.Errorf("ASDF DQ dimensions do not match data")
				}
				mask := excluded[row.Y*width : (row.Y+1)*width]
				for i, bits := range row.ExactDQ {
					mask[i] = bits&asdfDQExcluded != 0
				}
				if saturated != nil {
					sat := saturated[row.Y*width : (row.Y+1)*width]
					for i, bits := range row.ExactDQ {
						sat[i] = mask[i] && bits&asdfDQSaturated != 0 && bits&asdfDQNonScience == 0
					}
				}
				return nil
			}))
		}()
	}
	if needSci {
		wg.Add(1)
		go func() {
			defer wg.Done()
			plane, readErr := src.ReadPlane(ctx, "asdf:data", astroio.ReadOptions{})
			if readErr != nil {
				sciErr = readErr
				return
			}
			sci = plane.Data
		}()
	}
	// Only the ERR plane is sigma. VAR_* planes are intentionally not
	// substituted: their variance semantics differ from drizzle's ERR input.
	if needAux && hasErr {
		wg.Add(1)
		go func() {
			defer wg.Done()
			plane, readErr := src.ReadPlane(ctx, "asdf:err", astroio.ReadOptions{})
			if readErr != nil {
				auxErr = readErr
				return
			}
			if plane.Width != width || plane.Height != height {
				auxErr = fmt.Errorf("ASDF ERR dimensions do not match data")
				return
			}
			errPix = plane.Data
		}()
	}
	wg.Wait()
	// Report failures in the order the planes were read before.
	for _, e := range []error{dqErr, sciErr, auxErr} {
		if e != nil {
			return nil, nil, nil, e
		}
	}
	if saturated != nil {
		if sci != nil {
			fillSaturatedCores(sci, errPix, excluded, saturated, width, height)
		} else {
			// Mask-only load: report every core as filled. A core with no
			// usable neighbour (rare) stays excluded in a science load.
			for i, sat := range saturated {
				if sat {
					excluded[i] = false
				}
			}
		}
	}
	for i := range sci {
		if excluded != nil && excluded[i] {
			sci[i] = float32(math.NaN())
		} else if scaled {
			sci[i] *= scale
		}
	}
	if scaled {
		for i := range errPix {
			errPix[i] *= scale
		}
	}
	return sci, errPix, excluded, nil
}

func sciExtNumber(header fitsio.Header, fallback int) int {
	if extver, ok := fitsio.HeaderFloat(header, "EXTVER"); ok {
		return int(extver)
	}
	return fallback
}

// loadD2ITables extracts the D2IMARR lookup-table corrections for a given SCI
// chip (identified by its 1-based EXTVER) from an HST calibrated FITS file.
// HST pipeline convention: for SCI EXTVER N, the x-axis correction is in
// D2IMARR EXTVER 2N-1 and the y-axis correction is in D2IMARR EXTVER 2N.
// Returns nil tables (no error) if the file has no D2IMARR extensions.
func loadD2ITables(file *fitsio.File, sciExtver int) (d2iX, d2iY *processing.D2ITable) {
	xExtver := fmt.Sprintf("%d", 2*sciExtver-1)
	yExtver := fmt.Sprintf("%d", 2*sciExtver)
	if hdu := file.GetHDUByExtVer("D2IMARR", xExtver); hdu != nil {
		if t, err := processing.ParseD2ITableFromHDU(*hdu); err == nil {
			d2iX = t
		}
	}
	if hdu := file.GetHDUByExtVer("D2IMARR", yExtver); hdu != nil {
		if t, err := processing.ParseD2ITableFromHDU(*hdu); err == nil {
			d2iY = t
		}
	}
	return
}

// loadERRPixels returns the pixel data from the ERR extension matching
// sciExtver, or nil if no ERR extension exists. ERR EXTVER matches SCI EXTVER.
func loadExposureTime(headers ...fitsio.Header) float64 {
	for _, header := range headers {
		for _, key := range []string{"EXPTIME", "TEXPTIME", "EFFEXPTM", "EXPOSURE"} {
			if v, ok := fitsio.HeaderFloat(header, key); ok && v > 0 {
				return v
			}
		}
	}
	return 0
}

// loadBUnit returns the BUNIT header value (data unit) from the first header
// that has one, normally the SCI extension header. Returns "" when absent.
func loadBUnit(headers ...fitsio.Header) string {
	for _, header := range headers {
		if v := fitsio.HeaderString(header, "BUNIT"); v != "" {
			return v
		}
	}
	return ""
}

func loadDateObs(headers ...fitsio.Header) string {
	for _, header := range headers {
		raw := fitsio.HeaderString(header, "DATE-OBS", "DATEOBS")
		if raw == "" {
			continue
		}
		if len(raw) >= 10 {
			return raw[:10]
		}
		return strings.TrimSpace(raw)
	}
	return ""
}

func loadERRPixels(file *fitsio.File, sciExtver int, unversioned ...bool) []float32 {
	sciUnversioned := len(unversioned) > 0 && unversioned[0]
	extver := fmt.Sprintf("%d", sciExtver)
	hdu := file.GetHDUByExtVer("ERR", extver)
	if hdu == nil && sciUnversioned {
		hdu = file.GetHDU("ERR")
	}
	if hdu == nil || len(hdu.Data.Pixels) == 0 {
		return nil
	}
	pixels := make([]float32, len(hdu.Data.Pixels))
	copy(pixels, hdu.Data.Pixels)
	return pixels
}

// loadWHTPixels reads the WHT weight plane of a combined working file. Working
// files are single-image (one WHT extension, no EXTVER), so a plain lookup by
// name is sufficient. Returns nil when the file has no WHT extension.
func loadWHTPixels(file *fitsio.File) []float32 {
	hdu := file.GetHDU("WHT")
	if hdu == nil || len(hdu.Data.Pixels) == 0 {
		return nil
	}
	pixels := make([]float32, len(hdu.Data.Pixels))
	copy(pixels, hdu.Data.Pixels)
	return pixels
}

func cleanSCIWithMatchingDQ(hdu fitsio.HDU, file *fitsio.File, inst instrument.Info) fitsio.HDU {
	dq := matchingDQHDU(file, hdu)
	if dq == nil {
		return hdu
	}
	mask, err := badpix.MaskFromDQ(hdu, *dq, inst.BadDQBits)
	if err != nil {
		return hdu
	}
	if inst.DQAction == instrument.DQActionExclude {
		return excludeMaskedPixels(hdu, mask)
	}
	edgeMask := dqEdgeNoDataMask(mask, hdu.Data.Width, hdu.Data.Height, 0.75)
	if edgeMask != nil {
		data := hdu.Data
		pixels := make([]float32, len(data.Pixels))
		copy(pixels, data.Pixels)
		for i, edge := range edgeMask {
			if edge {
				pixels[i] = float32(math.NaN())
				mask[i] = false
			}
		}
		hdu.Data = fitsio.ImageData{Width: data.Width, Height: data.Height, Pixels: pixels}
	}
	hdu.Data = badpix.RepairMaskedPixels(hdu.Data, mask)
	return hdu
}

func diagnosticDQMasks(hdu fitsio.HDU, file *fitsio.File, inst instrument.Info) (excluded, repaired []bool) {
	dq := matchingDQHDU(file, hdu)
	if dq == nil {
		return nil, nil
	}
	mask, err := badpix.MaskFromDQ(hdu, *dq, inst.BadDQBits)
	if err != nil {
		return nil, nil
	}
	if inst.DQAction == instrument.DQActionExclude {
		excluded = append([]bool(nil), mask...)
	} else {
		repaired = append([]bool(nil), mask...)
		edge := dqEdgeNoDataMask(mask, hdu.Data.Width, hdu.Data.Height, 0.75)
		for i, isEdge := range edge {
			if isEdge {
				repaired[i] = false
				if excluded == nil {
					excluded = make([]bool, len(mask))
				}
				excluded[i] = true
			}
		}
	}
	return excluded, repaired
}

// LoadDiagnosticMasks loads only the matching SCI/DQ pair for a streamed
// input, preserving the same DQ interpretation used by normal input loading.
func LoadDiagnosticMasks(in Input) (excluded, repaired []bool, err error) {
	if isASDFPath(in.Path) {
		_, _, excluded, err := loadASDFPlanesFill(in.Path, false, false, in.FillSaturated)
		return excluded, nil, err
	}
	file, err := fitsio.LoadFile(in.Path)
	if err != nil {
		return nil, nil, err
	}
	primary := file.HDUs[0].Header
	inst, _ := instrument.FromHeader(primary)
	var target fitsio.HDU
	if in.SCIExt > 0 {
		for _, h := range file.SelectSCI() {
			if sciExtNumber(h.Header, 0) == in.SCIExt {
				target = h
				break
			}
		}
	}
	if target.Data.Width == 0 {
		sci := file.SelectSCI()
		if len(sci) > 0 {
			target = sci[0]
		} else {
			target = file.HDUs[0]
		}
	}
	excluded, repaired = diagnosticDQMasks(target, file, inst)
	return excluded, repaired, nil
}

func excludeMaskedPixels(hdu fitsio.HDU, mask []bool) fitsio.HDU {
	if len(mask) != len(hdu.Data.Pixels) {
		return hdu
	}
	data := hdu.Data
	pixels := make([]float32, len(data.Pixels))
	copy(pixels, data.Pixels)
	for i, bad := range mask {
		if bad {
			pixels[i] = float32(math.NaN())
		}
	}
	hdu.Data = fitsio.ImageData{Width: data.Width, Height: data.Height, Pixels: pixels}
	return hdu
}

func dqEdgeNoDataMask(mask []bool, width, height int, flaggedFraction float64) []bool {
	if width <= 0 || height <= 0 || len(mask) < width*height {
		return nil
	}
	if flaggedFraction <= 0 || flaggedFraction > 1 {
		flaggedFraction = 0.75
	}
	edge := make([]bool, width*height)
	any := false
	markRow := func(y int) {
		for x := 0; x < width; x++ {
			edge[y*width+x] = true
		}
		any = true
	}
	markCol := func(x int) {
		for y := 0; y < height; y++ {
			edge[y*width+x] = true
		}
		any = true
	}
	for y := 0; y < height; y++ {
		count := 0
		for x := 0; x < width; x++ {
			if mask[y*width+x] {
				count++
			}
		}
		if float64(count)/float64(width) >= flaggedFraction {
			markRow(y)
		}
	}
	for x := 0; x < width; x++ {
		count := 0
		for y := 0; y < height; y++ {
			if mask[y*width+x] {
				count++
			}
		}
		if float64(count)/float64(height) >= flaggedFraction {
			markCol(x)
		}
	}
	if !any {
		return nil
	}
	return edge
}

func matchingDQHDU(file *fitsio.File, sci fitsio.HDU) *fitsio.HDU {
	sciExtver := fitsio.HeaderString(sci.Header, "EXTVER")
	var sizeMatch *fitsio.HDU
	for i := range file.HDUs {
		hdu := &file.HDUs[i]
		if hdu.ExtName != "DQ" {
			continue
		}
		if sciExtver != "" && sciExtver == fitsio.HeaderString(hdu.Header, "EXTVER") {
			if hdu.Data.Width == sci.Data.Width && hdu.Data.Height == sci.Data.Height {
				return hdu
			}
		}
		if sciExtver == "" && sizeMatch == nil && hdu.Data.Width == sci.Data.Width && hdu.Data.Height == sci.Data.Height {
			sizeMatch = hdu
		}
	}
	return sizeMatch
}
