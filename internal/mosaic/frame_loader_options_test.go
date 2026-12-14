package mosaic

import (
	"testing"

	"gofitsv3/internal/fitsio"
)

func TestAlignStarExtractOptionsUndersampledOnlyForRoman(t *testing.T) {
	tests := []struct {
		name  string
		model string
		want  bool
	}{
		{"roman", "ROMAN_NATIVE_GWCS", true},
		{"nircam", "NIRCAM_NATIVE_GWCS", false},
		{"miri", "MIRI_NATIVE_GWCS", false},
		{"fits", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var in Input
			in.HDU.Header = fitsio.Header{Cards: map[string]string{}}
			if tt.model != "" {
				in.HDU.Header.Cards["GWCSMODEL"] = tt.model
			}
			if got := alignStarExtractOptions(in).UndersampledPSF; got != tt.want {
				t.Fatalf("UndersampledPSF = %v, want %v", got, tt.want)
			}
		})
	}
}

// Only ERR weighting reads the ERR/WHT planes in the final pass; the sky and
// separate-drizzle passes never do.
func TestPassOptionsSkipAuxPlanesOnlyWhenUnused(t *testing.T) {
	for _, tt := range []struct {
		mode WeightingMode
		skip bool
	}{{WeightUniform, true}, {WeightExposure, true}, {WeightERR, false}} {
		if got := (Options{WeightingMode: tt.mode}).finalPassOptions().skipAux; got != tt.skip {
			t.Fatalf("final pass with weighting %v: skipAux = %v, want %v", tt.mode, got, tt.skip)
		}
	}
	if !(Options{WeightingMode: WeightERR}).withoutAuxPlanes().skipAux {
		t.Fatal("withoutAuxPlanes did not set skipAux")
	}
}

// A Roman frame loaded without the ERR plane has the same science pixels.
func TestLoadFrameFromDiskRomanWithoutAux(t *testing.T) {
	path := romanFixturePath(t, "wfi01")
	inputs, err := LoadInputsMetadataFromPath(path)
	if err != nil {
		t.Fatalf("LoadInputsMetadataFromPath: %v", err)
	}
	sci, errPix, _, err := loadFrameFromDisk(inputs[0], true)
	if err != nil {
		t.Fatalf("loadFrameFromDisk: %v", err)
	}
	if len(errPix) != len(sci) {
		t.Fatalf("ERR plane has %d pixels, want %d", len(errPix), len(sci))
	}
	sciOnly, noErr, _, err := loadFrameFromDisk(inputs[0], false)
	if err != nil {
		t.Fatalf("loadFrameFromDisk without aux: %v", err)
	}
	if noErr != nil {
		t.Fatal("ERR plane returned although not requested")
	}
	if idx, ok := equalFloat32(sci, sciOnly, 0); !ok {
		t.Fatalf("science pixels differ at %d when ERR is skipped", idx)
	}
}
