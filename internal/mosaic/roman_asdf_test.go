package mosaic

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"

	"gofitsv3/internal/asdfio"
	"gofitsv3/internal/fitsio"
)

func romanFixturePath(t *testing.T, detector string) string {
	t.Helper()
	path := filepath.Join("..", "..", "TestImages", "Roman", "r0102808009001001001_0001_"+detector+"_f146_cal.asdf")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("real Roman fixture unavailable: %v", err)
	}
	return path
}

func TestLoadRomanAsdfMetadataUsesNativeGWCSAndMJySR(t *testing.T) {
	path := romanFixturePath(t, "wfi07")
	inputs, err := LoadInputsMetadataFromPath(path)
	if err != nil {
		t.Fatalf("LoadInputsMetadataFromPath: %v", err)
	}
	if len(inputs) != 1 {
		t.Fatalf("got %d inputs, want 1", len(inputs))
	}
	in := inputs[0]
	if in.NativeGWCS == nil || in.NativeGWCSProfile != "Roman/WFI" || in.HDU.Header.Cards["GWCSMODEL"] != "ROMAN_NATIVE_GWCS" {
		t.Fatalf("native=%v profile=%q marker=%q", in.NativeGWCS != nil, in.NativeGWCSProfile, in.HDU.Header.Cards["GWCSMODEL"])
	}
	if in.HDU.Data.Width != 4088 || in.HDU.Data.Height != 4088 || len(in.HDU.Data.Pixels) != 0 {
		t.Fatalf("metadata input %dx%d with %d pixels", in.HDU.Data.Width, in.HDU.Data.Height, len(in.HDU.Data.Pixels))
	}
	if in.BUnit != "MJy/sr" || fitsio.HeaderString(in.HDU.Header, "FILTER") != "F146" || in.ExposureTime != 60.08694 {
		t.Fatalf("BUnit=%q filter=%q exptime=%v", in.BUnit, fitsio.HeaderString(in.HDU.Header, "FILTER"), in.ExposureTime)
	}
	if crpix, _ := fitsio.HeaderFloat(in.HDU.Header, "CRPIX1"); crpix != 2044.5 {
		t.Fatalf("CRPIX1 = %v, want detector centre 2044.5", crpix)
	}
	// Exposure ordering needs the boresight to survive the header allow-list.
	if _, ok := fitsio.HeaderFloat(in.HDU.Header, "RA_V1"); !ok {
		t.Fatal("RA_V1 missing from the mosaic header")
	}
	if _, ok := fitsio.HeaderFloat(in.HDU.Header, "DEC_V1"); !ok {
		t.Fatal("DEC_V1 missing from the mosaic header")
	}
	// WFI plate scale is about 0.11 arcsec/pixel.
	if scale, ok := nativePlateScaleArcsec(in.HDU.Header); !ok || scale < 0.10 || scale > 0.12 {
		t.Fatalf("plate scale = %v (ok=%v), want about 0.11 arcsec/pixel", scale, ok)
	}

	// The linear cards must agree with the native GWCS near the centre, where
	// they define the output grid.
	mapper, err := newInputMapper(in, in)
	if err != nil {
		t.Fatalf("newInputMapper: %v", err)
	}
	// Off-centre points differ by the optical distortion the linear cards
	// leave out, so the tolerance grows with distance from the centre.
	for _, p := range [][3]float64{{2043.5, 2043.5, 0.01}, {1800, 2300, 1}} {
		x, y := mapper.MapPixel(p[0], p[1])
		if math.Abs(x-p[0]) > p[2] || math.Abs(y-p[1]) > p[2] {
			t.Fatalf("self-mapping of (%v,%v) = (%v,%v)", p[0], p[1], x, y)
		}
	}
}

