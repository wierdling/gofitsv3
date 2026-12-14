package astroio

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gofitsv3/internal/asdfio"

	"gopkg.in/yaml.v3"
)

func TestCollectJWSTCardsRejectsUnsupportedGWCSGraph(t *testing.T) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(`meta:
  instrument: {name: MIRI, detector: MIRIMAGE}
  wcs:
    steps:
      - frame: {name: detector}
        transform: !transform/compose-1.4.0 {forward: []}
      - frame: {name: v2v3}
        transform: !transform/compose-1.4.0 {forward: []}
      - frame: {name: v2v3vacorr}
        transform: !transform/compose-1.4.0 {forward: []}
      - frame: {name: world}
        transform: null
`), &root); err != nil {
		t.Fatal(err)
	}
	cards := map[string]string{}
	collectJWSTCards(&root, cards)
	if _, ok := cards["GWCSMODEL"]; ok {
		t.Fatal("unsupported/incomplete GWCS graph was marked native")
	}
}

func TestCollectJWSTCardsAcceptsRealMIRIModelGraph(t *testing.T) {
	path := filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("real ASDF fixture unavailable: %v", err)
	}
	s, err := (ASDFDecoder{}).Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Metadata(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(m.Cards["GWCSMODEL"], "MIRI_NATIVE_GWCS") {
		t.Fatalf("real MIRI graph marker = %q", m.Cards["GWCSMODEL"])
	}
}

func TestCollectJWSTCardsAcceptsRealNIRCamModuleBModelGraph(t *testing.T) {
	path := filepath.Join("..", "..", "TestImages", "asdf", "nircam", "jw09548002001_02101_00001_nrcb1_cal.asdf")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("real ASDF fixture unavailable: %v", err)
	}
	s, err := (ASDFDecoder{}).Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Metadata(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.NativeGWCS == nil || m.Cards["GWCSMODEL"] != "NIRCAM_NATIVE_GWCS" {
		t.Fatalf("native=%v model=%q", m.NativeGWCS != nil, m.Cards["GWCSMODEL"])
	}
	if m.Cards["INSTRUME"] != "NIRCAM" || m.Cards["DETECTOR"] != "NRCB1" || m.Cards["FILTER"] != "F187N" {
		t.Fatalf("nested metadata not extracted: %+v", m.Cards)
	}
}

func asdfTestFile(t *testing.T, name string) string {
	t.Helper()
	h := []byte("#ASDF 1.0.0\n#ASDF_STANDARD 1.6.0\ndata: !core/ndarray-1.0.0 {source: 0, datatype: float32, byteorder: little, shape: [2, 2]}\n...\n")
	b := make([]byte, 54+24)
	binary.BigEndian.PutUint32(b, 0xd3424c4b)
	binary.BigEndian.PutUint16(b[4:], 48)
	binary.BigEndian.PutUint64(b[14:], 16)
	binary.BigEndian.PutUint64(b[22:], 16)
	binary.BigEndian.PutUint64(b[30:], 16)
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, append(h, b...), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCollectScalarCardsFindsJWSTWCSInfo(t *testing.T) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte("meta:\n  wcsinfo:\n    crpix1: 12.5\n    crpix2: 13.5\n    crval1: 10.25\n    crval2: -4.5\n    cdelt1: -0.00001\n    cdelt2: 0.00001\n"), &root); err != nil {
		t.Fatal(err)
	}
	cards := map[string]string{}
	collectScalarCards(&root, cards)
	for key, want := range map[string]string{"CRPIX1": "12.5", "CRVAL2": "-4.5", "CDELT1": "-0.00001"} {
		if cards[key] != want {
			t.Fatalf("card %s=%q, want %q", key, cards[key], want)
		}
	}
}

