package asdfio

import (
	"encoding/binary"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCompileNativeGWCSRejectsSimplifiedRegisteredGraphs(t *testing.T) {
	for _, tc := range []struct {
		name, instrument, detector, module string
		profile                            GWCSProfile
	}{
		{"MIRI", "MIRI", "MIRIMAGE", "", ProfileMIRIMIRIMAGE},
		{"NIRCam", "NIRCAM", "NRCB1", "B", ProfileNIRCamModuleB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var root yaml.Node
			source := "meta:\n  instrument: {name: " + tc.instrument + ", detector: " + tc.detector
			if tc.module != "" {
				source += ", module: " + tc.module
			}
			source += `}
  wcs:
    steps:
      - frame: {name: detector}
        transform: !transform/compose-1.4.0 {forward: [!transform/identity-1.0.0 {}]}
      - frame: {name: v2v3}
        transform: !transform/compose-1.4.0 {forward: [!transform/identity-1.0.0 {}]}
      - frame: {name: v2v3vacorr}
        transform: !transform/compose-1.4.0 {forward: [!transform/identity-1.0.0 {}]}
      - frame: {name: world}
        transform: null
`
			if err := yaml.Unmarshal([]byte(source), &root); err != nil {
				t.Fatal(err)
			}
			_, err := (&Document{Root: &root}).CompileNativeGWCS(tc.profile)
			if err == nil {
				t.Fatal("simplified graph was admitted as native")
			}
		})
	}
}

func TestCompileMIRIGWCSRealFixture(t *testing.T) {
	path := filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf")
	d, err := Open(path)
	if err != nil {
		t.Skipf("real ASDF fixture unavailable: %v", err)
	}
	m, err := d.CompileMIRIGWCS()
	if err != nil {
		t.Fatalf("CompileMIRIGWCS: %v", err)
	}
	for _, p := range [][2]float64{{0, 0}, {512, 512}, {1031, 1023}} {
		ra, dec, err := m.PixelToICRS(p[0], p[1])
		if err != nil || math.IsNaN(ra) || math.IsNaN(dec) || math.IsInf(ra, 0) || math.IsInf(dec, 0) {
			t.Fatalf("PixelToICRS(%v): ra=%v dec=%v err=%v", p, ra, dec, err)
		}
		if ra < 0 || ra >= 360 || dec < -90 || dec > 90 {
			t.Fatalf("invalid ICRS coordinates ra=%v dec=%v", ra, dec)
		}
	}
}

func TestCompileNIRCamModuleBGWCSRealFixture(t *testing.T) {
	path := filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcb1_cal.asdf")
	d, err := Open(path)
	if err != nil {
		t.Skipf("real ASDF fixture unavailable: %v", err)
	}
	m, err := d.CompileNativeGWCS(ProfileNIRCamModuleB)
	if err != nil {
		t.Fatalf("CompileNativeGWCS: %v", err)
	}
	for _, p := range [][2]float64{{0, 0}, {512, 512}, {2047, 2047}} {
		ra, dec, err := m.PixelToICRS(p[0], p[1])
		if err != nil || math.IsNaN(ra) || math.IsNaN(dec) || math.IsInf(ra, 0) || math.IsInf(dec, 0) {
			t.Fatalf("PixelToICRS(%v): ra=%v dec=%v err=%v", p, ra, dec, err)
		}
		if ra < 0 || ra >= 360 || dec < -90 || dec > 90 {
			t.Fatalf("invalid ICRS coordinates ra=%v dec=%v", ra, dec)
		}
	}
}