// Science and ERR planes are converted with the detector's PHOTMJSR, and the
// DQ mask excludes DO_NOT_USE/NON_SCIENCE pixels without a full DQ plane.
func TestLoadRomanAsdfPlanesConvertToMJySR(t *testing.T) {
	path := romanFixturePath(t, "wfi07")
	cards := romanCards(t, path)
	photmjsr, err := strconv.ParseFloat(cards["PHOTMJSR"], 64)
	if err != nil {
		t.Fatalf("PHOTMJSR %q: %v", cards["PHOTMJSR"], err)
	}
	sci, errPix, excluded, err := loadASDFPlanes(path, true, true)
	if err != nil {
		t.Fatalf("loadASDFPlanes: %v", err)
	}
	if len(sci) != 4088*4088 || len(errPix) != len(sci) || len(excluded) != len(sci) {
		t.Fatalf("plane lengths sci=%d err=%d mask=%d", len(sci), len(errPix), len(excluded))
	}
	var sample []float64
	masked := 0
	for i, v := range sci {
		if excluded[i] {
			masked++
			if !math.IsNaN(float64(v)) {
				t.Fatalf("excluded pixel %d is %v, want NaN", i, v)
			}
			continue
		}
		if i%11 == 0 && !math.IsNaN(float64(v)) {
			sample = append(sample, float64(v))
		}
	}
	if masked == 0 || masked > len(sci)/10 {
		t.Fatalf("%d DQ-excluded pixels, want a small non-zero count", masked)
	}
	sort.Float64s(sample)
	median := sample[len(sample)/2]
	// meta.statistics.image_median is in DN/s.
	wantMedian := wfi07ImageMedianDNs * photmjsr
	if math.Abs(median-wantMedian) > 0.03*math.Abs(wantMedian) {
		t.Fatalf("MJy/sr median %.5f, want image_median*PHOTMJSR %.5f", median, wantMedian)
	}

	_, _, maskOnly, err := loadASDFPlanes(path, false, false)
	if err != nil {
		t.Fatalf("mask-only load: %v", err)
	}
	for i := range maskOnly {
		if maskOnly[i] != excluded[i] {
			t.Fatalf("mask-only load differs at pixel %d", i)
		}
	}
}

