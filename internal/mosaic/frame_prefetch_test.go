package mosaic

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFramePrefetchDeliversInOrderOneAhead(t *testing.T) {
	const n = 6
	var started int32
	f := startFramePrefetch(n, func(slot int) preparedFrame {
		atomic.AddInt32(&started, 1)
		return preparedFrame{sci: []float32{float32(slot)}}
	})
	defer f.close()
	for slot := 0; slot < n; slot++ {
		frame := f.next()
		if frame.err != nil || len(frame.sci) != 1 || frame.sci[0] != float32(slot) {
			t.Fatalf("frame %d = %+v", slot, frame)
		}
		// Give the loader time to run ahead if it were unbounded.
		time.Sleep(5 * time.Millisecond)
		if got := atomic.LoadInt32(&started); int(got) > slot+2 {
			t.Fatalf("after taking frame %d, %d loads had started; want at most one frame of lookahead", slot, got)
		}
	}
	if frame := f.next(); frame.err == nil {
		t.Fatal("next past the last frame returned no error")
	}
}

func TestFramePrefetchReportsErrorAtItsFrameAndStops(t *testing.T) {
	boom := errors.New("boom")
	var loads int32
	f := startFramePrefetch(10, func(slot int) preparedFrame {
		atomic.AddInt32(&loads, 1)
		if slot == 3 {
			return preparedFrame{err: boom}
		}
		return preparedFrame{sci: []float32{float32(slot)}}
	})
	for slot := 0; slot < 3; slot++ {
		if frame := f.next(); frame.err != nil {
			t.Fatalf("frame %d failed early: %v", slot, frame.err)
		}
	}
	if frame := f.next(); !errors.Is(frame.err, boom) {
		t.Fatalf("frame 3 error = %v, want boom", frame.err)
	}
	f.close()
	if got := atomic.LoadInt32(&loads); got != 4 {
		t.Fatalf("%d loads ran, want 4 (nothing after the failing frame)", got)
	}
}

func TestFramePrefetchCloseStopsLoader(t *testing.T) {
	var loads int32
	f := startFramePrefetch(100, func(slot int) preparedFrame {
		atomic.AddInt32(&loads, 1)
		return preparedFrame{}
	})
	f.next()
	f.close()
	select {
	case <-f.done:
	default:
		t.Fatal("loader goroutine still running after close")
	}
	after := atomic.LoadInt32(&loads)
	time.Sleep(10 * time.Millisecond)
	if got := atomic.LoadInt32(&loads); got != after || got > 3 {
		t.Fatalf("loads continued after close: %d then %d", after, got)
	}
}

// A frame that fails to load in the final pass is reported by name, and the
// build stops without loading later frames beyond the one-frame lookahead.
func TestBuildReportsFailingFrameInOrder(t *testing.T) {
	inputs := make([]Input, 6)
	for i := range inputs {
		inputs[i] = makeInput(fmt.Sprintf("f%d_flc.fits", i), 4, 4, filledPixels(4, 4, float32(100+i)), headerWithCRPIX(10, 10))
	}
	stripped, loader := stripPixels(inputs)
	var loads int32
	opts := Options{Scale: 1, FrameLoader: func(in Input) ([]float32, []float32, error) {
		atomic.AddInt32(&loads, 1)
		if in.Path == "f2_flc.fits" {
			return nil, nil, errors.New("disk gone")
		}
		return loader(in)
	}}
	_, err := Build(stripped, opts)
	if err == nil || !strings.Contains(err.Error(), "f2_flc.fits") || !strings.Contains(err.Error(), "disk gone") {
		t.Fatalf("Build error = %v, want the failing frame f2_flc.fits", err)
	}
	if got := atomic.LoadInt32(&loads); got > 3 {
		t.Fatalf("%d frames were loaded, want at most 3 (f0, f1 and the failing f2)", got)
	}
}
