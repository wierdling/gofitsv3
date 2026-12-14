package asdfio

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// PixelToICRS is the format-independent native sky mapper used by Mosaic.
// Coordinates are zero-based detector pixels and ICRS longitude/latitude in
// degrees. Implementations are immutable and safe for concurrent calls.
type PixelToICRS interface {
	PixelToICRS(x, y float64) (ra, dec float64, err error)
}

// GWCSProfile identifies a registered native instrument model. Profiles are
// deliberately explicit: an unknown telescope/instrument must not silently
// acquire a placement approximation.
type GWCSProfile string

const (
	ProfileMIRIMIRIMAGE  GWCSProfile = "MIRI/MIRIMAGE"
	ProfileNIRCamModuleB GWCSProfile = "NIRCam/module-B"
	// ProfileRomanWFI is the Roman WFI Level-2 imaging graph: detector ->
	// v2v3 -> v2v3vacorr -> v2v3corr (TweakReg tangent-plane correction) ->
	// world, for any of the 18 detectors WFI01..WFI18.
	ProfileRomanWFI GWCSProfile = "Roman/WFI"
)

// registeredFrames lists the gwcs step frame names of a registered profile in
// order; the last step is the world frame and carries no transform.
func registeredFrames(profile GWCSProfile) []string {
	if profile == ProfileRomanWFI {
		return []string{"detector", "v2v3", "v2v3vacorr", "v2v3corr", "world"}
	}
	return []string{"detector", "v2v3", "v2v3vacorr", "world"}
}

// IsRomanWFIDetector reports whether name is one of the 18 WFI detectors.
func IsRomanWFIDetector(name string) bool {
	name = strings.ToUpper(strings.TrimSpace(name))
	if len(name) != 5 || !strings.HasPrefix(name, "WFI") {
		return false
	}
	n := int(name[3]-'0')*10 + int(name[4]-'0')
	return name[3] >= '0' && name[3] <= '9' && name[4] >= '0' && name[4] <= '9' && n >= 1 && n <= 18
}

// NativeGWCS is a compiled, immutable evaluator for a registered calibrated
// detector-to-ICRS model. The profile is retained for admission and auditing.
type NativeGWCS struct {
	root    *gwcsModel
	Profile GWCSProfile
}

// MIRIGWCS is retained as a source-compatible name for existing callers.
type MIRIGWCS = NativeGWCS

func (m *MIRIGWCS) PixelToICRS(x, y float64) (float64, float64, error) {
	if m == nil || m.root == nil {
		return 0, 0, fmt.Errorf("nil native GWCS")
	}
	a := evalArenaPool.Get().(*evalArena)
	defer evalArenaPool.Put(a)
	a.buf = a.buf[:0]
	in := a.alloc(2)
	in[0], in[1] = x, y
	v, err := m.root.evalIn(a, in)
	if err != nil {
		return 0, 0, err
	}
	if len(v) != 2 || !finite(v[0]) || !finite(v[1]) {
		return 0, 0, fmt.Errorf("native GWCS produced non-finite ICRS coordinates")
	}
	return v[0], v[1], nil
}

// CompileMIRIGWCS validates and compiles the four-step MIRI detector GWCS.
// Unknown model tags are rejected deliberately; silently approximating an
// unrecognised model would produce scientifically invalid mosaics.
func (d *Document) CompileMIRIGWCS() (*MIRIGWCS, error) {
	return d.CompileNativeGWCS(ProfileMIRIMIRIMAGE)
}

