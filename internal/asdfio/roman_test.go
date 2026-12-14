package asdfio

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"

	"gopkg.in/yaml.v3"
)

const romanFixture = "r0102808009001001001_0001_wfi07_f146_cal.asdf"

func isMissing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func scalarFloat(n *yaml.Node) (float64, bool) {
	if n == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(n.Value, 64)
	return v, err == nil
}

func openRomanFixture(t *testing.T) *Document {
	t.Helper()
	path := filepath.Join("..", "..", "TestImages", "Roman", romanFixture)
	d, err := Open(path)
	if err != nil {
		if isMissing(path) {
			t.Skipf("real Roman fixture unavailable: %v", err)
		}
		t.Fatalf("Open Roman fixture: %v", err)
	}
	return d
}

func TestOpenRomanWFIImageModel(t *testing.T) {
	d := openRomanFixture(t)
	if !d.Roman {
		t.Fatalf("document not recognized as Roman")
	}
	if mappingValue(d.Model, "meta") == nil {
		t.Fatalf("Roman model has no meta")
	}
	for role, dtype := range map[string]string{"data": "float32", "dq": "uint32", "err": "float16"} {
		a, ok := d.Arrays[role]
		if !ok {
			t.Fatalf("Roman array %s missing", role)
		}
		if a.DType != dtype || a.Shape[0] != 4088 || a.Shape[1] != 4088 {
			t.Fatalf("Roman %s = %s %v, want %s [4088 4088]", role, a.DType, a.Shape, dtype)
		}
		if a.Block.Compression != compressionLZ4 {
			t.Fatalf("Roman %s block is not lz4", role)
		}
	}
	for _, ignored := range []string{"chisq", "dumo", "amp33"} {
		if _, ok := d.Arrays[ignored]; ok {
			t.Fatalf("unneeded Roman array %s was registered", ignored)
		}
	}
}

