package ui

import (
	"image/color"
	"testing"

	"fyne.io/fyne/v2/test"

	"gofitsv3/internal/models"
)

// A Black/White value typed into the viewport boxes must survive the next
// refresh (which rewrites the boxes from the channel's stored levels) without
// requiring Apply.
func TestComposeClipLevelEditsSurviveRefresh(t *testing.T) {
	test.NewTempApp(t)
	img := composeMagicTestImage("a.fits")
	img.Background, img.Peak, img.ScaledPeak = 10, 20, 100
	img.Black, img.White = 0, 0
	imgs := []*models.LoadedImage{img}
	origPixels := make([][]float32, 1)
	views := []*viewport{newViewport()}
	refresh := func() {
		views[0].blackBox.SetValue(imgs[0].Black)
		views[0].whiteBox.SetValue(imgs[0].White)
	}
	control := channelControls("R", color.NRGBA{A: 255}, 0, imgs, &origPixels, views, refresh, nil, false)
	applyChannelState(0, channelStateFromImage(img), imgs, views, []*models.ChannelControl{control})

	views[0].blackBox.SetValue(11)
	views[0].whiteBox.SetValue(19)
	control.ModeSelect.SetSelected("Asinh")

	if img.Black != 11 || img.White != 19 {
		t.Fatalf("stored clip levels = (%v, %v), want (11, 19)", img.Black, img.White)
	}
	if views[0].blackBox.Value() != 11 || views[0].whiteBox.Value() != 19 {
		t.Fatalf("clip level boxes after refresh = (%v, %v), want (11, 19)", views[0].blackBox.Value(), views[0].whiteBox.Value())
	}
}

// Refreshing the boxes from a stored level finer than the entry precision must
// not truncate the stored level.
func TestComposeClipLevelRefreshKeepsFinePrecision(t *testing.T) {
	test.NewTempApp(t)
	img := composeMagicTestImage("a.fits")
	img.Black, img.White = 0.00002, 0.00731
	imgs := []*models.LoadedImage{img}
	origPixels := make([][]float32, 1)
	views := []*viewport{newViewport()}
	_ = channelControls("R", color.NRGBA{A: 255}, 0, imgs, &origPixels, views, func() {}, nil, false)

	views[0].blackBox.SetValue(img.Black)
	views[0].whiteBox.SetValue(img.White)

	if img.Black != 0.00002 || img.White != 0.00731 {
		t.Fatalf("stored clip levels = (%v, %v), want (0.00002, 0.00731)", img.Black, img.White)
	}
}