// CompileNativeGWCS validates and compiles a registered imaging graph. MIRI
// and NIRCam calibrated ImageModel products share the four-step detector ->
// v2v3 -> v2v3vacorr -> world shape; Roman WFI adds a v2v3corr step.
func (d *Document) CompileNativeGWCS(profile GWCSProfile) (*NativeGWCS, error) {
	if profile != ProfileMIRIMIRIMAGE && profile != ProfileNIRCamModuleB && profile != ProfileRomanWFI {
		return nil, fmt.Errorf("unsupported native GWCS profile %q", profile)
	}
	if err := validateRegisteredGWCSGraph(d.modelNode(), profile); err != nil {
		return nil, err
	}
	meta := mappingValue(d.modelNode(), "meta")
	wcs := mappingValue(meta, "wcs")
	steps := mappingValue(wcs, "steps")
	want := registeredFrames(profile)
	if steps == nil || steps.Kind != yaml.SequenceNode || len(steps.Content) != len(want) {
		return nil, fmt.Errorf("unsupported native GWCS: expected %d steps", len(want))
	}
	models := make([]*gwcsModel, 0, len(want)-1)
	for i, step := range steps.Content {
		frame := mappingValue(mappingValue(step, "frame"), "name")
		if frame == nil || !strings.EqualFold(frame.Value, want[i]) {
			return nil, fmt.Errorf("unsupported native GWCS: step %d frame is not %s", i, want[i])
		}
		n := mappingValue(step, "transform")
		if i == len(want)-1 {
			if n != nil && !(n.Kind == yaml.ScalarNode && n.Value == "null") {
				return nil, fmt.Errorf("unsupported native GWCS: world step has a transform")
			}
			continue
		}
		model, err := compileGWCSNode(d, n)
		if err != nil {
			return nil, fmt.Errorf("native GWCS step %d: %w", i, err)
		}
		models = append(models, model)
	}
	return &NativeGWCS{root: &gwcsModel{kind: "pipeline", children: models}, Profile: profile}, nil
}

// validateRegisteredGWCSGraph is the admission boundary for native models.
// Keep this policy in asdfio so every caller of CompileNativeGWCS gets the
// same strict registration, including callers that do not use astroio.
func validateRegisteredGWCSGraph(root *yaml.Node, profile GWCSProfile) error {
	meta := mappingValue(root, "meta")
	instrument := mappingValue(meta, "instrument")
	name := mappingScalar(instrument, "name")
	detector := mappingScalar(instrument, "detector")
	module := mappingScalar(instrument, "module")
	switch profile {
	case ProfileMIRIMIRIMAGE:
		if !strings.EqualFold(name, "MIRI") || !strings.EqualFold(detector, "MIRIMAGE") {
			return fmt.Errorf("unsupported native GWCS %s profile: instrument metadata mismatch", profile)
		}
	case ProfileNIRCamModuleB:
		if !strings.EqualFold(name, "NIRCAM") || !strings.EqualFold(module, "B") {
			return fmt.Errorf("unsupported native GWCS %s profile: instrument metadata mismatch", profile)
		}
		switch strings.ToUpper(detector) {
		case "NRCB1", "NRCB2", "NRCB3", "NRCB4", "NRCBLONG":
		default:
			return fmt.Errorf("unsupported native GWCS %s profile: detector metadata mismatch", profile)
		}
	case ProfileRomanWFI:
		if !strings.EqualFold(name, "WFI") || !IsRomanWFIDetector(detector) {
			return fmt.Errorf("unsupported native GWCS %s profile: instrument metadata mismatch", profile)
		}
	}
	wcs := mappingValue(meta, "wcs")
	steps := mappingValue(wcs, "steps")
	want := registeredFrames(profile)
	if steps == nil || steps.Kind != yaml.SequenceNode || len(steps.Content) != len(want) {
		return fmt.Errorf("unsupported native GWCS: expected %d registered steps", len(want))
	}
	for i, step := range steps.Content {
		frame := mappingValue(mappingValue(step, "frame"), "name")
		if frame == nil || !strings.EqualFold(frame.Value, want[i]) {
			return fmt.Errorf("unsupported native GWCS: step %d frame is not %s", i, want[i])
		}
		transform := mappingValue(step, "transform")
		if i == len(want)-1 {
			if transform != nil && !(transform.Kind == yaml.ScalarNode && strings.EqualFold(transform.Value, "null")) {
				return fmt.Errorf("unsupported native GWCS: world step has a transform")
			}
			continue
		}
		if transform == nil || !strings.Contains(transform.Tag, "transform/compose-") {
			return fmt.Errorf("unsupported native GWCS: step %d is not a composed registered transform", i)
		}
	}
	// These operations distinguish the registered calibrated detector graph
	// from a simplified four-step graph that happens to use the same frames.
	var tags []string
	collectGWCSNodeTags(wcs, &tags)
	markers := []string{"transform/concatenate-", "transform/polynomial-", "transform/remap_axes-", "transform/scale-", "transform/shift-", "spherical_cartesian-", "rotate_sequence_3d-"}
	if profile == ProfileRomanWFI {
		markers = append(markers, "transform/affine-")
	}
	for _, marker := range markers {
		found := false
		for _, tag := range tags {
			if strings.Contains(tag, marker) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("unsupported native GWCS %s profile: missing %s operation", profile, marker)
		}
	}
	return nil
}

