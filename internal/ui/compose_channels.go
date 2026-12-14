package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"gofitsv3/internal/debuglog"
	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/models"
	"gofitsv3/internal/mosaic"
	"gofitsv3/internal/processing"
)

func (ws *composeWorkspace) loadChannel(idx int) {
	showSingleFITSOpenDialog(ws.app, ws.win, func(path string) {

		job := startUIJob(&ws.modalJobs, fmt.Sprintf("Loading Channel %d", idx+1), "Reading FITS data...", ws.win)

		diskLoad := ws.largeMode
		slot := fmt.Sprintf("channel-%d", idx)
		request, session, store := ws.nextLargeLoadGeneration(slot)
		go func() {
			var img *models.LoadedImage
			var preview *image.RGBA
			var artifact composeArtifactDescriptor
			var loadErr error
			if diskLoad {
				if store == nil {
					loadErr = errors.New("disk-backed Compose store is unavailable")
				} else {
					img, preview, artifact, loadErr = loadLargeComposeImage(path, store, slot)
				}
			} else {
				img, loadErr = loadImageFromPath(path)
			}
			if loadErr == nil && diskLoad && (job.ctx.Err() != nil || !ws.largeLoadStillCurrent(slot, request, session, artifact)) {
				ws.cleanupLargeArtifactIfCurrent(artifact)
				job.finish(nil, nil)
				return
			}
			dropped := func() {
				if loadErr == nil && diskLoad {
					go ws.cleanupLargeArtifactIfCurrent(artifact)
				}
			}

			// Publish on the UI goroutine only, and only for the latest load of
			// this slot (and only if the dialog was not cancelled), so an older
			// file cannot win and renders never see a half-written slot.
			job.finish(func() {
				// The replaced channel and the decode buffers are garbage
				// once this returns; give that memory back.
				defer func() { go mosaic.ReleaseMemory() }()
				if !ws.loadRequestStillCurrent(slot, request, session) {
					if loadErr == nil && diskLoad {
						go ws.cleanupLargeArtifactIfCurrent(artifact)
					}
					return
				}
				if loadErr != nil {
					dialog.ShowError(loadErr, ws.win)
					return
				}
				if diskLoad {
					ws.largeMu.Lock()
					current, currentOK := store.Descriptor(slot)
					if ws.largeStore != store || ws.largeSessionGeneration != session || ws.largeLoadGenerations[slot] != request || !currentOK || current.Generation != artifact.Generation || current.Path != artifact.Path {
						ws.largeMu.Unlock()
						go ws.cleanupLargeArtifactIfCurrent(artifact)
						return
					}
					replaceComposeChannelImage(ws.imgs, idx, img)
					ws.largePreviews[idx] = preview
					ws.largeArtifacts[idx] = artifact
					ws.largeMu.Unlock()
				} else {
					replaceComposeChannelImage(ws.imgs, idx, img)
				}
				clearComposeOrigPixels(&ws.origPixels, idx)
				if ws.controlSets != nil {
					applyChannelState(idx, channelStateFromImage(img), ws.imgs, ws.viewports, ws.controlSets)
				}
				ws.refresh()
				ws.closeHeaderWindow(idx)
				ws.updateMenus()
			}, dropped)
		}()

	})
}

// compositeImageForEdit renders the full-resolution composite from a snapshot
// taken on the UI goroutine. It is safe to call from a worker.
func (ws *composeWorkspace) compositeImageForEdit(ctx context.Context, in *composeRenderInput) *image.RGBA {
	// Always render from the save-gated snapshot. The cached composite
	// viewport may have been produced while a temporary Before/After
	// comparison override was active and must never leak into Export to Edit.
	buf, w, h, _, err := ws.composeRGB(ctx, in, nil)
	if err != nil || buf == nil {
		return nil
	}
	levels := in.levels
	buf = processing.ApplyRGBLevels(buf, &levels)
	return rgbaImageFromBuffer(buf, w, h)
}

// sendCompositeToEdit composes the in-memory composite in the background and
// hands it to the Edit tab. Composing a large image takes seconds, so it does
// not run on the UI goroutine. emptyTitle is the dialog title used when there
// is nothing to send.
func (ws *composeWorkspace) sendCompositeToEdit(emptyTitle string) {
	in := ws.snapshotRenderInput()
	job := startUIJob(&ws.modalJobs, "Send to Edit", "Composing full-resolution image…", ws.win)
	go func() {
		img := ws.compositeImageForEdit(job.ctx, in)
		mosaic.ReleaseMemory()
		job.finish(func() {
			if img == nil {
				dialog.ShowInformation(emptyTitle, "Compose all three channels first.", ws.win)
				return
			}
			if err := globalExportToEdit(editImageHandoff{memory: img}); err != nil {
				dialog.ShowError(err, ws.win)
			}
		}, nil)
	}()
}