// TestNativeGWCSRealFixtureGoldens compares the Go evaluator with coordinates
// produced independently by the serialized GWCS through the official Python
// stack (asdf 5.3.1, gwcs 1.0.3):
//
//	$env:UV_CACHE_DIR='...'; uv run --with asdf --with gwcs python <evaluator>
//
// The evaluator opened each ASDF file with asdf.open, called meta.wcs(x, y),
// and recorded the returned ICRS degree values. Goldens are intentionally
// immutable and are not generated from the Go implementation. The 1e-7
// degree tolerance is approximately 0.36 milliarcseconds.
func TestNativeGWCSRealFixtureGoldens(t *testing.T) {
	type golden struct {
		name    string
		profile GWCSProfile
		points  [][4]float64 // x, y, expected RA, expected Dec (degrees)
	}
	data := []golden{
		{
			name:    filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf"),
			profile: ProfileMIRIMIRIMAGE,
			points: [][4]float64{
				{0, 0, 112.319065607367065, 20.930357377483059},
				{515.5, 511.5, 112.298825554452250, 20.918761328308108},
				{1031, 1023, 112.278556736668918, 20.907274157188045},
				{257.75, 767.25, 112.292645917413836, 20.928298698983465},
				{773.25, 255.75, 112.305019274675459, 20.909151839228965},
				{500.125, 900.875, 112.286473418154685, 20.922099331351756},
			},
		},
		{
			name:    filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcb1_cal.asdf"),
			profile: ProfileNIRCamModuleB,
			points: [][4]float64{
				{0, 0, 112.291552582445306, 20.909399946170495},
				{1023.5, 1023.5, 112.280733513853434, 20.902196946909605},
				{2047, 2047, 112.269945090674469, 20.895062052548642},
				{256.25, 1536.75, 112.277244025168940, 20.909355889390607},
				{1536.75, 256.25, 112.286884108486674, 20.896772712574851},
				{1000.125, 1800.875, 112.273759254782277, 20.903480730033081},
			},
		},
		{
			name:    filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcb2_cal.asdf"),
			profile: ProfileNIRCamModuleB,
			points: [][4]float64{
				{0, 0, 112.311665050944185, 20.906352343076652},
				{1023.5, 1023.5, 112.300599834067086, 20.899137495109265},
				{2047, 2047, 112.289626930136677, 20.892006615468500},
				{256.25, 1536.75, 112.297112079515799, 20.906418814760784},
				{1536.75, 256.25, 112.306823032110401, 20.893577446372827},
				{1000.125, 1800.875, 112.293538133730010, 20.900497914996464},
			},
		},
		{
			name:    filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcb3_cal.asdf"),
			profile: ProfileNIRCamModuleB,
			points: [][4]float64{
				{0, 0, 112.294704857557349, 20.928195169697322},
				{1023.5, 1023.5, 112.283937439026772, 20.920795743220513},
				{2047, 2047, 112.273235413789038, 20.913513265869508},
				{256.25, 1536.75, 112.280319323018617, 20.927952333260073},
				{1536.75, 256.25, 112.290193819219198, 20.915437967552684},
				{1000.125, 1800.875, 112.276915965925141, 20.921997559706959},
			},
		},
		{
			name:    filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcb4_cal.asdf"),
			profile: ProfileNIRCamModuleB,
			points: [][4]float64{
				{0, 0, 112.314911224611109, 20.925334027818671},
				{1023.5, 1023.5, 112.303891284471746, 20.917857024117364},
				{2047, 2047, 112.293000890874254, 20.910518170695205},
				{256.25, 1536.75, 112.300263085831517, 20.925107708846646},
				{1536.75, 256.25, 112.310233168929898, 20.912408370131740},
				{1000.125, 1800.875, 112.296772401045885, 20.919089508298267},
			},
		},
		{
			name:    filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcblong_cal.asdf"),
			profile: ProfileNIRCamModuleB,
			points: [][4]float64{
				{0, 0, 112.314458079094521, 20.924800888943643},
				{1023.5, 1023.5, 112.292174572810751, 20.909767250593866},
				{2047, 2047, 112.270193596012390, 20.895134927893984},
				{256.25, 1536.75, 112.284893857734417, 20.924383842385168},
				{1536.75, 256.25, 112.304885079488258, 20.898668197782218},
				{1000.125, 1800.875, 112.277890380673639, 20.912313135479270},
			},
		},
	}
	const tolerance = 1e-7
	for _, tc := range data {
		t.Run(filepath.Base(tc.name), func(t *testing.T) {
			d, err := Open(tc.name)
			if err != nil {
				t.Skipf("real ASDF fixture unavailable: %v", err)
			}
			m, err := d.CompileNativeGWCS(tc.profile)
			if err != nil {
				t.Fatalf("CompileNativeGWCS(%s): %v", tc.profile, err)
			}
			for _, p := range tc.points {
				ra, dec, err := m.PixelToICRS(p[0], p[1])
				if err != nil {
					t.Fatalf("PixelToICRS(%v,%v): %v", p[0], p[1], err)
				}
				if math.Abs(ra-p[2]) > tolerance || math.Abs(dec-p[3]) > tolerance {
					t.Errorf("PixelToICRS(%v,%v) = (%0.15f,%0.15f), want (%0.15f,%0.15f) within %g degrees", p[0], p[1], ra, dec, p[2], p[3], tolerance)
				}
			}
		})
	}
}