func collectGWCSNodeTags(n *yaml.Node, tags *[]string) {
	n = resolveAlias(n)
	if n == nil {
		return
	}
	if n.Tag != "" {
		*tags = append(*tags, n.Tag)
	}
	for _, child := range n.Content {
		collectGWCSNodeTags(child, tags)
	}
}

type gwcsModel struct {
	kind           string
	children       []*gwcsModel
	coeff          []float64
	domain, window []float64
	factor, offset float64
	mapping        []int
	angles         []float64
	axes           string
	transformType  string
	// nIn is the serialized input count ("inputs" list), or 0 when absent.
	// concatenate routes each child its own nIn-wide slice of the inputs.
	nIn int
	// matrix holds an affine transform (row-major 2x2, with translation) or
	// the folded rotation sequence (row-major 3x3).
	matrix, translation []float64
	// value is the output of a constant transform.
	value float64
	// wrapLon is the cartesian_to_spherical longitude wrap (180 or 360).
	wrapLon float64
}

func compileGWCSNode(d *Document, n *yaml.Node) (*gwcsModel, error) {
	n = resolveAlias(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("missing transform")
	}
	kind := strings.ToLower(n.Tag)
	model := &gwcsModel{}
	if in := mappingValue(n, "inputs"); in != nil && in.Kind == yaml.SequenceNode {
		model.nIn = len(in.Content)
	}
	switch {
	case strings.Contains(kind, "transform/compose-"):
		model.kind = "compose"
		seq := mappingValue(n, "forward")
		if seq == nil || seq.Kind != yaml.SequenceNode || len(seq.Content) == 0 {
			return nil, fmt.Errorf("compose transform has no forward models")
		}
		for _, child := range seq.Content {
			c, err := compileGWCSNode(d, child)
			if err != nil {
				return nil, err
			}
			model.children = append(model.children, c)
		}
	case strings.Contains(kind, "transform/concatenate-"):
		model.kind = "concatenate"
		seq := mappingValue(n, "forward")
		if seq == nil || seq.Kind != yaml.SequenceNode || len(seq.Content) == 0 {
			return nil, fmt.Errorf("concatenate transform has no forward models")
		}
		for _, child := range seq.Content {
			c, err := compileGWCSNode(d, child)
			if err != nil {
				return nil, err
			}
			model.children = append(model.children, c)
		}
	case strings.Contains(kind, "transform/polynomial-"):
		model.kind = "polynomial"
		c := mappingValue(n, "coefficients")
		if c == nil {
			return nil, fmt.Errorf("polynomial transform has no coefficients")
		}
		var err error
		model.coeff, err = d.readFloat64Array(c, 0)
		if err != nil {
			return nil, err
		}
		model.domain = scalarList(mappingValue(n, "domain"))
		model.window = scalarList(mappingValue(n, "window"))
		if len(model.domain) == 0 || len(model.window) == 0 {
			return nil, fmt.Errorf("polynomial transform has no domain/window")
		}
	case strings.Contains(kind, "transform/identity-"):
		model.kind = "identity"
	case strings.Contains(kind, "transform/remap_axes-"):
		model.kind = "remap"
		v := mappingValue(n, "mapping")
		if v == nil || v.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("remap_axes transform has no mapping")
		}
		for _, x := range v.Content {
			var i int
			if _, err := fmt.Sscan(x.Value, &i); err != nil || i < 0 {
				return nil, fmt.Errorf("invalid remap_axes mapping")
			}
			model.mapping = append(model.mapping, i)
		}
	case strings.Contains(kind, "transform/scale-"):
		model.kind = "scale"
		if _, err := fmt.Sscan(mappingScalar(n, "factor"), &model.factor); err != nil || !finite(model.factor) {
			return nil, fmt.Errorf("invalid scale factor")
		}
	case strings.Contains(kind, "transform/shift-"):
		model.kind = "shift"
		if _, err := fmt.Sscan(mappingScalar(n, "offset"), &model.offset); err != nil || !finite(model.offset) {
			return nil, fmt.Errorf("invalid shift offset")
		}
	case strings.Contains(kind, "spherical_cartesian-"):
		model.kind = "spherical"
		model.transformType = strings.ToLower(mappingScalar(n, "transform_type"))
		if model.transformType != "spherical_to_cartesian" && model.transformType != "cartesian_to_spherical" {
			return nil, fmt.Errorf("unsupported spherical transform type %q", model.transformType)
		}
		model.wrapLon = 360
		if w := mappingScalar(n, "wrap_lon_at"); w != "" {
			if _, err := fmt.Sscan(w, &model.wrapLon); err != nil || (model.wrapLon != 180 && model.wrapLon != 360) {
				return nil, fmt.Errorf("unsupported wrap_lon_at %q", w)
			}
		}
	case strings.Contains(kind, "rotate_sequence_3d-"):
		model.kind = "rotate"
		model.axes = mappingScalar(n, "axes_order")
		model.angles = scalarList(mappingValue(n, "angles"))
		if len(model.axes) != len(model.angles) {
			return nil, fmt.Errorf("rotation axes/angles mismatch")
		}
		// Fold the rotation sequence into one 3x3 matrix once, so evaluation
		// per pixel is a matrix product instead of repeated trigonometry.
		model.matrix = make([]float64, 9)
		for col := 0; col < 3; col++ {
			basis := []float64{0, 0, 0}
			basis[col] = 1
			r := rotate(basis, model.angles, model.axes)
			for row := 0; row < 3; row++ {
				model.matrix[row*3+col] = r[row]
			}
		}
	case strings.Contains(kind, "transform/affine-"):
		model.kind = "affine"
		var err error
		if model.matrix, err = d.readFloat64Array(mappingValue(n, "matrix"), 4); err != nil {
			return nil, fmt.Errorf("affine matrix: %w", err)
		}
		if model.translation, err = d.readFloat64Array(mappingValue(n, "translation"), 2); err != nil {
			return nil, fmt.Errorf("affine translation: %w", err)
		}
	case strings.Contains(kind, "transform/divide-"):
		model.kind = "divide"
		seq := mappingValue(n, "forward")
		if seq == nil || seq.Kind != yaml.SequenceNode || len(seq.Content) != 2 {
			return nil, fmt.Errorf("divide transform needs exactly two forward models")
		}
		for _, child := range seq.Content {
			c, err := compileGWCSNode(d, child)
			if err != nil {
				return nil, err
			}
			model.children = append(model.children, c)
		}
	case strings.Contains(kind, "transform/constant-"):
		model.kind = "constant"
		if dims := mappingScalar(n, "dimensions"); dims != "" && dims != "1" {
			return nil, fmt.Errorf("unsupported constant dimensions %q", dims)
		}
		if _, err := fmt.Sscan(mappingScalar(n, "value"), &model.value); err != nil || !finite(model.value) {
			return nil, fmt.Errorf("invalid constant value")
		}
	default:
		return nil, fmt.Errorf("unsupported transform tag %q", n.Tag)
	}
	return model, nil
}