// The median of the decoded science plane must match the pipeline's own
// meta.statistics.image_median, which proves the lz4 stream, row order and
// float32 decoding end to end. Streaming also verifies the block checksum.
func TestStreamRomanDataMatchesPipelineMedian(t *testing.T) {
	d := openRomanFixture(t)
	want, ok := scalarFloat(mappingValue(mappingValue(mappingValue(d.Model, "meta"), "statistics"), "image_median"))
	if !ok {
		t.Fatalf("fixture has no meta.statistics.image_median")
	}
	// Sample every 7th pixel to keep the test's memory small.
	var sample []float64
	rows := 0
	err := d.StreamArray(context.Background(), "data", func(y int, row []float32, _ []uint32) error {
		rows++
		for x := y % 7; x < len(row); x += 7 {
			if v := float64(row[x]); !math.IsNaN(v) && !math.IsInf(v, 0) {
				sample = append(sample, v)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamArray data: %v", err)
	}
	if rows != 4088 {
		t.Fatalf("streamed %d rows, want 4088", rows)
	}
	sort.Float64s(sample)
	got := sample[len(sample)/2]
	if math.Abs(got-want) > 0.02*math.Abs(want)+0.05 {
		t.Fatalf("sampled data median %.4f, pipeline image_median %.4f", got, want)
	}
}

func TestReadRomanErrAndDQ(t *testing.T) {
	d := openRomanFixture(t)
	errPix, _, err := d.ReadArray("err")
	if err != nil {
		t.Fatalf("ReadArray err: %v", err)
	}
	positive := 0
	for _, v := range errPix {
		if v > 0 && !math.IsInf(float64(v), 0) {
			positive++
		}
	}
	if positive < len(errPix)/2 {
		t.Fatalf("only %d of %d err pixels are positive and finite", positive, len(errPix))
	}
	_, dq, err := d.ReadArray("dq")
	if err != nil {
		t.Fatalf("ReadArray dq: %v", err)
	}
	if len(dq) != 4088*4088 {
		t.Fatalf("dq has %d pixels", len(dq))
	}
}

// TestRomanGWCSRealFixtureGoldens compares the Go evaluator with coordinates
// produced independently by the serialized GWCS through the official Python
// stack (asdf 6.0.0, gwcs 1.0.3, roman_datamodels 1.2.0):
//
//	uv run --no-project --with roman_datamodels --with gwcs python <evaluator> <files>
//
// The evaluator opened each file with asdf.open and called
// af["roman"]["meta"]["wcs"](x, y). Goldens are not generated from the Go
// implementation. The 1e-7 degree tolerance is about 0.36 milliarcseconds.
func TestRomanGWCSRealFixtureGoldens(t *testing.T) {
	goldens := map[string][][4]float64{
		"wfi01": {
			{0, 0, 83.8009434212785, -5.4070524701990745},
			{4087, 0, 83.69269440341738, -5.344345630909614},
			{0, 4087, 83.86254746403542, -5.300780305700536},
			{4087, 4087, 83.75368364504921, -5.237833643032753},
			{2043.5, 2043.5, 83.77726889486453, -5.322762523385814},
			{1000.25, 3000.75, 83.81942917769295, -5.313833634403832},
		},
		"wfi07": {
			{0, 0, 83.61108018227391, -5.193319766394181},
			{4087, 0, 83.50473088427654, -5.130151387663774},
			{0, 4087, 83.67213437580126, -5.085778241239847},
			{4087, 4087, 83.5651364607424, -5.0227702405908365},
			{2043.5, 2043.5, 83.5879384266538, -5.108113543806717},
			{1000.25, 3000.75, 83.62952144528596, -5.0990138201936155},
		},
		"wfi18": {
			{0, 0, 84.06310485890221, -5.764238667881996},
			{4087, 0, 83.95607260115261, -5.705787164016237},
			{0, 4087, 84.12518045263721, -5.663214767371301},
			{4087, 4087, 84.01762608340711, -5.60397989534507},
			{2043.5, 2043.5, 84.04048208659844, -5.684787418662846},
			{1000.25, 3000.75, 84.08238653834957, -5.675986168316016},
		},
	}
	for det, points := range goldens {
		t.Run(det, func(t *testing.T) {
			path := filepath.Join("..", "..", "TestImages", "Roman", "r0102808009001001001_0001_"+det+"_f146_cal.asdf")
			d, err := Open(path)
			if err != nil {
				if isMissing(path) {
					t.Skipf("real Roman fixture unavailable: %v", err)
				}
				t.Fatalf("Open: %v", err)
			}
			w, err := d.CompileNativeGWCS(ProfileRomanWFI)
			if err != nil {
				t.Fatalf("CompileNativeGWCS: %v", err)
			}
			for _, p := range points {
				ra, dec, err := w.PixelToICRS(p[0], p[1])
				if err != nil {
					t.Fatalf("PixelToICRS(%v, %v): %v", p[0], p[1], err)
				}
				if math.Abs(ra-p[2]) > 1e-7 || math.Abs(dec-p[3]) > 1e-7 {
					t.Fatalf("PixelToICRS(%v, %v) = (%.12f, %.12f), want (%.12f, %.12f)", p[0], p[1], ra, dec, p[2], p[3])
				}
			}
		})
	}
}

func TestIsRomanWFIDetector(t *testing.T) {
	for name, want := range map[string]bool{"WFI01": true, "wfi18": true, "WFI09": true, "WFI00": false, "WFI19": false, "WFI1": false, "NRCB1": false, "WFIA1": false} {
		if got := IsRomanWFIDetector(name); got != want {
			t.Fatalf("IsRomanWFIDetector(%q) = %v, want %v", name, got, want)
		}
	}
}

// BenchmarkRomanPixelToICRS measures one native GWCS evaluation on a real
// Roman detector (docs/drizzle-performance-plan.md).
func BenchmarkRomanPixelToICRS(b *testing.B) {
	path := filepath.Join("..", "..", "TestImages", "Roman", romanFixture)
	d, err := Open(path)
	if err != nil {
		if isMissing(path) {
			b.Skipf("real Roman fixture unavailable: %v", err)
		}
		b.Fatal(err)
	}
	w, err := d.CompileNativeGWCS(ProfileRomanWFI)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := w.PixelToICRS(float64(i%4088), float64((i/4088)%4088)); err != nil {
			b.Fatal(err)
		}
	}
}
