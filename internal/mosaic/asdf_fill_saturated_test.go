package mosaic

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// writeSyntheticASDFPlanes writes a 3-column ASDF with uncompressed data, dq
// and err blocks, using literal ASDF 1.6 block framing.
func writeSyntheticASDFPlanes(t *testing.T, data []float32, dq []uint32, errPix []float32) string {
	t.Helper()
	const width = 3
	height := len(data) / width
	block := func(payload []byte) []byte {
		b := make([]byte, 54, 54+len(payload))
		b[0], b[1], b[2], b[3] = 0xd3, 0x42, 0x4c, 0x4b
		binary.BigEndian.PutUint16(b[4:], 48)
		for _, at := range []int{14, 22, 30} {
			binary.BigEndian.PutUint64(b[at:], uint64(len(payload)))
		}
		return append(b, payload...)
	}
	floats := func(v []float32) []byte {
		out := make([]byte, 0, 4*len(v))
		for _, f := range v {
			out = binary.LittleEndian.AppendUint32(out, math.Float32bits(f))
		}
		return out
	}
	dqBytes := make([]byte, 0, 4*len(dq))
	for _, v := range dq {
		dqBytes = binary.LittleEndian.AppendUint32(dqBytes, v)
	}
	shape := "[" + string(rune('0'+height)) + ", 3]"
	file := []byte("#ASDF 1.0.0\n#ASDF_STANDARD 1.6.0\nasdf_standard: 1.6.0\n" +
		"data: !core/ndarray-1.0.0 {source: 0, datatype: float32, byteorder: little, shape: " + shape + "}\n" +
		"dq: !core/ndarray-1.0.0 {source: 1, datatype: uint32, byteorder: little, shape: " + shape + "}\n" +
		"err: !core/ndarray-1.0.0 {source: 2, datatype: float32, byteorder: little, shape: " + shape + "}\n...\n")
	file = append(file, block(floats(data))...)
	file = append(file, block(dqBytes)...)
	file = append(file, block(floats(errPix))...)
	path := filepath.Join(t.TempDir(), "sat_cal.asdf")
	if err := os.WriteFile(path, file, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A SATURATED|DO_NOT_USE pixel is NaN by default and takes the value and ERR
// of the brightest usable adjacent pixel when filling is on. Other excluded
// pixels stay NaN.
func TestLoadASDFPlanesFillsSaturatedCores(t *testing.T) {
	data := []float32{1, 2, 3, 4, 99, 9, 7, 8, 50, 1000, 1, 1}
	// 4: saturated in every read. 5: brightest neighbour, but ERR is infinite.
	// 6: DO_NOT_USE only. 7: partly saturated but usable. 8: saturated
	// NON_SCIENCE pixel. 9: frame maximum, not adjacent to the core.
	dq := []uint32{0, 0, 0, 0, 3, 0, 1, 2, 515, 0, 0, 0}
	errIn := []float32{.1, .2, .3, .4, .5, float32(math.Inf(1)), .7, .8, .9, 1, 1.1, 1.2}
	path := writeSyntheticASDFPlanes(t, data, dq, errIn)

	sci, _, excluded, err := loadASDFPlanes(path, true, true)
	if err != nil {
		t.Fatalf("loadASDFPlanes: %v", err)
	}
	for _, i := range []int{4, 6, 8} {
		if !excluded[i] || !math.IsNaN(float64(sci[i])) {
			t.Fatalf("default load: pixel %d = %v excluded=%v, want NaN and excluded", i, sci[i], excluded[i])
		}
	}

	sci, errPix, excluded, err := loadASDFPlanesFill(path, true, true, true)
	if err != nil {
		t.Fatalf("loadASDFPlanesFill: %v", err)
	}
	if sci[4] != 8 || errPix[4] != errIn[7] || excluded[4] {
		t.Fatalf("filled core = %v err=%v excluded=%v, want 8, %v, false", sci[4], errPix[4], excluded[4], errIn[7])
	}
	for _, i := range []int{6, 8} {
		if !excluded[i] || !math.IsNaN(float64(sci[i])) {
			t.Fatalf("fill load: pixel %d = %v excluded=%v, want NaN and excluded", i, sci[i], excluded[i])
		}
	}
	for _, i := range []int{0, 1, 2, 3, 5, 7, 9, 10, 11} {
		if sci[i] != data[i] || errPix[i] != errIn[i] || excluded[i] {
			t.Fatalf("fill load changed valid pixel %d: %v err=%v excluded=%v", i, sci[i], errPix[i], excluded[i])
		}
	}

	_, _, maskOnly, err := loadASDFPlanesFill(path, false, false, true)
	if err != nil {
		t.Fatalf("mask-only load: %v", err)
	}
	for i := range maskOnly {
		if maskOnly[i] != excluded[i] {
			t.Fatalf("mask-only load differs at pixel %d", i)
		}
	}
}

// With no usable adjacent pixel to copy, saturated cores stay excluded.
func TestLoadASDFPlanesFillWithoutValidPixelKeepsCoresExcluded(t *testing.T) {
	path := writeSyntheticASDFPlanes(t, []float32{5, 6, 7}, []uint32{3, 1, 3}, []float32{1, 1, 1})
	sci, _, excluded, err := loadASDFPlanesFill(path, true, false, true)
	if err != nil {
		t.Fatalf("loadASDFPlanesFill: %v", err)
	}
	for i := range sci {
		if !excluded[i] || !math.IsNaN(float64(sci[i])) {
			t.Fatalf("pixel %d = %v excluded=%v, want NaN and excluded", i, sci[i], excluded[i])
		}
	}
}