// compileTransformYAML compiles one serialized transform that needs no block
// data.
func compileTransformYAML(t *testing.T, source string) *gwcsModel {
	t.Helper()
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(source), &root); err != nil {
		t.Fatal(err)
	}
	m, err := compileGWCSNode(&Document{}, root.Content[0])
	if err != nil {
		t.Fatalf("compileGWCSNode: %v", err)
	}
	return m
}

func TestConcatenateRouting(t *testing.T) {
	tests := []struct {
		name   string
		source string
		in     []float64
		want   []float64
	}{
		{
			// No child declares inputs: legacy routing gives each child an
			// equal contiguous slice and keeps its first output.
			name:   "legacy equal split",
			source: `!transform/concatenate-1.2.0 {forward: [!transform/shift-1.2.0 {offset: 1}, !transform/scale-1.2.0 {factor: 10}]}`,
			in:     []float64{2, 3},
			want:   []float64{3, 30},
		},
		{
			// Uneven split: every child sees all inputs, first output kept.
			name:   "legacy uneven inputs",
			source: `!transform/concatenate-1.2.0 {forward: [!transform/shift-1.2.0 {offset: 1}, !transform/scale-1.2.0 {factor: 10}]}`,
			in:     []float64{2, 3, 4},
			want:   []float64{3, 20},
		},
		{
			// Declared arities route 2+1 inputs and join every output.
			name: "arity routed joins outputs",
			source: `!transform/concatenate-1.2.0
  forward:
    - !transform/identity-1.2.0 {inputs: [x0, x1], n_dims: 2}
    - !transform/shift-1.2.0 {inputs: [x], offset: 5}`,
			in:   []float64{1, 2, 3},
			want: []float64{1, 2, 8},
		},
		{
			// One child without inputs falls back to legacy routing.
			name: "partial arity falls back to legacy",
			source: `!transform/concatenate-1.2.0
  forward:
    - !transform/identity-1.2.0 {inputs: [x0, x1], n_dims: 2}
    - !transform/shift-1.2.0 {offset: 5}`,
			in:   []float64{1, 2, 3},
			want: []float64{1, 6},
		},
		{
			// Declared arities that do not cover the inputs fall back too.
			name: "arity mismatch falls back to legacy",
			source: `!transform/concatenate-1.2.0
  forward:
    - !transform/shift-1.2.0 {inputs: [x], offset: 1}
    - !transform/shift-1.2.0 {inputs: [x], offset: 2}`,
			in:   []float64{10, 20, 30, 40},
			want: []float64{11, 32},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compileTransformYAML(t, tt.source).eval(tt.in)
			if err != nil {
				t.Fatalf("eval: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("eval(%v) = %v, want %v", tt.in, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("eval(%v) = %v, want %v", tt.in, got, tt.want)
				}
			}
		})
	}
}

func TestCartesianToSphericalWrapLon(t *testing.T) {
	// Unit vector at longitude -30 degrees, latitude 0.
	v := []float64{math.Cos(-30 * math.Pi / 180), math.Sin(-30 * math.Pi / 180), 0}
	for _, tt := range []struct {
		wrap string
		want float64
	}{{"", 330}, {", wrap_lon_at: 360", 330}, {", wrap_lon_at: 180", -30}} {
		m := compileTransformYAML(t, "!transform/spherical_cartesian-1.2.0 {transform_type: cartesian_to_spherical"+tt.wrap+"}")
		got, err := m.eval(v)
		if err != nil {
			t.Fatalf("eval: %v", err)
		}
		if math.Abs(got[0]-tt.want) > 1e-12 || math.Abs(got[1]) > 1e-12 {
			t.Fatalf("wrap %q: lon/lat = %v, want %v/0", tt.wrap, got, tt.want)
		}
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte("!transform/spherical_cartesian-1.2.0 {transform_type: cartesian_to_spherical, wrap_lon_at: 90}"), &root); err != nil {
		t.Fatal(err)
	}
	if _, err := compileGWCSNode(&Document{}, root.Content[0]); err == nil {
		t.Fatalf("wrap_lon_at 90 was accepted")
	}
}

