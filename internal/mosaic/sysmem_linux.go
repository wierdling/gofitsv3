//go:build linux

package mosaic

import "os"

// totalSystemMemory returns the installed physical memory in bytes, or 0 when
// it cannot be determined.
func totalSystemMemory() uint64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMemInfoTotal(string(data))
}

// processPeakWorkingSet returns 0: there is no peak-memory probe here.
func processPeakWorkingSet() uint64 {
	return 0
}
