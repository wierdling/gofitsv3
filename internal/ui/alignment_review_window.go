package ui

import (
	"fmt"
	"image"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"

	"gofitsv3/internal/mosaic"
)

const (
	// alignmentReviewMaxSide is the longer side, in pixels, of the overlap
	// view.
	alignmentReviewMaxSide = 900
	alignmentStampView     = 132
)

// alignmentReviewFrame is everything the review window shows for one row.
type alignmentReviewFrame struct {
	pair     *mosaic.AlignmentPairImages
	baseName string
	err      error
}

// alignmentReviewBase is the image a row is compared against, and where it
// lands.
type alignmentReviewBase struct {
	input     mosaic.Input
	placement mosaic.AlignmentPlacement
	name      string
}

// alignmentReference returns the input whose pixel grid the run's
// corrections are expressed in: the external reference, or the run's first
// input.
func alignmentReference(rows []alignmentResultRow, snapshot alignmentInputSnapshot) (mosaic.Input, bool) {
	if snapshot.reference != nil {
		return *snapshot.reference, true
	}
	if len(rows) > 0 && rows[0].stateIdx >= 0 && rows[0].stateIdx < len(snapshot.inputs) {
		return snapshot.inputs[rows[0].stateIdx], true
	}
	return mosaic.Input{}, false
}

// placementOfState is where workspace input idx lands after this run: its
// new result when the run aligned it, else its current placement.
func (u *alignmentResultsUI) placementOfState(idx int) mosaic.AlignmentPlacement {
	for _, r := range u.model.rows {
		if r.stateIdx == idx && r.result.Applied {
			return mosaic.PlacementOfResult(r.result)
		}
	}
	return mosaic.PlacementOfInput(u.snapshot.inputs[idx])
}

// reviewBase picks the image row i is compared against: the image it was
// fitted to, or for a pooled reference the reference frame that overlaps it
// most.
func (u *alignmentResultsUI) reviewBase(i int) (alignmentReviewBase, error) {
	row := u.model.rows[i]
	s := u.snapshot
	switch row.base {
	case alignmentBaseInput:
		if row.baseStateIdx >= 0 && row.baseStateIdx < len(s.inputs) {
			return alignmentReviewBase{s.inputs[row.baseStateIdx], u.placementOfState(row.baseStateIdx), mosaic.InputLabel(s.inputs[row.baseStateIdx])}, nil
		}
	case alignmentBaseExternal:
		if s.reference != nil {
			return alignmentReviewBase{*s.reference, mosaic.PlacementOfInput(*s.reference), mosaic.InputLabel(*s.reference)}, nil
		}
	}
	// Pooled or unknown: the reference frame overlapping the target most.
	target := mosaic.PlacementOfResult(row.result)
	var best alignmentReviewBase
	bestArea := 0.0
	consider := func(in mosaic.Input, p mosaic.AlignmentPlacement) {
		if a := mosaic.AlignmentOverlapArea(u.ref, row.target, target, in, p); a > bestArea {
			best, bestArea = alignmentReviewBase{in, p, mosaic.InputLabel(in)}, a
		}
	}
	if s.reference != nil {
		consider(*s.reference, mosaic.PlacementOfInput(*s.reference))
	}
	for k, r := range u.model.rows {
		if k != i && r.result.Applied && !alignmentFitted(r.result) && r.stateIdx >= 0 && r.stateIdx < len(s.inputs) {
			consider(s.inputs[r.stateIdx], u.placementOfState(r.stateIdx))
		}
	}
	if bestArea == 0 {
		return best, fmt.Errorf("no reference frame overlaps %s", u.model.names[i])
	}
	return best, nil
}

// renderReview renders row i off the UI thread.
func (u *alignmentResultsUI) renderReview(i int) alignmentReviewFrame {
	base, err := u.reviewBase(i)
	if err != nil {
		return alignmentReviewFrame{err: err}
	}
	row := u.model.rows[i]
	var stars [][2]float64
	for _, r := range alignmentResiduals(row.result) {
		stars = append(stars, [2]float64{r.X, r.Y})
	}
	pair, err := mosaic.RenderAlignmentPair(u.ref, row.target, mosaic.PlacementOfResult(row.result), base.input, base.placement, stars, alignmentReviewMaxSide)
	return alignmentReviewFrame{pair: pair, baseName: base.name, err: err}
}

// alignmentReviewCache renders rows in the background, once each.
type alignmentReviewCache struct {
	mu     sync.Mutex
	frames map[int]alignmentReviewFrame
	wait   map[int]chan struct{}
	render func(int) alignmentReviewFrame
}

// get returns row i's frame, calling done on the UI thread when it is
// ready (at once when cached).
func (c *alignmentReviewCache) get(i int, done func(alignmentReviewFrame)) {
	c.mu.Lock()
	if f, ok := c.frames[i]; ok {
		c.mu.Unlock()
		done(f)
		return
	}
	ch, running := c.wait[i]
	if !running {
		ch = make(chan struct{})
		c.wait[i] = ch
	}
	c.mu.Unlock()
	if !running {
		go func() {
			f := c.render(i)
			c.mu.Lock()
			c.frames[i] = f
			delete(c.wait, i)
			c.mu.Unlock()
			close(ch)
		}()
	}
	if done != nil {
		go func() {
			<-ch
			c.mu.Lock()
			f := c.frames[i]
			c.mu.Unlock()
			fyne.Do(func() { done(f) })
		}()
	}
}

