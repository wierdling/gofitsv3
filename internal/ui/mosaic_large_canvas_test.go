package ui

import (
	"strings"
	"testing"

	"gofitsv3/internal/mosaic"
)

func TestLargeCanvasMessage(t *testing.T) {
	const gib = 1 << 30
	info := mosaic.CanvasSizeInfo{Width: 50000, Height: 50000, Pixels: 2_500_000_000, OutputBytes: 20 * gib}

	t.Run("known system memory", func(t *testing.T) {
		info := info
		info.SystemBytes = 64 * gib
		msg := largeCanvasMessage(info)
		for _, want := range []string{"50000 x 50000 pixels (2500 megapixels)", "about 20.0 GB of memory; this system has 64 GB."} {
			if !strings.Contains(msg, want) {
				t.Errorf("message %q does not contain %q", msg, want)
			}
		}
	})

	t.Run("unknown system memory omits it", func(t *testing.T) {
		msg := largeCanvasMessage(info)
		if strings.Contains(msg, "this system has") {
			t.Errorf("message %q mentions system memory when it is unknown", msg)
		}
		if !strings.Contains(msg, "about 20.0 GB of memory.") {
			t.Errorf("message %q does not state the memory needed", msg)
		}
	})
}
