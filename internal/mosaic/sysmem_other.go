//go:build !windows && !linux

package mosaic

// totalSystemMemory returns 0: there is no memory probe for this platform, so
// the canvas limit falls back to canvasFallbackPixels.
func totalSystemMemory() uint64 {
	return 0
}

// processPeakWorkingSet returns 0: there is no peak-memory probe here.
func processPeakWorkingSet() uint64 {
	return 0
}