// showAlignmentReviewWindow steps through the Needs review rows, blinking
// each frame against the image it was aligned to. Accept and Reject set the
// row's Apply check in the results window. Call on the UI thread.
func (ws *mosaicWorkspace) showAlignmentReviewWindow(u *alignmentResultsUI) {
	m := u.model
	items := append([]int(nil), m.review...)
	if len(items) == 0 {
		return
	}
	if !u.hasRef {
		return
	}
	cache := &alignmentReviewCache{frames: map[int]alignmentReviewFrame{}, wait: map[int]chan struct{}{}, render: u.renderReview}

	w := fyne.CurrentApp().NewWindow("Review Alignments")
	title := widget.NewLabel("")
	title.TextStyle = fyne.TextStyle{Bold: true}
	reasons := widget.NewLabel("")
	reasons.Wrapping = fyne.TextWrapWord
	reasons.Importance = widget.WarningImportance
	showing := widget.NewLabel("")
	decision := widget.NewLabel("")
	busy := widget.NewProgressBarInfinite()
	busy.Hide()
	message := widget.NewLabel("")
	message.Wrapping = fyne.TextWrapWord
	message.Hide()

	overview := canvas.NewImageFromImage(nil)
	overview.FillMode = canvas.ImageFillContain
	overview.ScaleMode = canvas.ImageScaleFastest
	overview.SetMinSize(fyne.NewSize(560, 560))
	stampViews := make([]*canvas.Image, 9)
	stampObjs := make([]fyne.CanvasObject, 9)
	for k := range stampViews {
		v := canvas.NewImageFromImage(nil)
		v.FillMode = canvas.ImageFillContain
		v.ScaleMode = canvas.ImageScalePixels
		v.SetMinSize(fyne.NewSize(alignmentStampView, alignmentStampView))
		stampViews[k], stampObjs[k] = v, v
	}
	plot := canvas.NewImageFromImage(nil)
	plot.FillMode = canvas.ImageFillContain
	plot.SetMinSize(fyne.NewSize(456, 264))

	var baseName string
	blink := newBlinkPair(append([]*canvas.Image{overview}, stampViews...), func(showB bool) {
		if showB {
			showing.SetText("Showing: " + baseName + " (base)")
		} else {
			showing.SetText("Showing: this frame, aligned")
		}
	})
	autoCheck := widget.NewCheck("Blink", func(on bool) { blink.setAuto(on) })
	flipBtn := widget.NewButton("Flip A/B", func() { blink.flip() })

	pos := 0
	var show func()
	updateDecision := func() {
		i := items[pos]
		if m.checked[i] {
			decision.SetText("Will be applied")
		} else {
			decision.SetText("Will not be applied")
		}
	}
	show = func() {
		i := items[pos]
		title.SetText(fmt.Sprintf("%d of %d: %s", pos+1, len(items), m.names[i]))
		reasons.SetText(strings.Join(m.verdicts[i].Reasons, "; ") + "\n" + alignmentRowSummary(m.rows[i].result))
		plot.Image = alignmentPlotImage(m.rows[i].result)
		plot.Refresh()
		updateDecision()
		busy.Show()
		message.Hide()
		want := pos
		cache.get(i, func(f alignmentReviewFrame) {
			if pos != want {
				return // the user moved on
			}
			busy.Hide()
			if f.err != nil {
				message.SetText("Cannot show this frame: " + f.err.Error())
				message.Show()
				blink.setImages(nil, nil)
				return
			}
			baseName = f.baseName
			a := []image.Image{f.pair.Target}
			b := []image.Image{f.pair.Base}
			for k := range f.pair.TargetStamps {
				a = append(a, f.pair.TargetStamps[k])
				b = append(b, f.pair.BaseStamps[k])
			}
			blink.setImages(a, b)
		})
		// Prefetch the next item while the user looks at this one.
		if pos+1 < len(items) {
			cache.get(items[pos+1], nil)
		}
	}
	move := func(step int) {
		if p := pos + step; p >= 0 && p < len(items) {
			pos = p
			show()
		}
	}
	decide := func(apply bool) {
		u.setChecked(items[pos], apply)
		updateDecision()
		if pos+1 < len(items) {
			move(1)
		}
	}
	prevBtn := widget.NewButton("Previous", func() { move(-1) })
	nextBtn := widget.NewButton("Next", func() { move(1) })
	acceptBtn := widget.NewButton("Accept", func() { decide(true) })
	acceptBtn.Importance = widget.HighImportance
	rejectBtn := widget.NewButton("Reject", func() { decide(false) })

	header := container.NewVBox(title, reasons, container.NewHBox(showing, decision), busy, message)
	right := container.NewVBox(widget.NewLabel("Star close-ups"), container.NewGridWithColumns(3, stampObjs...), widget.NewLabel("Residuals"), plot)
	footer := container.NewHBox(prevBtn, nextBtn, autoCheck, flipBtn, layout.NewSpacer(), rejectBtn, acceptBtn)
	w.SetContent(container.NewBorder(header, footer, nil, right, overview))
	w.SetOnClosed(func() { blink.close() })
	w.Resize(fyne.NewSize(1100, 820))
	show()
	autoCheck.SetChecked(true)
	w.Show()
}
