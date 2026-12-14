package ui

import (
	"image"
	"testing"

	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
)

func TestBlinkPairFlipsAllViewsTogether(t *testing.T) {
	test.NewTempApp(t)
	a := []image.Image{image.NewGray(image.Rect(0, 0, 1, 1)), image.NewGray(image.Rect(0, 0, 2, 2))}
	b := []image.Image{image.NewGray(image.Rect(0, 0, 3, 3)), image.NewGray(image.Rect(0, 0, 4, 4))}
	views := []*canvas.Image{canvas.NewImageFromImage(nil), canvas.NewImageFromImage(nil)}
	var shownB []bool
	p := newBlinkPair(views, func(showB bool) { shownB = append(shownB, showB) })
	p.setImages(a, b)
	if views[0].Image != a[0] || views[1].Image != a[1] {
		t.Fatal("setImages should show set A")
	}
	p.flip()
	if views[0].Image != b[0] || views[1].Image != b[1] {
		t.Fatal("flip should show set B on every view")
	}
	p.show(false)
	if views[0].Image != a[0] {
		t.Fatal("show(false) should show set A")
	}
	if len(shownB) != 3 || shownB[0] || !shownB[1] || shownB[2] {
		t.Fatalf("onChange calls %v", shownB)
	}
	p.setAuto(true)
	p.setAuto(true) // idempotent
	p.close()
	p.close()
}