func TestASDFReadPlaneHonorsCanceledContext(t *testing.T) {
	s, err := (ASDFDecoder{}).Open(context.Background(), asdfTestFile(t, "sample.bin"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.ReadPlane(ctx, PlaneID("asdf:data"), ReadOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestASDFMagicProbeIgnoresExtension(t *testing.T) {
	p := asdfTestFile(t, "sample.data")
	matched, err := (ASDFDecoder{}).Probe(p)
	if err != nil || !matched {
		t.Fatalf("matched=%v err=%v", matched, err)
	}
	if _, err := Open(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func TestCollectRomanCards(t *testing.T) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(`meta:
  telescope: ROMAN
  instrument: {detector: WFI07, name: WFI, optical_element: F146}
  exposure:
    exposure_time: 60.08694
    start_time: !time/time-1.4.0 2026-10-08T20:24:09.174
  observation: {program: 1028, visit: 1}
  photometry: {conversion_megajanskys: 0.2254}
  pointing: {dec_v1: -5.626, pa_v3: 89.97, ra_v1: 84.15}
`), &root); err != nil {
		t.Fatal(err)
	}
	cards := map[string]string{}
	collectRomanCards(&root, cards)
	want := map[string]string{
		"TELESCOP": "ROMAN", "INSTRUME": "WFI", "DETECTOR": "WFI07", "FILTER": "F146",
		"EXPTIME": "60.08694", "DATE-OBS": "2026-10-08T20:24:09.174", "PROGRAM": "1028",
		"PHOTMJSR": "0.2254", "BUNIT": "'DN/s'", "RA_V1": "84.15", "DEC_V1": "-5.626",
	}
	for k, v := range want {
		if cards[k] != v {
			t.Fatalf("card %s = %q, want %q", k, cards[k], v)
		}
	}

	var mapped yaml.Node
	if err := yaml.Unmarshal([]byte(`{base_format: datetime, value: '2026-12-05T01:09:12.792'}`), &mapped); err != nil {
		t.Fatal(err)
	}
	if got := romanTimeValue(mapped.Content[0]); got != "2026-12-05T01:09:12.792" {
		t.Fatalf("romanTimeValue(mapping) = %q", got)
	}
}

// tanMapper is an exact gnomonic (TAN) projection with a CD matrix, used as
// a known native mapper for linearWCSCards.
type tanMapper struct {
	crpix1, crpix2, crval1, crval2 float64
	cd                             [4]float64
}

func (m tanMapper) PixelToICRS(x, y float64) (float64, float64, error) {
	dx, dy := x+1-m.crpix1, y+1-m.crpix2
	xi := (m.cd[0]*dx + m.cd[1]*dy) * math.Pi / 180
	eta := (m.cd[2]*dx + m.cd[3]*dy) * math.Pi / 180
	a0, d0 := m.crval1*math.Pi/180, m.crval2*math.Pi/180
	den := math.Cos(d0) - eta*math.Sin(d0)
	ra := a0 + math.Atan2(xi, den)
	dec := math.Atan2(math.Sin(d0)+eta*math.Cos(d0), math.Hypot(xi, den))
	ra = math.Mod(ra*180/math.Pi+360, 360)
	return ra, dec * 180 / math.Pi, nil
}

func TestLinearWCSCardsRecoversExactTAN(t *testing.T) {
	const scale = 0.11 / 3600 // Roman WFI plate scale, degrees per pixel
	theta := 60 * math.Pi / 180
	cd := [4]float64{-scale * math.Cos(theta), scale * math.Sin(theta), scale * math.Sin(theta), scale * math.Cos(theta)}
	for _, tc := range []struct {
		name           string
		crval1, crval2 float64
	}{
		{"Orion", 83.6, -5.1},
		// The detector straddles RA 0/360; RA differences must wrap.
		{"RA wrap", 0.00005, 12},
		{"near pole", 140, 89.9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// CRPIX at the detector centre, so CRVAL is recovered exactly.
			native := tanMapper{crpix1: 2044.5, crpix2: 2044.5, crval1: tc.crval1, crval2: tc.crval2, cd: cd}
			cards := map[string]string{}
			if err := linearWCSCards(native, 4088, 4088, cards); err != nil {
				t.Fatalf("linearWCSCards: %v", err)
			}
			num := func(key string) float64 {
				v, err := strconv.ParseFloat(cards[key], 64)
				if err != nil {
					t.Fatalf("card %s = %q: %v", key, cards[key], err)
				}
				return v
			}
			if cards["CTYPE1"] != "RA---TAN" || cards["CTYPE2"] != "DEC--TAN" {
				t.Fatalf("CTYPE = %q/%q", cards["CTYPE1"], cards["CTYPE2"])
			}
			if num("CRPIX1") != 2044.5 || num("CRPIX2") != 2044.5 {
				t.Fatalf("CRPIX = %v/%v, want 2044.5", num("CRPIX1"), num("CRPIX2"))
			}
			if math.Abs(math.Remainder(num("CRVAL1")-tc.crval1, 360)) > 1e-10 || math.Abs(num("CRVAL2")-tc.crval2) > 1e-10 {
				t.Fatalf("CRVAL = %v/%v, want %v/%v", num("CRVAL1"), num("CRVAL2"), tc.crval1, tc.crval2)
			}
			for i, key := range []string{"CD1_1", "CD1_2", "CD2_1", "CD2_2"} {
				// 1e-5 relative is under 0.05 pixel across the detector
				// half-width; near the pole the RA cos(dec) linearisation
				// costs about 4e-6.
				if got := num(key); math.Abs(got-cd[i]) > 1e-5*scale {
					t.Fatalf("%s = %.12g, want %.12g", key, got, cd[i])
				}
			}
		})
	}
}

func TestLinearWCSCardsRejectsDegenerateInputs(t *testing.T) {
	native := tanMapper{crpix1: 1, crpix2: 1, crval1: 10, crval2: 10, cd: [4]float64{1e-5, 0, 0, 1e-5}}
	if err := linearWCSCards(native, 2, 100, map[string]string{}); err == nil {
		t.Fatalf("2-pixel-wide image accepted")
	}
	// Every pixel maps along one line on the sky: rank-1 CD.
	if err := linearWCSCards(lineMapper{}, 100, 100, map[string]string{}); err == nil {
		t.Fatalf("singular CD accepted")
	}
}

// lineMapper maps x+y onto a single great circle, so its Jacobian is singular.
type lineMapper struct{}

func (lineMapper) PixelToICRS(x, y float64) (float64, float64, error) {
	return 10 + (x+y)*1e-5, 10, nil
}

func TestASDFReadPlaneRejectsMissingArray(t *testing.T) {
	s := &asdfSource{document: &asdfio.Document{Arrays: map[string]asdfio.Array{}}}
	if _, err := s.ReadPlane(context.Background(), "asdf:err", ReadOptions{}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("ReadPlane on a missing array = %v, want an unavailable error", err)
	}
}
