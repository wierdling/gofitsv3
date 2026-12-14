package mosaic

import (
	"errors"
	"strings"
	"testing"
)

const testGiB = uint64(1) << 30

func TestCanvasPixelLimit(t *testing.T) {
	tests := []struct {
		name     string
		totalRAM uint64
		want     int64
	}{
		{name: "unknown memory uses fallback", totalRAM: 0, want: canvasFallbackPixels},
		{name: "8 GiB", totalRAM: 8 * testGiB, want: 805_306_368},
		{name: "12 GiB", totalRAM: 12 * testGiB, want: 1_207_959_552},
		{name: "64 GiB", totalRAM: 64 * testGiB, want: 6_442_450_944},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := canvasPixelLimit(tt.totalRAM); got != tt.want {
				t.Errorf("canvasPixelLimit(%d) = %d, want %d", tt.totalRAM, got, tt.want)
			}
		})
	}
}

func withSystemMemory(t *testing.T, bytes uint64) {
	t.Helper()
	prev := systemMemoryBytes
	systemMemoryBytes = func() uint64 { return bytes }
	t.Cleanup(func() { systemMemoryBytes = prev })
}

func TestCheckCanvasSizeAgainstMemory(t *testing.T) {
	tests := []struct {
		name          string
		totalRAM      uint64
		width, height int
		wantErr       string
	}{
		{name: "682 MP fits in 12 GiB", totalRAM: 12 * testGiB, width: 26219, height: 26013},
		{name: "682 MP exceeds 4 GiB", totalRAM: 4 * testGiB, width: 26219, height: 26013, wantErr: "output canvas too large (26219x26013 = 682034847 pixels"},
		{name: "unknown memory keeps 500 MP limit", totalRAM: 0, width: 25000, height: 20001, wantErr: "output canvas too large"},
		{name: "unknown memory allows 500 MP", totalRAM: 0, width: 25000, height: 20000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withSystemMemory(t, tt.totalRAM)
			err := checkCanvasSize(tt.width, tt.height, Options{})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("checkCanvasSize error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("checkCanvasSize error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestCheckCanvasSizeConfirmsVeryLargeCanvas(t *testing.T) {
	const width, height = 50000, 50000 // 2,500 MP: above the confirm size, fits in 64 GiB
	withSystemMemory(t, 64*testGiB)

	t.Run("accepted", func(t *testing.T) {
		var got CanvasSizeInfo
		opts := Options{ConfirmLargeCanvas: func(info CanvasSizeInfo) bool {
			got = info
			return true
		}}
		if err := checkCanvasSize(width, height, opts); err != nil {
			t.Fatalf("checkCanvasSize error = %v, want nil", err)
		}
		want := CanvasSizeInfo{Width: width, Height: height, Pixels: 2_500_000_000, OutputBytes: 20_000_000_000, SystemBytes: 64 * testGiB}
		if got != want {
			t.Errorf("confirm info = %+v, want %+v", got, want)
		}
	})

	t.Run("declined returns ErrCancelled", func(t *testing.T) {
		opts := Options{ConfirmLargeCanvas: func(CanvasSizeInfo) bool { return false }}
		if err := checkCanvasSize(width, height, opts); !errors.Is(err, ErrCancelled) {
			t.Fatalf("checkCanvasSize error = %v, want ErrCancelled", err)
		}
	})

	t.Run("no callback is an error", func(t *testing.T) {
		err := checkCanvasSize(width, height, Options{})
		if err == nil || !strings.Contains(err.Error(), "output canvas very large") {
			t.Fatalf("checkCanvasSize error = %v, want very-large error", err)
		}
	})

	t.Run("not asked below the confirm size", func(t *testing.T) {
		opts := Options{ConfirmLargeCanvas: func(CanvasSizeInfo) bool {
			t.Error("ConfirmLargeCanvas called for a canvas below the confirm size")
			return false
		}}
		if err := checkCanvasSize(40000, 40000, opts); err != nil {
			t.Fatalf("checkCanvasSize error = %v, want nil", err)
		}
	})
}

func TestParseMemInfoTotal(t *testing.T) {
	tests := []struct {
		name    string
		meminfo string
		want    uint64
	}{
		{name: "typical", meminfo: "MemTotal:       12345678 kB\nMemFree:         1000 kB\n", want: 12345678 * 1024},
		{name: "not first line", meminfo: "MemFree: 1 kB\nMemTotal: 2048 kB\n", want: 2048 * 1024},
		{name: "missing", meminfo: "MemFree: 1 kB\n", want: 0},
		{name: "malformed", meminfo: "MemTotal: lots kB\n", want: 0},
		{name: "empty value", meminfo: "MemTotal:\n", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseMemInfoTotal(tt.meminfo); got != tt.want {
				t.Errorf("parseMemInfoTotal = %d, want %d", got, tt.want)
			}
		})
	}
}
