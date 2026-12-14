package parallel

import (
	"sync/atomic"
	"testing"
)

func TestChunksCoversEveryElementOnceInFixedChunks(t *testing.T) {
	for _, n := range []int{0, 1, ChunkSize - 1, ChunkSize, ChunkSize + 1, 5*ChunkSize + 17} {
		seen := make([]int32, n)
		var calls atomic.Int64
		Chunks(n, func(chunk, start, end int) {
			calls.Add(1)
			if start != chunk*ChunkSize || end-start > ChunkSize || end > n || end <= start {
				t.Errorf("n=%d chunk %d covers [%d,%d)", n, chunk, start, end)
			}
			for i := start; i < end; i++ {
				atomic.AddInt32(&seen[i], 1)
			}
		})
		if int(calls.Load()) != NumChunks(n) {
			t.Fatalf("n=%d: %d calls, want %d", n, calls.Load(), NumChunks(n))
		}
		for i, c := range seen {
			if c != 1 {
				t.Fatalf("n=%d: element %d visited %d times", n, i, c)
			}
		}
	}
}

func TestRangeSumMatchesSerial(t *testing.T) {
	n := 3*ChunkSize + 5
	var total atomic.Int64
	Range(n, func(start, end int) {
		var s int64
		for i := start; i < end; i++ {
			s += int64(i)
		}
		total.Add(s)
	})
	if want := int64(n) * int64(n-1) / 2; total.Load() != want {
		t.Fatalf("sum = %d, want %d", total.Load(), want)
	}
}
