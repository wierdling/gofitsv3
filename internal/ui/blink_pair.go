package ui

import (
	"image"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

// blinkPairInterval is the automatic blink period (about two flips a
// second).
const blinkPairInterval = 500 * time.Millisecond

// blinkPair alternates a set of image views between two image sets ("A" and
// "B"), automatically on a ticker or one flip at a time. All views flip
// together, so an overview and its star stamps always show the same side.
type blinkPair struct {
	mu       sync.Mutex
	views    []*canvas.Image
	a, b     []image.Image
	showB    bool
	auto     bool
	stop     chan struct{}
	onChange func(showB bool)
}

// newBlinkPair returns a blink controller over views; onChange, when set,
// is called on the UI thread after every flip.
func newBlinkPair(views []*canvas.Image, onChange func(showB bool)) *blinkPair {
	return &blinkPair{views: views, onChange: onChange}
}

// setImages replaces both image sets (one entry per view) and shows A.
// Call on the UI thread.
func (p *blinkPair) setImages(a, b []image.Image) {
	p.mu.Lock()
	p.a, p.b, p.showB = a, b, false
	p.mu.Unlock()
	p.draw()
}

// flip shows the other set. Call on the UI thread.
func (p *blinkPair) flip() {
	p.mu.Lock()
	p.showB = !p.showB
	p.mu.Unlock()
	p.draw()
}

// show selects set B (true) or A. Call on the UI thread.
func (p *blinkPair) show(b bool) {
	p.mu.Lock()
	p.showB = b
	p.mu.Unlock()
	p.draw()
}

func (p *blinkPair) draw() {
	p.mu.Lock()
	set, showB := p.a, p.showB
	if showB {
		set = p.b
	}
	p.mu.Unlock()
	for i, v := range p.views {
		var img image.Image
		if i < len(set) {
			img = set[i]
		}
		v.Image = img
		v.Refresh()
	}
	if p.onChange != nil {
		p.onChange(showB)
	}
}

// setAuto starts or stops automatic blinking.
func (p *blinkPair) setAuto(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on == p.auto {
		return
	}
	p.auto = on
	if !on {
		close(p.stop)
		p.stop = nil
		return
	}
	stop := make(chan struct{})
	p.stop = stop
	go func() {
		t := time.NewTicker(blinkPairInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				fyne.Do(func() {
					select {
					case <-stop:
					default:
						p.flip()
					}
				})
			}
		}
	}()
}

// close stops the ticker; call when the window closes.
func (p *blinkPair) close() { p.setAuto(false) }
