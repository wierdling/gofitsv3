package ui

import (
	"fyne.io/fyne/v2"
	ttwidget "github.com/dweymouth/fyne-tooltip/widget"
)

// toolTipButton is a tooltip button that cancels its pending tooltip when
// tapped. Without this, a tap that opens a dialog leaves the hover timer
// running; when it fires, the dialog is the canvas's top overlay, which has no
// tooltip layer, and fyne-tooltip logs "no tool tip layer created for current
// overlay".
type toolTipButton struct {
	ttwidget.Button
}

func newToolTipButton(text string, onTapped func()) *toolTipButton {
	b := &toolTipButton{}
	b.Text = text
	b.OnTapped = onTapped
	b.ExtendBaseWidget(b)
	return b
}

func (b *toolTipButton) Tapped(e *fyne.PointEvent) {
	b.ToolTipWidgetExtend.MouseOut()
	b.Button.Tapped(e)
}
