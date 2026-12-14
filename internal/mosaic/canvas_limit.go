package mosaic

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// canvasBytesPerPixel is the size of the two float32 output accumulators
	// (sums and weights) the final drizzle pass allocates for the canvas.
	canvasBytesPerPixel = 8
	// canvasMemoryNum/canvasMemoryDen is the share of physical memory the
	// accumulators may take: three quarters. The rest covers frame loading,
	// the CR passes, the FITS write, the preview and the rest of the system.
	canvasMemoryNum = 3
	canvasMemoryDen = 4
	// canvasFallbackPixels is the limit when physical memory is unknown
	// (~2 GB per float32 buffer).
	canvasFallbackPixels = 500_000_000
	// canvasConfirmPixels is the size above which a canvas that still fits in
	// memory needs Options.ConfirmLargeCanvas to approve it. A canvas this
	// large is more often a bad WCS solution than a real mosaic.
	canvasConfirmPixels = 2_000_000_000
)

// CanvasSizeInfo describes an output canvas that needs confirmation.
type CanvasSizeInfo struct {
	Width, Height int
	Pixels        int64
	// OutputBytes is the memory the output accumulators need.
	OutputBytes int64
	// SystemBytes is the installed physical memory, 0 when unknown.
	SystemBytes uint64
}

// systemMemoryBytes is a variable so tests can substitute a fixed machine size.
var systemMemoryBytes = totalSystemMemory

// canvasPixelLimit returns the largest output canvas, in pixels, allowed on a
// machine with totalRAM bytes of physical memory.
func canvasPixelLimit(totalRAM uint64) int64 {
	if totalRAM == 0 {
		return canvasFallbackPixels
	}
	return int64(totalRAM / canvasMemoryDen * canvasMemoryNum / canvasBytesPerPixel)
}

// checkCanvasSize rejects a canvas whose accumulators would not fit in memory
// and asks Options.ConfirmLargeCanvas about one that fits but is unusually
// large. It returns ErrCancelled when the confirmation is declined.
func checkCanvasSize(width, height int, options Options) error {
	pixels := int64(width) * int64(height)
	total := systemMemoryBytes()
	limit := canvasPixelLimit(total)
	outputBytes := pixels * canvasBytesPerPixel
	if pixels > limit {
		return fmt.Errorf("output canvas too large (%dx%d = %d pixels, %.1f GB of output buffers; the limit on this system is %d pixels); lower the output scale, or check for a misaligned or badly-WCS'd input frame",
			width, height, pixels, bytesToGB(outputBytes), limit)
	}
	if pixels <= canvasConfirmPixels {
		return nil
	}
	if options.ConfirmLargeCanvas == nil {
		return fmt.Errorf("output canvas very large (%dx%d = %d pixels, %.1f GB of output buffers); check for a misaligned or badly-WCS'd input frame",
			width, height, pixels, bytesToGB(outputBytes))
	}
	info := CanvasSizeInfo{Width: width, Height: height, Pixels: pixels, OutputBytes: outputBytes, SystemBytes: total}
	if !options.ConfirmLargeCanvas(info) {
		return ErrCancelled
	}
	return nil
}

func bytesToGB(n int64) float64 {
	return float64(n) / (1 << 30)
}

// parseMemInfoTotal returns the MemTotal value of a /proc/meminfo document in
// bytes, or 0 when it is absent or malformed.
func parseMemInfoTotal(meminfo string) uint64 {
	for _, line := range strings.Split(meminfo, "\n") {
		rest, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}
	return 0
}
