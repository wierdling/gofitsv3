package ui

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"

	"fyne.io/fyne/v2/dialog"

	"gofitsv3/internal/models"
)

func (ws *composeWorkspace) resetData() {
	ws.largeMu.RLock()
	store := ws.largeStore
	ws.largeMu.RUnlock()
	if ws.largeMode && store != nil {
		savedStates := ws.captureViewportStates()
		expected := make([]composeArtifactDescriptor, 0, 3)
		selected := make([]*models.LoadedImage, 0, 3)
		identities := make([]*models.LoadedImage, 0, 3)
		indices := make([]int, 0, 3)
		requests := make(map[int]uint64)
		var session uint64
		ws.largeMu.RLock()
		session = ws.largeSessionGeneration
		store = ws.largeStore
		if store == nil {
			ws.largeMu.RUnlock()
			dialog.ShowInformation("Reset", "The large-file Compose session is no longer available.", ws.win)
			return
		}
		for i := 0; i < 3; i++ {
			if ws.imgs[i] == nil {
				continue
			}
			d, ok := ws.largeArtifacts[i]
			if !ok {
				ws.largeMu.RUnlock()
				dialog.ShowError(fmt.Errorf("missing disk artifact for Channel %d", i+1), ws.win)
				return
			}
			expected = append(expected, d)
			identities = append(identities, ws.imgs[i])
			// Copy the complete small channel state while holding the same lock
			// used by large-mode writers. Reset staging must never read a live
			// LoadedImage while a channel job is committing metadata.
			snapshot := *ws.imgs[i]
			snapshot.HDU = ws.imgs[i].HDU
			snapshot.HDU.Header.Cards = make(map[string]string, len(ws.imgs[i].HDU.Header.Cards))
			for key, value := range ws.imgs[i].HDU.Header.Cards {
				snapshot.HDU.Header.Cards[key] = value
			}
			snapshot.HDU.Data.Pixels = nil
			snapshot.HDU.Data.Int32Pixels = nil
			selected = append(selected, &snapshot)
			indices = append(indices, i)
			slot := fmt.Sprintf("channel-%d", i)
			requests[i] = ws.largeLoadGenerations[slot]
		}
		ws.largeMu.RUnlock()
		if len(selected) == 0 {
			dialog.ShowInformation("Reset", "No loaded channels to reset.", ws.win)
			return
		}
		job := startUIJob(&ws.modalJobs, "Reset", "Restoring channels from disk…", ws.win)
		go func() {
			// Never hold largeMu across FITS I/O. Clear Channels and other UI
			// invalidation paths must be able to advance the generation while
			// this reset is staging its transactional replacements.
			resetStillCurrent := func() bool {
				ws.largeMu.RLock()
				defer ws.largeMu.RUnlock()
				if ws.largeStore != store || ws.largeSessionGeneration != session {
					return false
				}
				for j, idx := range indices {
					slot := fmt.Sprintf("channel-%d", idx)
					if ws.imgs[idx] != identities[j] || ws.largeLoadGenerations[slot] != requests[idx] {
						return false
					}
					current, ok := ws.largeArtifacts[idx]
					if !ok || current.Generation != expected[j].Generation || current.Path != expected[j].Path {
						return false
					}
					stored, ok := store.Descriptor(slot)
					if !ok || stored.Generation != expected[j].Generation || stored.Path != expected[j].Path {
						return false
					}
				}
				return true
			}
			if !resetStillCurrent() {
				job.finish(func() {
					dialog.ShowInformation("Reset", "Channels changed before reset started.", ws.win)
				}, nil)
				return
			}
			descs, previews, hdus, primaries, err := stageComposeLargeReset(job.ctx, store, selected, expected)
			if err != nil {
				job.finish(func() {
					dialog.ShowError(err, ws.win)
				}, nil)
				return
			}
			removeStaged := func() {
				for _, d := range descs {
					_, _ = store.RemoveSlotIfCurrent(d)
				}
			}
			job.finish(func() {
				// Revalidate image identity and artifact generations under the
				// short publish lock immediately before mutating live state.
				ws.largeMu.Lock()
				publishCurrent := ws.largeStore == store && ws.largeSessionGeneration == session
				for j, idx := range indices {
					slot := fmt.Sprintf("channel-%d", idx)
					current, ok := ws.largeArtifacts[idx]
					stored, storedOK := store.Descriptor(slot)
					if !publishCurrent || ws.imgs[idx] != identities[j] || ws.largeLoadGenerations[slot] != requests[idx] || !ok || current.Generation != expected[j].Generation || current.Path != expected[j].Path || !storedOK || stored.Generation != descs[j].Generation || stored.Path != descs[j].Path {
						publishCurrent = false
						break
					}
				}
				if !publishCurrent {
					ws.largeMu.Unlock()
					go removeStaged()
					dialog.ShowInformation("Reset", "Channels changed while reset was running.", ws.win)
					return
				}
				for j, idx := range indices {
					ws.imgs[idx].HDU, ws.imgs[idx].Primary = hdus[j], primaries[j]
					ws.imgs[idx].HDU.Data.Width, ws.imgs[idx].HDU.Data.Height = descs[j].Width, descs[j].Height
					ws.imgs[idx].HDU.Data.Pixels = nil
					ws.largeArtifacts[idx], ws.largePreviews[idx] = descs[j], previews[j]
				}
				ws.largeMu.Unlock()
				ws.refresh()
				ws.restoreViewportStates(savedStates)
				dialog.ShowInformation("Reset Complete", "Channels restored from disk.", ws.win)
			}, func() { go removeStaged() })
		}()
		return
	}
	// Reload in the background: reading and decoding three mosaics takes
	// seconds and must not freeze the window.
	type resetSlot struct {
		idx   int
		path  string
		state models.ChannelState
	}
	var slots []resetSlot
	for i := 0; i < 3; i++ {
		if ws.imgs[i] != nil {
			slots = append(slots, resetSlot{idx: i, path: ws.imgs[i].Path, state: channelStateFromImage(ws.imgs[i])})
		}
	}
	if len(slots) == 0 {
		dialog.ShowInformation("Reset", "No loaded channels to reset.", ws.win)
		return
	}
	savedStates := ws.captureViewportStates()
	job := startUIJob(&ws.modalJobs, "Reset Data", "Reloading channels from disk…", ws.win)
	go func() {
		// One file at a time, so only one decode buffer is alive.
		reloaded := make([]*models.LoadedImage, len(slots))
		loadErrs := make([]error, len(slots))
		for k, slot := range slots {
			if job.ctx.Err() != nil {
				break
			}
			reloaded[k], loadErrs[k] = loadImageFromPath(slot.path)
			if loadErrs[k] == nil {
				restoreComposeChannelRotation(reloaded[k], slot.state.Rotation90)
			}
		}
		job.finish(func() {
			errors := make([]string, 0, 3)
			ws.withSuspendedRefresh(func() {
				for k, slot := range slots {
					if loadErrs[k] != nil {
						errors = append(errors, fmt.Sprintf("Channel %d: %v", slot.idx+1, loadErrs[k]))
						continue
					}
					// Skip a slot that was cleared or replaced meanwhile.
					if reloaded[k] == nil || ws.imgs[slot.idx] == nil || ws.imgs[slot.idx].Path != slot.path {
						continue
					}
					ws.imgs[slot.idx] = reloaded[k]
					clearComposeOrigPixels(&ws.origPixels, slot.idx)
					applyChannelState(slot.idx, slot.state, ws.imgs, ws.viewports, ws.controlSets)
				}
			})
			ws.refresh()
			ws.restoreViewportStates(savedStates)
			if len(errors) > 0 {
				dialog.ShowError(fmt.Errorf("%s", strings.Join(errors, "\n")), ws.win)
				return
			}
			dialog.ShowInformation("Reset Complete", "Channels restored from disk.", ws.win)
		}, nil)
	}()
}