func (ws *composeWorkspace) startLargeEditSnapshot(d composeCompositeDescriptor, levelSnapshot models.RgbLevels) {
	// Capture the session owner before starting any asynchronous work. The
	// Compose session may be cleared or replaced while the copy is running;
	// the job must continue to use the immutable store pointer it started
	// with, rather than dereferencing the mutable outer largeStore variable.
	store := ws.largeStore
	if store == nil {
		dialog.ShowInformation("Nothing to send", "The large-file Compose session is no longer available.", ws.win)
		return
	}
	ws.editSnapshotMu.Lock()
	if ws.editSnapshotCancel != nil {
		ws.editSnapshotMu.Unlock()
		dialog.ShowInformation("Send to Edit", "A composite snapshot is already in progress.", ws.win)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ws.editSnapshotCancel = cancel
	ws.editSnapshotMu.Unlock()
	cancelButton := widget.NewButton("Cancel", cancel)
	progressDialog := dialog.NewCustomWithoutButtons("Sending to Edit", container.NewBorder(nil, cancelButton, nil, nil, container.NewVBox(widget.NewLabel("Copying the published composite…"), widget.NewProgressBarInfinite())), ws.win)
	finished := false
	progressDialog.SetOnClosed(func() {
		if !finished {
			cancel()
		}
	})
	progressDialog.Show()
	go func() {
		ed, err := store.SnapshotCompositeForEdit(ctx, d)
		if err == nil {
			ed.levels = levelSnapshot
		}
		fyne.Do(func() {
			finished = true
			progressDialog.Hide()
			ws.editSnapshotMu.Lock()
			ws.editSnapshotCancel = nil
			ws.editSnapshotMu.Unlock()
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					dialog.ShowInformation("Nothing to send", err.Error(), ws.win)
				}
				return
			}
			if cur, ok := store.Composite(); !ok || cur.Generation != d.Generation {
				ed.cleanup()
				dialog.ShowInformation("Nothing to send", "The composite changed before it could be sent to Edit.", ws.win)
				return
			}
			if globalExportToEdit != nil {
				if installErr := globalExportToEdit(editImageHandoff{disk: ed}); installErr != nil {
					ed.cleanup()
					dialog.ShowError(installErr, ws.win)
				}
			}
		})
	}()
}

func (ws *composeWorkspace) sendToEdit() {
	if globalExportToEdit == nil {
		return
	}
	if ws.largeMode {
		if ws.largeStore != nil {
			if d, ok := ws.largeStore.Composite(); ok {
				ws.startLargeEditSnapshot(d, *ws.levels)
				return
			}
		}
		dialog.ShowInformation("Build Composite first", "Build the composite before sending it to Edit.", ws.win)
		return
	}
	ws.sendCompositeToEdit("Nothing to send")
}

// Register package-level callback so the preview window can inject an image
// into any channel with its current stretch settings.
func (ws *composeWorkspace) sendToChannel(channelIdx int, img *models.LoadedImage) {
	if channelIdx < 0 || channelIdx >= 3 {
		return
	}
	if composeLargeModeActive != nil && composeLargeModeActive() {
		if img == nil || img.HDU.Data.Width <= 0 || img.HDU.Data.Height <= 0 || len(img.HDU.Data.Pixels) < img.HDU.Data.Width*img.HDU.Data.Height || ws.largeStore == nil {
			debuglog.Log("Compose large mode: Send to Channel requires a materialized incoming image")
			return
		}
		incoming := *img
		pixels := img.HDU.Data.Pixels
		w, h := img.HDU.Data.Width, img.HDU.Data.Height
		slot := fmt.Sprintf("channel-%d", channelIdx)
		request, session, store := ws.nextLargeLoadGeneration(slot)
		stageSlot := fmt.Sprintf("send-channel-%d-%d", channelIdx, time.Now().UnixNano())
		ws.largeMu.RLock()
		oldDescriptor := ws.largeArtifacts[channelIdx]
		ws.largeMu.RUnlock()
		go func() {
			if store == nil {
				fyne.Do(func() { dialog.ShowError(fmt.Errorf("disk-backed Compose store is unavailable"), ws.win) })
				return
			}
			d, err := store.Replace(stageSlot, w, h, func(out *fitsio.Float32Artifact) error {
				row := make([]float32, w)
				for y := 0; y < h; y++ {
					copy(row, pixels[y*w:(y+1)*w])
					if err := out.WriteRow(y, row); err != nil {
						return err
					}
				}
				return nil
			})
			if err == nil {
				incoming.HDU.Data.Pixels = nil
				preview, _, _, pErr := composeLargeStretchedPreview(d.Path, &incoming)
				err = pErr
				if err != nil {
					_, _ = store.RemoveSlotIfCurrent(d)
				} else {
					ws.largeMu.Lock()
					currentSession := ws.largeSessionGeneration == session && ws.largeLoadGenerations[slot] == request && ws.largeStore == store
					if !currentSession {
						ws.largeMu.Unlock()
						_, _ = store.RemoveSlotIfCurrent(d)
						err = errors.New("stale Compose channel generation")
						return
					}
					ws.largeArtifacts[channelIdx] = d
					ws.largePreviews[channelIdx] = preview
					ws.largeMu.Unlock()
					if oldDescriptor.Slot != "" {
						_, _ = store.RemoveSlotIfCurrent(oldDescriptor)
					}
				}
			}
			fyne.Do(func() {
				if err != nil {
					dialog.ShowError(err, ws.win)
					return
				}
				ws.largeMu.Lock()
				current, currentOK := ws.largeArtifacts[channelIdx]
				currentSession := ws.largeStore == store && composeLargeSendCommitAllowed(session, ws.largeSessionGeneration, request, ws.largeLoadGenerations[slot], currentOK, current, d)
				ws.largeMu.Unlock()
				if !currentSession {
					_, _ = store.RemoveSlotIfCurrent(d)
					return
				}
				ws.largeMu.Lock()
				replaceComposeChannelImage(ws.imgs, channelIdx, &incoming)
				ws.largeMu.Unlock()
				clearComposeOrigPixels(&ws.origPixels, channelIdx)
				applyChannelState(channelIdx, channelStateFromImage(&incoming), ws.imgs, ws.viewports, ws.controlSets)
				ws.refresh()
				ws.updateMenus()
			})
		}()
		return
	}
	replaceComposeChannelImage(ws.imgs, channelIdx, img)
	clearComposeOrigPixels(&ws.origPixels, channelIdx)
	applyChannelState(channelIdx, channelStateFromImage(img), ws.imgs, ws.viewports, ws.controlSets)
	ws.refresh()
	ws.updateMenus()
}
