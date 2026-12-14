package mosaic

import "fmt"

// preparedFrame is one frame's prepared pixels, or the error from loading it.
type preparedFrame struct {
	sci, errPix, whtPix []float32
	// grid is the frame's pixel-map grid, built while the frame loads; nil
	// when the frame keeps the exact mapping.
	grid *pixelMapGrid
	err  error
}

// framePrefetcher loads frames in order on one goroutine, one frame ahead of
// the consumer: while the consumer works on frame k, frame k+1 is loading, and
// loading pauses until frame k+1 is taken. Peak memory is therefore one frame
// more than loading inline.
type framePrefetcher struct {
	frames chan preparedFrame
	stop   chan struct{}
	done   chan struct{}
}

// startFramePrefetch starts loading frames 0..n-1 with load. Loading stops
// after the first frame that returns an error, which the consumer receives at
// that frame's position.
func startFramePrefetch(n int, load func(slot int) preparedFrame) *framePrefetcher {
	f := &framePrefetcher{
		frames: make(chan preparedFrame),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go func() {
		defer close(f.done)
		defer close(f.frames)
		for slot := 0; slot < n; slot++ {
			select {
			case <-f.stop:
				return
			default:
			}
			frame := load(slot)
			select {
			case f.frames <- frame:
			case <-f.stop:
				return
			}
			if frame.err != nil {
				return
			}
		}
	}()
	return f
}

// next returns the next frame in order, waiting for it to load.
func (f *framePrefetcher) next() preparedFrame {
	frame, ok := <-f.frames
	if !ok {
		return preparedFrame{err: fmt.Errorf("frame prefetch: no more frames")}
	}
	return frame
}

// close stops loading and waits for the loader goroutine to exit, so no load
// is still running when the caller returns. It is safe to call once.
func (f *framePrefetcher) close() {
	close(f.stop)
	<-f.done
}
