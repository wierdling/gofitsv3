package ui

import (
	"path/filepath"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"

	"gofitsv3/internal/export"
	"gofitsv3/internal/models"
	"gofitsv3/internal/mosaic"
	"gofitsv3/internal/processing"
)

// writeMosaicPNG stretches img with its own levels and mode and writes the
// result as an 8-bit grayscale PNG. The input-footprint borders drawn on the
// on-screen preview are a seam aid and are left out of the file.
func writeMosaicPNG(path string, img *models.LoadedImage) error {
	return export.FromImage(path, processing.StretchToGrayRGBA(img), export.PNG, export.Options{})
}

// saveMosaicPNG asks for a destination and writes the current drizzle result
// as a PNG using the levels and stretch mode shown in the preview.
func (ws *mosaicWorkspace) saveMosaicPNG() {
	if ws.state.result == nil {
		dialog.ShowInformation("Nothing to Save", "Build a drizzle result first.", ws.win)
		return
	}
	save := dialog.NewFileSave(func(uc fyne.URIWriteCloser, err error) {
		if err != nil || uc == nil {
			return
		}
		path := uc.URI().Path()
		_ = uc.Close()
		if filepath.Ext(path) == "" {
			path += ".png"
		}
		// Freeze the result and levels now; a rebuild may replace them while
		// the PNG is written.
		img := ws.loadedImageForMosaicResult(ws.state.result)
		if img == nil {
			return
		}
		// Stretching and encoding a large mosaic takes a while; keep it off
		// the UI thread.
		go func() {
			pt := newProgressTracker("Saving", "Writing mosaic PNG...", ws.win)
			err := writeMosaicPNG(path, img)
			mosaic.ReleaseMemory()
			pt.hide()
			fyne.Do(func() {
				if err != nil {
					dialog.ShowError(err, ws.win)
					return
				}
				dialog.ShowInformation("Saved", "Mosaic PNG saved successfully.", ws.win)
			})
		}()
	}, ws.win)
	name := "mosaic_drizzle.png"
	if ws.activeFilter != "" {
		name = ws.activeFilter + "_drizzle.png"
	}
	save.SetFileName(name)
	save.SetFilter(storage.NewExtensionFileFilter([]string{".png"}))
	save.Show()
}
