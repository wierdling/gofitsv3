package ui

import (
	"image"
	"image/color"
	"testing"

	"fyne.io/fyne/v2/canvas"
	fynetest "fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/mosaic"
)

func newTestMosaicWorkspaceForMemory(t *testing.T) *mosaicWorkspace {
	t.Helper()
	app := fynetest.NewApp()
	t.Cleanup(app.Quit)
	ws := &mosaicWorkspace{app: app, state: &mosaicState{}}
	ws.preview = canvas.NewImageFromImage(image.NewRGBA(image.Rect(0, 0, 64, 32)))
	ws.statsLabel = widget.NewLabel("stats")
	ws.mosaicHistogram = canvas.NewRasterWithPixels(func(_, _, _, _ int) color.Color { return color.Black })
	ws.saveBtn = widget.NewButton("Save", nil)
	ws.sendToExamineBtn = widget.NewButton("Send", nil)
	return ws
}

func TestResetPreviewReleasesResultPreviewAndStarMapSnapshot(t *testing.T) {
	ws := newTestMosaicWorkspaceForMemory(t)
	result := &mosaic.Result{Width: 64, Height: 32, Pixels: make([]float32, 64*32)}
	ws.state.result = result
	ws.state.resultName = "old.fits"
	ws.starMapBuildResult = result
	ws.starMapBuildEvidence = &mosaic.StarMapEvidence{}
	ws.mosaicBins[3] = 7

	ws.resetPreview()

	if ws.state.result != nil || ws.starMapBuildResult != nil || ws.starMapBuildEvidence != nil {
		t.Fatalf("result still referenced: state=%v starMap=%v evidence=%v", ws.state.result, ws.starMapBuildResult, ws.starMapBuildEvidence)
	}
	if b := ws.preview.Image.Bounds(); b.Dx() >= 64 {
		t.Fatalf("preview image still %v, want the blank image", b)
	}
	if !ws.saveBtn.Disabled() || !ws.sendToExamineBtn.Disabled() {
		t.Fatalf("save disabled=%v send disabled=%v, want both disabled", ws.saveBtn.Disabled(), ws.sendToExamineBtn.Disabled())
	}
	if ws.mosaicBins != ([256]int{}) || ws.state.resultName != "" {
		t.Fatalf("histogram or result name not cleared: name=%q", ws.state.resultName)
	}
}

func TestReleaseInputPixelsFreesInputsAndReferenceUnlessLoaderIsBusy(t *testing.T) {
	loaded := func() mosaic.Input {
		return mosaic.Input{
			Path:         "frame.fits",
			HDU:          fitsio.HDU{Data: fitsio.ImageData{Width: 2, Height: 2, Pixels: make([]float32, 4)}},
			ERRPixels:    make([]float32, 4),
			WeightPixels: make([]float32, 4),
		}
	}
	ref := loaded()
	ws := &mosaicWorkspace{state: &mosaicState{inputs: []mosaic.Input{loaded(), loaded()}, referenceInput: &ref}}

	ws.inputMu.Lock()
	if ws.releaseInputPixels() {
		t.Fatal("released while a loader held the input lock")
	}
	ws.inputMu.Unlock()
	if ws.state.inputs[0].HDU.Data.Pixels == nil {
		t.Fatal("pixels freed although the lock was busy")
	}

	if !ws.releaseInputPixels() {
		t.Fatal("release refused with the lock free")
	}
	for i, in := range append(append([]mosaic.Input(nil), ws.state.inputs...), *ws.state.referenceInput) {
		if in.HDU.Data.Pixels != nil || in.ERRPixels != nil || in.WeightPixels != nil {
			t.Fatalf("input %d still holds pixel arrays", i)
		}
		if in.HDU.Data.Width != 2 || in.HDU.Data.Height != 2 {
			t.Fatalf("input %d lost its dimensions", i)
		}
	}
}

func TestFootprintOverlayDrawsLikeDrawThickLineAndRestoresTheImage(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 80, 60))
	for i := range base.Pix {
		base.Pix[i] = uint8(i * 31)
	}
	original := append([]uint8(nil), base.Pix...)
	// One footprint partly off the image, corners in TL, TR, BL, BR order.
	fps := [][4][2]float64{{{10, 8}, {95, 12}, {6, 50}, {70, 55}}}
	salmon := color.RGBA{R: 250, G: 128, B: 114, A: 255}

	want := image.NewRGBA(base.Rect)
	copy(want.Pix, original)
	for _, p := range [4][2]int{{0, 1}, {1, 3}, {3, 2}, {2, 0}} {
		drawThickLine(want, fps[0][p[0]], fps[0][p[1]], 5, salmon)
	}

	overlay := newFootprintOverlay(base, fps, salmon)
	if string(base.Pix) != string(original) {
		t.Fatal("recording the outline changed the image")
	}
	if len(overlay.offsets) == 0 {
		t.Fatal("no outline pixels recorded")
	}
	for round := 0; round < 2; round++ {
		overlay.show()
		if string(base.Pix) != string(want.Pix) {
			t.Fatalf("round %d: shown outline differs from drawThickLine", round)
		}
		overlay.hide()
		if string(base.Pix) != string(original) {
			t.Fatalf("round %d: image not restored after hide", round)
		}
	}
}