// readFloat64Array reads a float64 ndarray stored in a (possibly lz4
// compressed) block, such as polynomial coefficients or an affine matrix. When
// want > 0 the element count must equal it.
func (d *Document) readFloat64Array(n *yaml.Node, want int64) ([]float64, error) {
	n = resolveAlias(n)
	if n == nil || n.Kind != yaml.MappingNode || !strings.Contains(n.Tag, "ndarray") {
		return nil, fmt.Errorf("coefficient is not an ndarray")
	}
	if inline := mappingValue(n, "data"); inline != nil {
		return readInlineFloat64Array(n, inline, want)
	}
	var source int
	var count int64
	var dtype, order string
	var shape []int64
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i].Value, n.Content[i+1]
		switch k {
		case "source":
			if _, e := fmt.Sscan(v.Value, &source); e != nil {
				return nil, e
			}
		case "datatype":
			dtype = v.Value
		case "byteorder":
			order = v.Value
		case "shape":
			for _, x := range v.Content {
				var z int64
				if _, e := fmt.Sscan(x.Value, &z); e != nil || z <= 0 {
					return nil, fmt.Errorf("invalid coefficient shape")
				}
				shape = append(shape, z)
			}
		}
	}
	if dtype != "float64" || (order != "little" && order != "big" && order != "=") || len(shape) == 0 || source < 0 || source >= len(d.Blocks) {
		return nil, fmt.Errorf("unsupported coefficient descriptor")
	}
	count = 1
	for _, z := range shape {
		// Bound by MaxInt64/8 so the byte size count*8 cannot wrap.
		if z > math.MaxInt64/8/count {
			return nil, fmt.Errorf("coefficient shape too large")
		}
		count *= z
	}
	if want > 0 && count != want {
		return nil, fmt.Errorf("array has %d elements, need %d", count, want)
	}
	b := d.Blocks[source]
	if b.DataSize != count*8 {
		return nil, fmt.Errorf("coefficient block %d has wrong size", source)
	}
	f, err := osOpen(d.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	payload := newPayloadReader(f, b)
	raw := make([]byte, b.DataSize)
	if _, err = io.ReadFull(payload, raw); err != nil {
		return nil, unexpected(err)
	}
	if err := payload.finish(); err != nil {
		return nil, err
	}
	out := make([]float64, int(count))
	var bo binary.ByteOrder = binary.LittleEndian
	if order == "big" {
		bo = binary.BigEndian
	}
	for i := range out {
		out[i] = math.Float64frombits(bo.Uint64(raw[i*8:]))
		if !finite(out[i]) {
			return nil, fmt.Errorf("coefficient contains non-finite value")
		}
	}
	return out, nil
}

