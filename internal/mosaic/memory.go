package mosaic

import (
	"os"
	"runtime"
	"runtime/debug"
)

// memoryLimitNum/memoryLimitDen is the share of physical memory the Go heap
// may use before the collector works harder to stay under it: four fifths.
const (
	memoryLimitNum = 4
	memoryLimitDen = 5
)

// memoryLimitFor returns the Go soft memory limit for a machine with totalRAM
// bytes of physical memory, or 0 when the size is unknown.
func memoryLimitFor(totalRAM uint64) int64 {
	if totalRAM == 0 {
		return 0
	}
	return int64(totalRAM / memoryLimitDen * memoryLimitNum)
}

// ApplyMemoryLimit sets the Go runtime's soft memory limit from the installed
// physical memory so the heap is collected before it outgrows the machine.
// Without it the default collector lets the heap reach about twice the live
// data, which at mosaic sizes is several canvas planes of dead memory. It
// leaves a GOMEMLIMIT set in the environment alone and does nothing when the
// memory size is unknown. It returns the limit applied, or 0.
func ApplyMemoryLimit() int64 {
	if os.Getenv("GOMEMLIMIT") != "" {
		return 0
	}
	limit := memoryLimitFor(systemMemoryBytes())
	if limit <= 0 {
		return 0
	}
	debug.SetMemoryLimit(limit)
	return limit
}

// ReleaseMemory collects garbage and returns freed memory to the operating
// system. Call it after dropping canvas-size buffers and before allocating new
// ones; it takes a noticeable fraction of a second on a large heap, so it is
// for stage boundaries only.
func ReleaseMemory() {
	runtime.GC()
	debug.FreeOSMemory()
}

// LogMemory writes one memory line to the debug log for a phase outside
// Build (the workspace's preview and save steps).
func LogMemory(phase string) {
	logMemStats(phase)
}

// BuildMemoryEstimate is the approximate memory Build needs, in bytes.
type BuildMemoryEstimate struct {
	// CRPasses is the peak of the cosmic-ray passes: the median model plus
	// the worker buffers.
	CRPasses int64
	// FinalPass is the peak of the final drizzle: the output accumulators,
	// the CR masks, the loaded frames and any diagnostic planes.
	FinalPass int64
	// Result is what the returned Result keeps.
	Result int64
	// Peak is the largest of the above.
	Peak int64
}

// EstimateBuildMemory estimates Build's memory for a width x height canvas
// made from frames inputs of framePixels pixels each. It counts the buffers
// Build allocates itself, not the workspace's preview.
func EstimateBuildMemory(width, height, frames int, framePixels int64, options Options) BuildMemoryEstimate {
	plane := int64(width) * int64(height) * 4
	var est BuildMemoryEstimate

	crActive := options.CRMethod == CRMethodDrizzle && frames > 1
	if crActive {
		workers := int64(cpuWorkers()) * 21 * framePixels
		if budget := crWorkerMemBudget(width, height); workers > budget {
			workers = budget
		}
		est.CRPasses = plane + workers
	}

	// Two accumulators, and the current and prefetched frame (science, ERR
	// and a decode scratch plane each).
	est.FinalPass = 2*plane + 2*12*framePixels
	if crActive {
		est.FinalPass += int64(frames) * (framePixels + 7) / 8
	}
	est.Result = plane
	if options.KeepWeights || options.DiagnosticProducts {
		est.Result += plane
	}
	if options.DiagnosticProducts {
		// NContrib, Context, CRMask, DQ, SkyModel, Seam and one context
		// plane per 32 inputs; the seam map adds two float64 planes while
		// it is built.
		diag := (6 + int64((frames+31)/32)) * plane
		est.FinalPass += diag + 4*plane
		est.Result += diag
	}
	est.Peak = max(est.CRPasses, est.FinalPass, est.Result)
	return est
}
