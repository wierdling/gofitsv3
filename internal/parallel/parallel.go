// Package parallel runs loops over large slices on several goroutines.
package parallel

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// ChunkSize is the number of elements one call of a Chunks callback covers.
// It is fixed, not derived from the CPU count, so a reduction that combines
// per-chunk results in chunk order gives the same answer on every machine.
const ChunkSize = 1 << 18

// NumChunks returns how many chunks Chunks splits n elements into.
func NumChunks(n int) int {
	if n <= 0 {
		return 0
	}
	return (n + ChunkSize - 1) / ChunkSize
}

// Chunks calls fn(chunk, start, end) for consecutive ranges of [0, n), each
// ChunkSize long except the last, from several goroutines. fn must only write
// to data owned by its own range or its own chunk index. A single chunk runs
// on the calling goroutine.
func Chunks(n int, fn func(chunk, start, end int)) {
	chunks := NumChunks(n)
	if chunks == 0 {
		return
	}
	run := func(c int) {
		start := c * ChunkSize
		fn(c, start, min(start+ChunkSize, n))
	}
	workers := min(runtime.GOMAXPROCS(0), chunks)
	if workers <= 1 {
		for c := 0; c < chunks; c++ {
			run(c)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				c := int(next.Add(1)) - 1
				if c >= chunks {
					return
				}
				run(c)
			}
		}()
	}
	wg.Wait()
}

// Range calls fn(start, end) for consecutive ranges covering [0, n).
func Range(n int, fn func(start, end int)) {
	Chunks(n, func(_, start, end int) { fn(start, end) })
}
