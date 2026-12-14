package astroio

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gofitsv3/internal/asdfio"

	"gopkg.in/yaml.v3"
)

// ASDFDecoder adapts the supported JWST ImageModel ASDF profile.
type ASDFDecoder struct{}

func (ASDFDecoder) Name() string { return "ASDF" }

func (ASDFDecoder) Probe(path string) (bool, error) {
	return probeMagicOrExtension(path, []byte("#ASDF"), ".asdf")
}

func (ASDFDecoder) Open(ctx context.Context, path string) (Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, err := asdfio.Open(path)
	if err != nil {
		return nil, err
	}
	var native PixelToICRS
	var profile string
	if p, ok := jwstGWCSProfile(d.Model); ok {
		if compiled, compileErr := d.CompileNativeGWCS(p); compileErr == nil {
			native, profile = compiled, string(p)
		}
	}
	return &asdfSource{document: d, nativeGWCS: native, nativeProfile: profile}, nil
}

type asdfSource struct {
	document      *asdfio.Document
	nativeGWCS    PixelToICRS
	nativeProfile string
	// pixelsOnly marks a source made by ASDFPixelSource: its document has no
	// YAML tree, so only plane reads are supported.
	pixelsOnly bool
}

// ASDFPixelSource returns a Source that serves only the pixel planes of an
// opened ASDF source, without the parsed YAML tree, so it is cheap to keep for
// repeated loads of the same file. Block checksums verified through either
// source are not verified again. Its Metadata method returns an error; take
// the metadata from src first. ok is false when src is not an ASDF source.
func ASDFPixelSource(src Source) (pixels Source, ok bool) {
	s, isASDF := src.(*asdfSource)
	if !isASDF {
		return nil, false
	}
	return &asdfSource{document: s.document.PixelIndex(), nativeGWCS: s.nativeGWCS, nativeProfile: s.nativeProfile, pixelsOnly: true}, true
}

func (s *asdfSource) Metadata(ctx context.Context) (Metadata, error) {
	if s.pixelsOnly {
		return Metadata{}, fmt.Errorf("ASDF pixel source for %s carries no metadata", s.document.Path)
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, err
	}
	m := Metadata{Format: "ASDF", Path: s.document.Path, Cards: map[string]string{}, NativeGWCS: s.nativeGWCS, NativeGWCSProfile: s.nativeProfile}
	roles := make([]string, 0, len(s.document.Arrays))
	for role := range s.document.Arrays {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	for _, role := range roles {
		a := s.document.Arrays[role]
		kind := "science"
		if role == "dq" {
			kind = "dq"
		} else if role != "data" {
			kind = "uncertainty"
		}
		m.Planes = append(m.Planes, PlaneInfo{ID: asdfPlaneID(role), Name: role, Kind: kind, Width: int(a.Shape[1]), Height: int(a.Shape[0])})
	}
	// Expose only the supported JWST metadata surface. In particular, do not
	// flatten arbitrary nested GWCS/schema values into pseudo-FITS cards.
	if s.document.Roman {
		collectRomanCards(s.document.Model, m.Cards)
		if s.nativeGWCS != nil {
			if data, ok := s.document.Arrays["data"]; ok {
				if err := linearWCSCards(s.nativeGWCS, int(data.Shape[1]), int(data.Shape[0]), m.Cards); err != nil {
					return Metadata{}, fmt.Errorf("Roman WCS approximation: %w", err)
				}
			}
		}
	} else {
		collectJWSTCards(s.document.Model, m.Cards)
	}
	if s.nativeGWCS != nil {
		m.Cards["GWCSMODEL"] = nativeGWCSModelMarker(s.nativeProfile)
		m.Cards["GWCSPROFILE"] = s.nativeProfile
	}
	return m, nil
}

func collectJWSTCards(root *yaml.Node, cards map[string]string) {
	meta := mappingValue(root, "meta")
	wcs := mappingValue(meta, "wcsinfo")
	instrument := mappingValue(meta, "instrument")
	for _, key := range []string{"crpix1", "crpix2", "crval1", "crval2", "cdelt1", "cdelt2", "pc1_1", "pc1_2", "pc2_1", "pc2_2", "cd1_1", "cd1_2", "cd2_1", "cd2_2", "ctype1", "ctype2"} {
		if value := mappingScalar(wcs, key); value != "" {
			cards[strings.ToUpper(key)] = value
		}
	}
	// Native admission and its marker are set by Metadata only after the
	// registered compiler has accepted the complete graph. ASDF permits
	// arbitrary GWCS models, which must remain Examine-only.
	// These are ordinary JWST ImageModel metadata used for labels and units,
	// not a general recursive metadata export.
	for _, key := range []string{"filter", "pupil", "instrume", "detector", "exptime", "date-obs", "bunit"} {
		value := mappingScalar(meta, key)
		if value == "" {
			value = mappingScalar(instrument, key)
		}
		if value == "" && key == "instrume" {
			value = mappingScalar(instrument, "name")
		}
		if value == "" {
			value = mappingScalar(mappingValue(meta, "exposure"), key)
		}
		if value == "" {
			value = mappingScalar(mappingValue(meta, "observation"), key)
		}
		if value != "" {
			cards[strings.ToUpper(key)] = value
		}
	}
}

// collectRomanCards maps the Roman WFI wfi_image metadata used for grouping,
// labels and units onto FITS-style cards. Data are DN/s; PHOTMJSR is the
// per-detector DN/s to MJy/sr factor (meta.photometry.conversion_megajanskys).
func collectRomanCards(model *yaml.Node, cards map[string]string) {
	meta := mappingValue(model, "meta")
	instrument := mappingValue(meta, "instrument")
	exposure := mappingValue(meta, "exposure")
	set := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			cards[key] = value
		}
	}
	set("TELESCOP", mappingScalar(meta, "telescope"))
	set("INSTRUME", mappingScalar(instrument, "name"))
	set("DETECTOR", mappingScalar(instrument, "detector"))
	set("FILTER", mappingScalar(instrument, "optical_element"))
	set("EXPTIME", mappingScalar(exposure, "exposure_time"))
	set("DATE-OBS", romanTimeValue(mappingValue(exposure, "start_time")))
	set("PROGRAM", mappingScalar(mappingValue(meta, "observation"), "program"))
	set("PHOTMJSR", mappingScalar(mappingValue(meta, "photometry"), "conversion_megajanskys"))
	// Boresight (V1 axis) pointing: one value per exposure whatever the
	// detector, so exposures can be ordered by pointing even when they do not
	// share a detector.
	pointing := mappingValue(meta, "pointing")
	set("RA_V1", mappingScalar(pointing, "ra_v1"))
	set("DEC_V1", mappingScalar(pointing, "dec_v1"))
	cards["BUNIT"] = "'DN/s'" // quoted: an unquoted "/" starts a FITS comment
}