// readInlineFloat64Array reads an ndarray whose values are written inline as
// nested YAML sequences ("data: [[...], ...]"), as newer Roman calibration
// files do for small polynomial coefficient arrays. Values are flattened in
// row-major order, matching the C-order layout of block-backed arrays. Nesting
// must be rectangular and agree with "shape" when one is declared.
func readInlineFloat64Array(n, data *yaml.Node, want int64) ([]float64, error) {
	if dtype := mappingScalar(n, "datatype"); dtype != "" && dtype != "float64" {
		return nil, fmt.Errorf("unsupported inline coefficient datatype %q", dtype)
	}
	var out []float64
	var shape []int64
	var walk func(v *yaml.Node, depth int) error
	walk = func(v *yaml.Node, depth int) error {
		v = resolveAlias(v)
		if v == nil {
			return fmt.Errorf("invalid inline coefficient array")
		}
		if v.Kind == yaml.ScalarNode {
			if depth != len(shape) {
				return fmt.Errorf("inline coefficient array is not rectangular")
			}
			x, err := strconv.ParseFloat(strings.TrimSpace(v.Value), 64)
			if err != nil || !finite(x) {
				return fmt.Errorf("invalid inline coefficient value %q", v.Value)
			}
			out = append(out, x)
			return nil
		}
		if v.Kind != yaml.SequenceNode || len(v.Content) == 0 {
			return fmt.Errorf("invalid inline coefficient array")
		}
		if depth == len(shape) {
			if len(out) > 0 {
				// A scalar was already seen at a shallower depth.
				return fmt.Errorf("inline coefficient array is not rectangular")
			}
			shape = append(shape, int64(len(v.Content)))
		} else if depth > len(shape) || shape[depth] != int64(len(v.Content)) {
			return fmt.Errorf("inline coefficient array is not rectangular")
		}
		for _, c := range v.Content {
			if err := walk(c, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(data, 0); err != nil {
		return nil, err
	}
	if declared := mappingValue(n, "shape"); declared != nil {
		if len(declared.Content) != len(shape) {
			return nil, fmt.Errorf("inline coefficient shape does not match data")
		}
		for i, x := range declared.Content {
			if strings.TrimSpace(x.Value) != strconv.FormatInt(shape[i], 10) {
				return nil, fmt.Errorf("inline coefficient shape does not match data")
			}
		}
	}
	if want > 0 && int64(len(out)) != want {
		return nil, fmt.Errorf("array has %d elements, need %d", len(out), want)
	}
	return out, nil
}

// osOpen is a variable solely to keep coefficient I/O easy to replace in tests.
var osOpen = func(path string) (*os.File, error) { return os.Open(path) }

// evalArena is per-evaluation scratch space. Every node writes its outputs
// into the arena instead of allocating, so a pixel evaluation does not create
// garbage. Slices handed out stay valid if the arena has to grow.
type evalArena struct{ buf []float64 }

func (a *evalArena) alloc(n int) []float64 {
	if len(a.buf)+n > cap(a.buf) {
		a.buf = make([]float64, 0, max(2*cap(a.buf), n, 256))
	}
	start := len(a.buf)
	a.buf = a.buf[:start+n]
	return a.buf[start : start+n : start+n]
}

var evalArenaPool = sync.Pool{New: func() any { return &evalArena{buf: make([]float64, 0, 256)} }}

// eval evaluates the model with a pooled arena; the result is a fresh copy.
func (m *gwcsModel) eval(v []float64) ([]float64, error) {
	a := evalArenaPool.Get().(*evalArena)
	a.buf = a.buf[:0]
	out, err := m.evalIn(a, v)
	if err == nil {
		out = append([]float64(nil), out...)
	}
	evalArenaPool.Put(a)
	return out, err
}

func (m *gwcsModel) evalIn(a *evalArena, v []float64) ([]float64, error) {
	switch m.kind {
	case "pipeline", "compose":
		for _, c := range m.children {
			var err error
			v, err = c.evalIn(a, v)
			if err != nil {
				return nil, err
			}
		}
		return v, nil
	case "concatenate":
		if routed, ok, err := m.evalConcatenateByArity(a, v); ok || err != nil {
			return routed, err
		}
		out := a.alloc(len(m.children))
		for i, c := range m.children {
			args := v
			// GWCS concatenate models apply each child to its own contiguous
			// input tuple (the serialized input names are x0,y0,x1,y1...).
			// Preserve that tuple routing instead of letting every polynomial
			// accidentally consume the first two coordinates.
			if len(m.children) > 1 && len(v)%len(m.children) == 0 {
				width := len(v) / len(m.children)
				args = v[i*width : (i+1)*width]
			}
			x, err := c.evalIn(a, args)
			if err != nil {
				return nil, err
			}
			if len(x) == 0 {
				return nil, fmt.Errorf("transform returned no outputs")
			}
			out[i] = x[0]
		}
		return out, nil
	case "identity":
		out := a.alloc(len(v))
		copy(out, v)
		return out, nil
	case "remap":
		out := a.alloc(len(m.mapping))
		for i, j := range m.mapping {
			if j >= len(v) {
				return nil, fmt.Errorf("remap index out of range")
			}
			out[i] = v[j]
		}
		return out, nil
	case "scale":
		out := a.alloc(len(v))
		for i := range out {
			out[i] = v[i] * m.factor
		}
		return out, nil
	case "shift":
		out := a.alloc(len(v))
		for i := range out {
			out[i] = v[i] + m.offset
		}
		return out, nil
	case "polynomial":
		out := a.alloc(1)
		out[0] = evalPoly(m.coeff, m.domain, m.window, v)
		return out, nil
	case "spherical":
		if m.transformType == "spherical_to_cartesian" {
			if len(v) < 2 {
				return nil, fmt.Errorf("spherical_to_cartesian needs 2 inputs, got %d", len(v))
			}
			lon, lat := v[0]*math.Pi/180, v[1]*math.Pi/180
			sl, cl := math.Sincos(lat)
			so, co := math.Sincos(lon)
			out := a.alloc(3)
			out[0], out[1], out[2] = cl*co, cl*so, sl
			return out, nil
		}
		if len(v) < 3 {
			return nil, fmt.Errorf("cartesian_to_spherical needs 3 inputs, got %d", len(v))
		}
		r := math.Hypot(v[0], math.Hypot(v[1], v[2]))
		lon := math.Atan2(v[1], v[0]) * 180 / math.Pi
		if lon < 0 && m.wrapLon != 180 {
			lon += 360
		}
		out := a.alloc(2)
		out[0], out[1] = lon, math.Asin(v[2]/r)*180/math.Pi
		return out, nil
	case "rotate":
		if len(v) < 3 {
			out := a.alloc(len(v))
			copy(out, v)
			return out, nil
		}
		r := m.matrix
		out := a.alloc(3)
		out[0] = r[0]*v[0] + r[1]*v[1] + r[2]*v[2]
		out[1] = r[3]*v[0] + r[4]*v[1] + r[5]*v[2]
		out[2] = r[6]*v[0] + r[7]*v[1] + r[8]*v[2]
		return out, nil
	case "affine":
		if len(v) != 2 {
			return nil, fmt.Errorf("affine transform needs 2 inputs, got %d", len(v))
		}
		out := a.alloc(2)
		out[0] = m.matrix[0]*v[0] + m.matrix[1]*v[1] + m.translation[0]
		out[1] = m.matrix[2]*v[0] + m.matrix[3]*v[1] + m.translation[1]
		return out, nil
	case "divide":
		num, err := m.children[0].evalIn(a, v)
		if err != nil {
			return nil, err
		}
		den, err := m.children[1].evalIn(a, v)
		if err != nil {
			return nil, err
		}
		if len(num) != len(den) {
			return nil, fmt.Errorf("divide operands have %d and %d outputs", len(num), len(den))
		}
		out := a.alloc(len(num))
		for i := range num {
			out[i] = num[i] / den[i]
		}
		return out, nil
	case "constant":
		out := a.alloc(1)
		out[0] = m.value
		return out, nil
	}
	return nil, fmt.Errorf("unknown compiled transform %q", m.kind)
}

// evalConcatenateByArity applies each child to its own nIn-wide input slice and
// joins every child output, as astropy's "&" operator does. It applies only
// when every child declares its input count and the counts cover the inputs;
// otherwise ok is false and the caller keeps the legacy routing.
func (m *gwcsModel) evalConcatenateByArity(a *evalArena, v []float64) (out []float64, ok bool, err error) {
	total := 0
	for _, c := range m.children {
		if c.nIn <= 0 {
			return nil, false, nil
		}
		total += c.nIn
	}
	if total != len(v) {
		return nil, false, nil
	}
	var parts [8][]float64
	if len(m.children) > len(parts) {
		return nil, false, nil
	}
	n, start := 0, 0
	for i, c := range m.children {
		x, err := c.evalIn(a, v[start:start+c.nIn])
		if err != nil {
			return nil, true, err
		}
		if len(x) == 0 {
			return nil, true, fmt.Errorf("transform returned no outputs")
		}
		parts[i] = x
		n += len(x)
		start += c.nIn
	}
	out = a.alloc(n)
	k := 0
	for _, x := range parts[:len(m.children)] {
		k += copy(out[k:], x)
	}
	return out, true, nil
}

func evalPoly(c, d, w, v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	x := v[0]
	if len(d) >= 2 {
		x = (2*x - d[0] - d[1]) / (d[1] - d[0])
	}
	if len(c) == 2 {
		p := c[1]*x + c[0]
		if len(w) >= 2 {
			return (p+1)*(w[1]-w[0])/2 + w[0]
		}
		return p
	}
	y := 0.
	if len(v) > 1 {
		y = v[1]
	}
	if len(d) >= 4 {
		y = (2*y - d[2] - d[3]) / (d[3] - d[2])
	}
	p := 0.
	nx := int(math.Sqrt(float64(len(c))))
	// Accumulate powers instead of calling math.Pow: this runs for every
	// drizzled pixel corner, and Pow dominated the evaluation time.
	xp := 1.0
	for i := 0; i < nx; i++ {
		yp := 1.0
		for j := 0; j < nx && i*nx+j < len(c); j++ {
			p += c[i*nx+j] * xp * yp
			yp *= y
		}
		xp *= x
	}
	if len(w) >= 4 {
		return (p+1)*(w[1]-w[0])/2 + w[0]
	}
	return p
}

func rotate(v, a []float64, axes string) []float64 {
	out := append([]float64(nil), v...)
	for i, ax := range axes {
		if len(out) < 3 {
			break
		}
		// GWCS RotateSequence3D uses the passive-coordinate convention for
		// serialized angles. Our matrices are active rotations of the vector,
		// so the angle must be negated to represent the same transform.
		ang := -a[i] * math.Pi / 180
		c, s := math.Cos(ang), math.Sin(ang)
		x, y, z := out[0], out[1], out[2]
		switch ax {
		case 'x':
			out = []float64{x, c*y - s*z, s*y + c*z}
		case 'y':
			out = []float64{c*x + s*z, y, -s*x + c*z}
		case 'z':
			out = []float64{c*x - s*y, s*x + c*y, z}
		}
	}
	return out
}
func scalarList(n *yaml.Node) []float64 {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.SequenceNode {
		out := []float64{}
		for _, x := range n.Content {
			if x.Kind == yaml.SequenceNode {
				out = append(out, scalarList(x)...)
			} else {
				var v float64
				if _, e := fmt.Sscan(x.Value, &v); e != nil {
					return nil
				}
				out = append(out, v)
			}
		}
		return out
	}
	var v float64
	if _, e := fmt.Sscan(n.Value, &v); e != nil {
		return nil
	}
	return []float64{v}
}
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// modelNode returns the mapping holding "meta" and the arrays, falling back to
// the document root for Documents built without Parse.
func (d *Document) modelNode() *yaml.Node {
	if d.Model != nil {
		return d.Model
	}
	return d.Root
}

func mappingValue(n *yaml.Node, key string) *yaml.Node {
	n = resolveAlias(n)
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

// resolveAlias follows YAML aliases, including aliases that point forward to
// an anchor. A visited set prevents malformed cyclic aliases from recursing.
func resolveAlias(n *yaml.Node) *yaml.Node {
	seen := map[*yaml.Node]bool{}
	for n != nil && n.Kind == yaml.AliasNode && n.Alias != nil && !seen[n] {
		seen[n] = true
		n = n.Alias
	}
	return n
}

func mappingScalar(n *yaml.Node, key string) string {
	v := mappingValue(n, key)
	if v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}