func TestDivideAndConstantTransforms(t *testing.T) {
	m := compileTransformYAML(t, `!transform/divide-1.2.0
  forward:
    - !transform/shift-1.2.0 {offset: 3}
    - !transform/constant-1.2.0 {value: 4, dimensions: 1}`)
	got, err := m.eval([]float64{5})
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if len(got) != 1 || got[0] != 2 {
		t.Fatalf("(5+3)/4 = %v, want [2]", got)
	}
	// Operands of different widths are an error, not a silent truncation.
	m = compileTransformYAML(t, `!transform/divide-1.2.0
  forward:
    - !transform/identity-1.2.0 {n_dims: 2}
    - !transform/constant-1.2.0 {value: 4}`)
	if _, err := m.eval([]float64{1, 2}); err == nil {
		t.Fatalf("divide accepted operands of different widths")
	}
}

// Deep graphs outgrow the pooled arena mid-evaluation; slices handed out
// before the arena grows (concatenate parts) must keep their values.
func TestEvalArenaGrowthKeepsEarlierOutputs(t *testing.T) {
	var shifts strings.Builder
	for i := 0; i < 300; i++ {
		shifts.WriteString("!transform/shift-1.2.0 {offset: 1}, ")
	}
	source := `!transform/concatenate-1.2.0
  forward:
    - !transform/identity-1.2.0 {inputs: [x0, x1], n_dims: 2}
    - !transform/compose-1.2.0 {inputs: [x], forward: [` + strings.TrimSuffix(shifts.String(), ", ") + `]}`
	m := compileTransformYAML(t, source)
	got, err := m.eval([]float64{7, 9, 0})
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if len(got) != 3 || got[0] != 7 || got[1] != 9 || got[2] != 300 {
		t.Fatalf("eval after arena growth = %v, want [7 9 300]", got)
	}
	// The same graph through PixelToICRS: (x, y) -> (x, y, x) -> concatenate
	// -> (x, x+300).
	w := &NativeGWCS{root: &gwcsModel{kind: "pipeline", children: []*gwcsModel{
		compileTransformYAML(t, "!transform/remap_axes-1.3.0 {mapping: [0, 1, 0]}"),
		m,
		compileTransformYAML(t, "!transform/remap_axes-1.3.0 {mapping: [0, 2]}"),
	}}}
	ra, dec, err := w.PixelToICRS(7, 9)
	if err != nil {
		t.Fatalf("PixelToICRS: %v", err)
	}
	if ra != 7 || dec != 307 {
		t.Fatalf("PixelToICRS(7, 9) = (%v, %v), want (7, 307)", ra, dec)
	}
}

// PixelToICRS shares pooled arenas between goroutines; parallel callers must
// get exactly the serial answers. Run with -race.
func TestNativeGWCSPixelToICRSConcurrentCallers(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		profile GWCSProfile
		w, h    float64
	}{
		{"Roman", filepath.Join("..", "..", "TestImages", "Roman", romanFixture), ProfileRomanWFI, 4088, 4088},
		{"MIRI", filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf"), ProfileMIRIMIRIMAGE, 1032, 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := Open(tc.path)
			if err != nil {
				if isMissing(tc.path) {
					t.Skipf("fixture unavailable: %v", err)
				}
				t.Fatalf("Open: %v", err)
			}
			g, err := d.CompileNativeGWCS(tc.profile)
			if err != nil {
				t.Fatalf("CompileNativeGWCS: %v", err)
			}
			const n = 64
			want := make([][2]float64, n*n)
			for i := range want {
				x, y := float64(i%n)*tc.w/n, float64(i/n)*tc.h/n
				ra, dec, err := g.PixelToICRS(x, y)
				if err != nil {
					t.Fatalf("serial PixelToICRS(%v, %v): %v", x, y, err)
				}
				want[i] = [2]float64{ra, dec}
			}
			var wg sync.WaitGroup
			errs := make(chan string, 8)
			for worker := 0; worker < 8; worker++ {
				wg.Add(1)
				go func(worker int) {
					defer wg.Done()
					for k := 0; k < len(want); k++ {
						i := (k*7 + worker*131) % len(want)
						x, y := float64(i%n)*tc.w/n, float64(i/n)*tc.h/n
						ra, dec, err := g.PixelToICRS(x, y)
						if err != nil || ra != want[i][0] || dec != want[i][1] {
							errs <- fmt.Sprintf("worker %d pixel (%v,%v) = (%v,%v,%v), serial %v", worker, x, y, ra, dec, err, want[i])
							return
						}
					}
				}(worker)
			}
			wg.Wait()
			close(errs)
			for e := range errs {
				t.Fatal(e)
			}
		})
	}
}