// linearWCSCards writes a TAN linear approximation (CRPIX at the detector
// centre, CRVAL its ICRS position, CD from central differences) of a native
// GWCS. Roman meta.wcsinfo has no CRPIX/CRVAL/CD; Mosaic uses these cards only
// to define the output grid and plate scale, while every pixel is still mapped
// through the native evaluator.
func linearWCSCards(native PixelToICRS, width, height int, cards map[string]string) error {
	if width < 3 || height < 3 {
		return fmt.Errorf("image %dx%d is too small", width, height)
	}
	cx, cy := float64(width-1)/2, float64(height-1)/2
	ra0, dec0, err := native.PixelToICRS(cx, cy)
	if err != nil {
		return err
	}
	const step = 8.0
	offset := func(x, y float64) (xi, eta float64, err error) {
		ra, dec, err := native.PixelToICRS(x, y)
		if err != nil {
			return 0, 0, err
		}
		dra := math.Remainder(ra-ra0, 360)
		return dra * math.Cos(dec0*math.Pi/180), dec - dec0, nil
	}
	xiP, etaP, err := offset(cx+step, cy)
	if err != nil {
		return err
	}
	xiM, etaM, err := offset(cx-step, cy)
	if err != nil {
		return err
	}
	xiU, etaU, err := offset(cx, cy+step)
	if err != nil {
		return err
	}
	xiD, etaD, err := offset(cx, cy-step)
	if err != nil {
		return err
	}
	cd := [4]float64{(xiP - xiM) / (2 * step), (xiU - xiD) / (2 * step), (etaP - etaM) / (2 * step), (etaU - etaD) / (2 * step)}
	if math.Abs(cd[0]*cd[3]-cd[1]*cd[2]) < 1e-20 {
		return fmt.Errorf("singular CD matrix")
	}
	format := func(v float64) string { return strconv.FormatFloat(v, 'g', 17, 64) }
	cards["CTYPE1"], cards["CTYPE2"] = "RA---TAN", "DEC--TAN"
	cards["CRPIX1"], cards["CRPIX2"] = format(cx+1), format(cy+1)
	cards["CRVAL1"], cards["CRVAL2"] = format(ra0), format(dec0)
	cards["CD1_1"], cards["CD1_2"] = format(cd[0]), format(cd[1])
	cards["CD2_1"], cards["CD2_2"] = format(cd[2]), format(cd[3])
	return nil
}

// romanTimeValue reads an astropy !time/time node, written either as a tagged
// scalar or as a mapping with a "value" key.
func romanTimeValue(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind == yaml.ScalarNode {
		return n.Value
	}
	return mappingScalar(n, "value")
}

func nativeGWCSModelMarker(profile string) string {
	if profile == string(asdfio.ProfileMIRIMIRIMAGE) {
		return "MIRI_NATIVE_GWCS"
	}
	if profile == string(asdfio.ProfileNIRCamModuleB) {
		return "NIRCAM_NATIVE_GWCS"
	}
	if profile == string(asdfio.ProfileRomanWFI) {
		return "ROMAN_NATIVE_GWCS"
	}
	return ""
}