func (ws *composeWorkspace) clearChannels() {
	dialog.ShowConfirm("Clear Channels", "Free all three channel images from memory?", func(ok bool) {
		if !ok {
			return
		}
		oldSources := ws.composeBlinkSources()
		for i := 0; i < 3; i++ {
			if ws.largeMode && ws.largeStore != nil {
				ws.invalidateLargeSlot(i)
				ws.largeMu.Lock()
				store := ws.largeStore
				d := ws.largeArtifacts[i]
				delete(ws.largeArtifacts, i)
				delete(ws.largePreviews, i)
				ws.imgs[i] = nil
				ws.largeMu.Unlock()
				if d.Slot != "" && store != nil {
					_, _ = store.RemoveSlotIfCurrent(d)
				}
			} else {
				ws.imgs[i] = nil
			}
			clearComposeOrigPixels(&ws.origPixels, i)
			ws.viewports[i].image.Image = blankImg()
		}
		if ws.blinkChannels != nil {
			ws.blinkChannels = remapComposeBlinkSelection(ws.blinkChannels, oldSources, ws.composeBlinkSources())
		}
		ws.viewports[3].image.Image = blankImg()
		ws.clearRenderCaches()
		ws.refresh()
		ws.updateMenus()
		go func() {
			runtime.GC()
			debug.FreeOSMemory()
		}()
	}, ws.win)
}

func (ws *composeWorkspace) resetCompose() {
	dialog.ShowConfirm("Reset Compose", "Clear all images and reset Build color composite?", func(ok bool) {
		if !ok {
			return
		}
		for _, l := range ws.overlayLayers {
			if l.win != nil {
				l.win.SetCloseIntercept(nil)
				l.win.Close()
			}
		}
		ws.overlayLayers = nil
		ws.blinkChannels = nil
		ws.stopBlink()
		ws.blinkCheck.SetChecked(false)
		for i := range ws.imgs {
			if ws.largeMode && ws.largeStore != nil {
				ws.invalidateLargeSlot(i)
				ws.largeMu.Lock()
				store := ws.largeStore
				d := ws.largeArtifacts[i]
				delete(ws.largeArtifacts, i)
				delete(ws.largePreviews, i)
				ws.imgs[i] = nil
				ws.largeMu.Unlock()
				if d.Slot != "" && store != nil {
					_, _ = store.RemoveSlotIfCurrent(d)
				}
			} else {
				ws.imgs[i] = nil
			}
			clearComposeOrigPixels(&ws.origPixels, i)
		}
		ws.imgs = ws.imgs[:3]
		ws.origPixels = ws.origPixels[:3]
		for i := range ws.viewports {
			ws.viewports[i].image.Image = blankImg()
		}
		ws.buildCompositeCheck.SetChecked(false)
		ws.clearRenderCaches()
		ws.refresh()
		ws.updateMenus()
		go func() {
			runtime.GC()
			debug.FreeOSMemory()
		}()
	}, ws.win)
}