// A coefficient shape whose element count times 8 overflows int64 must be
// rejected, not wrap around to match a small block and then panic in make.
func TestReadFloat64ArrayRejectsElementCountOverflow(t *testing.T) {
	// The fixture block is 24 bytes; 2^61+3 elements * 8 wraps to 24.
	p := fixture(t, "asdf_standard: 1.6.0\ndata: !core/ndarray-1.0.0 {source: 0, datatype: float32, byteorder: little, shape: [2, 3]}", 0)
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte("!core/ndarray-1.0.0 {source: 0, datatype: float64, byteorder: little, shape: [2305843009213693955]}"), &root); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("readFloat64Array panicked: %v", r)
		}
	}()
	if _, err := d.readFloat64Array(root.Content[0], 0); err == nil {
		t.Fatalf("readFloat64Array accepted an overflowing shape")
	}
}

// Newer Roman calibration files write small coefficient arrays inline as
// nested YAML sequences instead of binary blocks.
func TestReadFloat64ArrayInlineData(t *testing.T) {
	d := &Document{}
	read := func(src string, want int64) ([]float64, error) {
		t.Helper()
		var root yaml.Node
		if err := yaml.Unmarshal([]byte(src), &root); err != nil {
			t.Fatal(err)
		}
		return d.readFloat64Array(root.Content[0], want)
	}

	got, err := read("!core/ndarray-1.1.0 {data: [[0.0, 1.5e-3], [2, -4.25e-12]]}", 4)
	if err != nil {
		t.Fatal(err)
	}
	want := []float64{0, 1.5e-3, 2, -4.25e-12}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("inline data = %v, want row-major %v", got, want)
	}
	if _, err := read("!core/ndarray-1.1.0 {data: [[1, 2], [3, 4]], datatype: float64, shape: [2, 2]}", 0); err != nil {
		t.Errorf("matching declared shape rejected: %v", err)
	}

	for name, src := range map[string]string{
		"ragged rows":      "!core/ndarray-1.1.0 {data: [[1, 2], [3]]}",
		"mixed depth":      "!core/ndarray-1.1.0 {data: [[1, 2], 3]}",
		"shape mismatch":   "!core/ndarray-1.1.0 {data: [[1, 2], [3, 4]], shape: [4]}",
		"non-float dtype":  "!core/ndarray-1.1.0 {data: [1, 2], datatype: int32}",
		"non-finite value": "!core/ndarray-1.1.0 {data: [1, .inf]}",
		"empty":            "!core/ndarray-1.1.0 {data: []}",
	} {
		if _, err := read(src, 0); err == nil {
			t.Errorf("%s: accepted %s", name, src)
		}
	}
	if _, err := read("!core/ndarray-1.1.0 {data: [1, 2, 3]}", 4); err == nil {
		t.Error("wrong element count accepted")
	}
}

// Affine matrices are read from lz4-compressed or big-endian blocks.
func TestAffineReadsCompressedAndBigEndianBlocks(t *testing.T) {
	matrix := []byte{}
	for _, v := range []float64{2, 0.5, -1, 3} {
		matrix = binary.BigEndian.AppendUint64(matrix, math.Float64bits(v))
	}
	translation := []byte{}
	for _, v := range []float64{10, -20} {
		translation = binary.LittleEndian.AppendUint64(translation, math.Float64bits(v))
	}
	tree := `asdf_standard: 1.6.0
data: !core/ndarray-1.0.0 {source: 2, datatype: float32, byteorder: little, shape: [1, 1]}
t: !transform/affine-1.3.0
  matrix: !core/ndarray-1.0.0 {source: 0, datatype: float64, byteorder: big, shape: [2, 2]}
  translation: !core/ndarray-1.0.0 {source: 1, datatype: float64, byteorder: little, shape: [2]}`
	path := writeLZ4ASDF(t, tree,
		lz4TestBlock{stored: asdfLZ4Payload(matrix[:13], matrix[13:]), dataSize: 32, lz4: true, checksum: true},
		lz4TestBlock{stored: translation, dataSize: 16, checksum: true},
		lz4TestBlock{stored: make([]byte, 4), dataSize: 4},
	)
	d, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m, err := compileGWCSNode(d, mappingValue(d.Root, "t"))
	if err != nil {
		t.Fatalf("compile affine: %v", err)
	}
	got, err := m.eval([]float64{1, 2})
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	if got[0] != 2*1+0.5*2+10 || got[1] != -1*1+3*2-20 {
		t.Fatalf("affine(1,2) = %v, want [13 -15]", got)
	}
}