func jwstGWCSProfile(root *yaml.Node) (asdfio.GWCSProfile, bool) {
	meta := mappingValue(root, "meta")
	if meta == nil {
		meta = root
	}
	instrumentNode := mappingValue(meta, "instrument")
	instrument := mappingScalar(instrumentNode, "name")
	detector := mappingScalar(instrumentNode, "detector")
	module := mappingScalar(instrumentNode, "module")
	if strings.EqualFold(instrument, "WFI") && strings.EqualFold(mappingScalar(meta, "telescope"), "ROMAN") && asdfio.IsRomanWFIDetector(detector) {
		return asdfio.ProfileRomanWFI, true
	}
	if strings.EqualFold(instrument, "MIRI") && strings.EqualFold(detector, "MIRIMAGE") {
		return asdfio.ProfileMIRIMIRIMAGE, true
	}
	if strings.EqualFold(instrument, "NIRCAM") && strings.EqualFold(module, "B") {
		switch strings.ToUpper(detector) {
		case "NRCB1", "NRCB2", "NRCB3", "NRCB4", "NRCBLONG":
			return asdfio.ProfileNIRCamModuleB, true
		}
	}
	return "", false
}

func collectMappingScalars(n *yaml.Node, cards map[string]string) {
	if n == nil || n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if value.Kind == yaml.ScalarNode && value.Value != "" {
			cards[strings.ToUpper(key.Value)] = value.Value
		}
	}
}

func mappingValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if strings.EqualFold(n.Content[i].Value, key) {
			return n.Content[i+1]
		}
	}
	return nil
}

func mappingScalar(n *yaml.Node, key string) string {
	v := mappingValue(n, key)
	if v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

func collectScalarCards(n *yaml.Node, cards map[string]string) {
	if n == nil {
		return
	}
	if n.Kind == yaml.DocumentNode || n.Kind == yaml.SequenceNode {
		for _, child := range n.Content {
			collectScalarCards(child, cards)
		}
		return
	}
	if n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if value.Kind == yaml.ScalarNode && value.Value != "" {
			cards[strings.ToUpper(key.Value)] = value.Value
			continue
		}
		collectScalarCards(value, cards)
	}
}

func (s *asdfSource) ReadPlane(ctx context.Context, id PlaneID, options ReadOptions) (Plane, error) {
	role, err := parseASDFPlaneID(id)
	if err != nil {
		return Plane{}, err
	}
	if options.ExactIntegerDQ && role != "dq" {
		return Plane{}, fmt.Errorf("exact integer DQ requested for non-DQ plane %q", id)
	}
	a, ok := s.document.Arrays[role]
	if !ok {
		return Plane{}, fmt.Errorf("ASDF array %q is unavailable", role)
	}
	p := Plane{ID: id, Name: role, Kind: asdfKind(role), Width: int(a.Shape[1]), Height: int(a.Shape[0]), Data: make([]float32, int(a.Shape[0]*a.Shape[1]))}
	if role == "dq" && options.ExactIntegerDQ {
		p.ExactDQ = make([]uint32, len(p.Data))
	}
	err = s.document.StreamArray(ctx, role, func(y int, values []float32, dqs []uint32) error {
		start := y * p.Width
		if role == "dq" {
			for i, v := range dqs {
				p.Data[start+i] = float32(v)
				if options.ExactIntegerDQ {
					p.ExactDQ[start+i] = v
				}
			}
		} else {
			copy(p.Data[start:], values)
		}
		return nil
	})
	if err != nil {
		return Plane{}, err
	}
	return p, nil
}

func (s *asdfSource) StreamPlane(ctx context.Context, id PlaneID, options ReadOptions, writer RowWriter) error {
	if writer == nil {
		return fmt.Errorf("row writer is required")
	}
	role, err := parseASDFPlaneID(id)
	if err != nil {
		return err
	}
	if options.ExactIntegerDQ && role != "dq" {
		return fmt.Errorf("exact integer DQ requested for non-DQ plane %q", id)
	}
	return s.document.StreamArray(ctx, role, func(y int, values []float32, dqs []uint32) error {
		row := Row{Y: y, Float32: values}
		if role == "dq" {
			if options.ExactIntegerDQ {
				row.ExactDQ = dqs
			} else {
				row.Float32 = make([]float32, len(dqs))
				for i, v := range dqs {
					row.Float32[i] = float32(v)
				}
			}
		}
		return writer.WriteRow(ctx, row)
	})
}

func asdfKind(role string) string {
	if role == "dq" {
		return "dq"
	}
	if role == "data" {
		return "science"
	}
	return "uncertainty"
}
func asdfPlaneID(role string) PlaneID { return PlaneID("asdf:" + role) }
func parseASDFPlaneID(id PlaneID) (string, error) {
	const prefix = "asdf:"
	role := strings.TrimPrefix(string(id), prefix)
	if role == string(id) || filepath.Ext(role) != "" {
		return "", fmt.Errorf("invalid ASDF plane ID %q", id)
	}
	if _, ok := map[string]bool{"data": true, "dq": true, "err": true, "var_flat": true, "var_poisson": true, "var_rnoise": true}[role]; !ok {
		return "", fmt.Errorf("invalid ASDF plane ID %q", id)
	}
	return role, nil
}