func TestBuildRealRomanAdjacentDetectorsUsesNativeGWCS(t *testing.T) {
	if testing.Short() {
		t.Skip("real Roman drizzle is slow")
	}
	paths := []string{romanFixturePath(t, "wfi01"), romanFixturePath(t, "wfi02")}
	inputs := make([]Input, 0, len(paths))
	for _, path := range paths {
		loaded, err := LoadInputsMetadataFromPath(path)
		if err != nil {
			t.Fatalf("LoadInputsMetadataFromPath(%s): %v", filepath.Base(path), err)
		}
		inputs = append(inputs, loaded...)
	}
	result, err := Build(inputs, Options{
		KeepWeights:   true,
		Scale:         0.25,
		PixFrac:       1,
		WeightingMode: WeightERR,
		CRMethod:      CRMethodNone,
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Two 4088-pixel detectors stacked along one axis, at quarter scale:
	// roughly 1000 x 2000 plus rotation slack.
	if result.Width < 900 || result.Height < 900 || result.Width*result.Height > 4_000_000 {
		t.Fatalf("result %dx%d, want two quarter-scale detectors", result.Width, result.Height)
	}
	if got := fitsio.HeaderString(result.OutputHeader, "BUNIT"); got != "MJy/sr" {
		t.Fatalf("output BUNIT = %q, want MJy/sr", got)
	}
	if _, ok := result.OutputHeader.Cards["GWCSMODEL"]; ok {
		t.Fatal("output header retained input-only GWCSMODEL marker")
	}
	// The output is already MJy/sr; a per-detector DN/s factor would invite
	// double conversion.
	if _, ok := result.OutputHeader.Cards["PHOTMJSR"]; ok {
		t.Fatal("output header carries an input PHOTMJSR")
	}
	if got := fitsio.HeaderString(result.OutputHeader, "FILTER"); got != "F146" {
		t.Fatalf("output FILTER = %q, want F146", got)
	}
	covered := 0
	for i, v := range result.Pixels {
		if result.Weights[i] > 0 && !math.IsNaN(float64(v)) {
			covered++
		}
	}
	// Each detector covers about 1022*1022 output pixels.
	if covered < 2*900*900 {
		t.Fatalf("only %d covered output pixels", covered)
	}
	for i, status := range result.Inputs {
		if !status.Included || status.Status == "failed" || status.Error != "" {
			t.Fatalf("input status[%d] = %+v", i, status)
		}
	}
}

func romanCards(t *testing.T, path string) map[string]string {
	t.Helper()
	header, err := asdfFilterHeader(path)
	if err != nil {
		t.Fatalf("asdfFilterHeader: %v", err)
	}
	return header.Cards
}

// wfi07ImageMedianDNs is meta.statistics.image_median of the wfi07 fixture,
// written by the Roman pipeline in DN/s.
const wfi07ImageMedianDNs = 1.9451851844787598

func TestASDFFluxScale(t *testing.T) {
	tests := []struct {
		name   string
		cards  map[string]string
		want   float32
		scaled bool
	}{
		{"quoted DN/s", map[string]string{"BUNIT": "'DN/s'", "PHOTMJSR": "0.25"}, 0.25, true},
		{"lower case, padded factor", map[string]string{"BUNIT": "'dn/s'", "PHOTMJSR": " 2 "}, 2, true},
		{"JWST MJy/sr is not rescaled", map[string]string{"BUNIT": "'MJy/sr'", "PHOTMJSR": "0.25"}, 1, false},
		{"missing PHOTMJSR", map[string]string{"BUNIT": "'DN/s'"}, 1, false},
		{"zero PHOTMJSR", map[string]string{"BUNIT": "'DN/s'", "PHOTMJSR": "0"}, 1, false},
		{"negative PHOTMJSR", map[string]string{"BUNIT": "'DN/s'", "PHOTMJSR": "-0.2"}, 1, false},
		{"NaN PHOTMJSR", map[string]string{"BUNIT": "'DN/s'", "PHOTMJSR": "NaN"}, 1, false},
		{"Inf PHOTMJSR", map[string]string{"BUNIT": "'DN/s'", "PHOTMJSR": "+Inf"}, 1, false},
		{"missing BUNIT", map[string]string{"PHOTMJSR": "0.25"}, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, scaled := asdfFluxScale(tt.cards)
			if got != tt.want || scaled != tt.scaled {
				t.Fatalf("asdfFluxScale(%v) = %v, %v; want %v, %v", tt.cards, got, scaled, tt.want, tt.scaled)
			}
		})
	}
}

// The streaming drizzle path (loadChipFromDisk) must apply PHOTMJSR exactly
// once to science and ERR, compared with the raw DN/s rows of the file.
// Only sampled rows of the raw planes are kept.
func TestLoadChipFromDiskScalesRomanPlanesExactlyOnce(t *testing.T) {
	path := romanFixturePath(t, "wfi01")
	inputs, err := LoadInputsMetadataFromPath(path)
	if err != nil {
		t.Fatalf("LoadInputsMetadataFromPath: %v", err)
	}
	cards := romanCards(t, path)
	photmjsr, err := strconv.ParseFloat(cards["PHOTMJSR"], 64)
	if err != nil {
		t.Fatalf("PHOTMJSR %q: %v", cards["PHOTMJSR"], err)
	}
	scale := float32(photmjsr)
	sci, errPix, _, w, h, err := loadChipFromDisk(inputs[0], true)
	if err != nil {
		t.Fatalf("loadChipFromDisk: %v", err)
	}
	if w != 4088 || h != 4088 || len(sci) != w*h || len(errPix) != w*h {
		t.Fatalf("planes %dx%d sci=%d err=%d", w, h, len(sci), len(errPix))
	}
	doc, err := asdfio.Open(path)
	if err != nil {
		t.Fatalf("asdfio.Open: %v", err)
	}
	for _, plane := range []struct {
		role string
		got  []float32
		nan  bool // excluded science pixels are NaN
	}{{"data", sci, true}, {"err", errPix, false}} {
		checked := 0
		err := doc.StreamArray(context.Background(), plane.role, func(y int, row []float32, _ []uint32) error {
			if y%97 != 0 {
				return nil
			}
			for x := 0; x < w; x += 13 {
				got, raw := plane.got[y*w+x], row[x]
				if plane.nan && math.IsNaN(float64(got)) {
					continue
				}
				if want := raw * scale; got != want && !(math.IsNaN(float64(got)) && math.IsNaN(float64(want))) {
					return fmt.Errorf("%s(%d,%d) = %v, raw %v * PHOTMJSR %v = %v", plane.role, x, y, got, raw, scale, want)
				}
				checked++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if checked < 1000 {
			t.Fatalf("%s: only %d pixels compared", plane.role, checked)
		}
	}
}

// JWST _cal ASDF data are already MJy/sr: the loader must pass them through
// unscaled.
func TestLoadChipFromDiskLeavesJWSTPixelsUnscaled(t *testing.T) {
	path := filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("JWST ASDF fixture unavailable: %v", err)
	}
	inputs, err := LoadInputsMetadataFromPath(path)
	if err != nil {
		t.Fatalf("LoadInputsMetadataFromPath: %v", err)
	}
	sci, _, _, w, _, err := loadChipFromDisk(inputs[0], false)
	if err != nil {
		t.Fatalf("loadChipFromDisk: %v", err)
	}
	doc, err := asdfio.Open(path)
	if err != nil {
		t.Fatalf("asdfio.Open: %v", err)
	}
	checked := 0
	err = doc.StreamArray(context.Background(), "data", func(y int, row []float32, _ []uint32) error {
		for x, raw := range row {
			got := sci[y*w+x]
			if math.IsNaN(float64(got)) {
				continue
			}
			if got != raw {
				return fmt.Errorf("data(%d,%d) = %v, raw %v", x, y, got, raw)
			}
			checked++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatalf("no finite pixels compared")
	}
}
