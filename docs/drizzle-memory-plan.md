# Drizzle memory use for large mosaics

Status: plan created 2026-12-11 from a read-only code audit. Steps 1-7 and part of step 8 implemented 2026-12-11; not yet tried in the running app on a full layer. All plane counts below are from code reading, not measured; step 1 produces the measurements.

Goal: build a Roman WFI mosaic at scale 1 (300-500 Mpx canvas, 200+ inputs) on the user's machine without running out of memory, without changing the output image.

Notation: **P** is one float32 canvas plane (4 bytes per pixel): 1.2-2 GB at 300-500 Mpx. An RGBA image is 1P; a `[]bool` or `[]byte` mask is 0.25P.

## Audit findings (2026-12-11)

`mosaic.Build` itself needs 2P for the final pass (`sums`, `weights`, `drizzle.go:985`). The application holds far more around it.

| Moment | Planes alive (Diagnostic Products off) |
|---|---|
| Idle after a build | 3P: `Result.Pixels`, `Result.Weights`, full-size RGBA preview |
| During a rebuild | the old 3P, plus Build's own 2-3P |
| Rebuild finishes (`mosaic_build.go:224-266`) | 7.25P: old 3P + new result 2P + stretch copy 1P + mask 0.25P + new RGBA 1P |
| Level edit, Auto, Magic | 3P + 2.25P transient |
| Save | +1P big-endian byte copy (`fitsio/write.go:253`) |
| After Send to Examine | +1P Examine RGBA; Examine also pins the old `Pixels` after the next build |

Inside Build:

- CR separate drizzle: worker buffers within `crWorkerMemBudget` (the larger of 2 GiB and 2P).
- CR median model: the model (1P) plus up to 256 MiB of bands.
- CR masks: the model (1P) plus worker frames (six to eight workers at about 350 MB each for Roman).
- Final pass: 2P, plus the CR masks (2 MB per 4088x4088 frame, about 420 MB for 200 frames), plus two loaded frames.
- With Diagnostic Products: `NContrib`, `Context`, `CRMask`, `DQ`, `SkyModel`, `Seam` at 1P each and `ContextPlanes` at ceil(N/32)P (7P for 200 inputs); `buildSeamMap` adds two float64 planes (4P) while it runs.

Other findings:

1. **No memory limit.** Nothing calls `debug.SetMemoryLimit` or `debug.SetGCPercent`. With the default GOGC=100 the heap may grow to about twice the live data before a collection, so dead planes (the CR model, the previous result) can still be resident when the next 2P is allocated. `runtime.GC()` plus `debug.FreeOSMemory()` appear only in `compose_reset.go`.
2. **The old result and preview stay alive during a rebuild** (`mosaic_build.go:137-209`): `ws.state.result`, `ws.starMapBuildResult`, `ws.preview.Image`.
3. **`Weights` is always retained.** `Options.KeepWeights` (`drizzle.go:456-460`) is documented but never read. The UI reads `Result.Weights` only for diagnostics; `SaveResultFITS` writes WHT only with Diagnostic Products.
4. **The preview is built at full canvas resolution** (`mosaic_helpers.go:19-48`): a float32 stretch copy (1P), a mask allocated only to be all zeros (0.25P), and the RGBA (1P, retained).
5. **Input pixel arrays can stay loaded through a build.** `freeInputPixels` (`mosaic_methods.go:22`) is never called. Legacy (non-TweakReg) alignment loads SCI+ERR+WHT for every input and leaves them in `ws.state.inputs`. Set Reference Baseline (`workspace_mosaic.go:1408`) loads full pixels and WHT; a previous mosaic used as baseline pins about 2P.
6. **Save copies each plane.** `binary.Write` allocates a full byte copy; with diagnostics the int32 copies of `Context` and `ContextPlanes` are all held at once. Save runs on the Fyne thread.
7. **Small leaks.** Measure mode keeps a 1P preview after exit (`mosaic_measure.go:278-282`). `starMapBuildResult` is not cleared by `resetPreview` (`mosaic_levels.go:157-166`). The Flash button builds two full previews (`mosaic_fileload.go:256-258`, `:500-502`) and reads workspace state off the Fyne thread.
8. **Examine hand-off** (`workspace_examine.go:581-604`) shares `Pixels`, keeps its own RGBA, and with diagnostics converts every int32 layer to float32 up front.
9. **The canvas guard under-counts.** `canvasPixelLimit` (`canvas_limit.go:42-47`) budgets 8 bytes per pixel against 75% of physical memory; the real peak is about 29 bytes per pixel. The UI shows no size or memory estimate before a build.

## Rules for every step

- The Mosaic tab must always be able to restretch: a linear (unstretched) copy of the mosaic stays available to the stretch controls in every step. Through step 9 and step 11 that is `Result.Pixels`; from step 10 it is the downsampled linear preview source.
- The output image must not change. Steps here move, release or re-encode data; none changes arithmetic.
- Peak memory must not rise in any step. A step that trades memory for time says how much time.
- The headless queue (`mosaic_queue.go:229-249`: build, save, drop the result, free inputs) is the pattern to follow.
- UI changes preserve existing Mosaic workspace patterns; heavy work stays off the Fyne thread, UI updates go through `fyne.Do`.
- `internal/mosaic/drizzle.go` is read by range only.
- Run `/check` at the end of each step; steps that touch `internal/mosaic` shared code or `internal/fitsio` run `python -I scripts/check.py --all`.
- Update `docs/feature-list.md` in the steps marked user-visible.

## Steps

Steps 1-8 are small and independent. Steps 9-12 are larger and are worth doing only if the measurements after step 8 show scale 1 still does not fit.

1. [x] **Measure.** Add a peak-memory line to the stage log: at each `logStage` call record `runtime.MemStats.HeapInuse`, `HeapAlloc` and `Sys`, and on Windows the process peak working set. Add the same line in `buildDrizzlePreview` after Build returns, after the preview is built and after the UI swap. Add a size estimate helper `EstimateBuildMemory(width, height, frames, options)` returning bytes for each stage from the plane counts in this plan, with a table test. Record a baseline in "Measurements" for the 18-detector F146 set at scale 0.5 and scale 1. No behavior change.

2. [x] **Go memory limit and collections at stage boundaries.** At startup call `debug.SetMemoryLimit` with 80% of physical memory (`sysmem_*.go` already reads it; skip when unknown). In Build, after the CR passes return and before `sums`/`weights` are allocated, call `runtime.GC()` then `debug.FreeOSMemory()`; do the same in the UI after the old result is released (step 3) and after a save. Test: the limit is set from a stubbed memory size and skipped when the size is unknown. Measure the peak against step 1.

3. [x] **Release the previous result before rebuilding.** In the `fyne.DoAndWait` capture block of `buildDrizzlePreview` (`mosaic_build.go:175`): set `ws.state.result`, `ws.starMapBuildResult` and `ws.starMapBuildEvidence` to nil, replace `ws.preview.Image` with the blank image, disable Save and Send to Examine, and clear the histogram. Clear `starMapBuildResult` in `resetPreview` too. Consequence to confirm with the user first: a cancelled or failed build leaves no previous mosaic on screen; unsaved work is lost, so prompt when the current result has not been saved. User-visible: update `docs/feature-list.md`. Tests: the workspace holds no result while a build runs; the unsaved prompt appears only for an unsaved result.

4. [x] **Honor `KeepWeights`.** In Build, set `Result.Weights` only when `KeepWeights` or `DiagnosticProducts` is set; release the accumulator otherwise. Check every reader of `Result.Weights` (`grep -rn "\.Weights" internal`), including the star-map evidence and footprint code, and set `KeepWeights` where one needs it. Tests: weights present with either option and absent otherwise; pixels unchanged.

5. [x] **Preview without the extra copies.** In `buildMosaicPreviewImageWithLevels`, stop allocating the zero mask (`ToGrayRGBA` accepts nil). Then fuse stretch and RGBA conversion so no float32 stretch copy of the canvas is made: write a row-parallel `StretchToGrayRGBA` in `internal/processing` that produces the same bytes as `ApplyStretchParallel` followed by `ToGrayRGBA`. Tests: byte-identical RGBA against the current two-call path for every stretch mode, with and without NaN pixels.

6. [x] **Free input pixels before a build.** Call `ws.freeInputPixels()` under `inputMu` at the start of `buildDrizzlePreview` and after alignment completes; streaming reloads frames from disk. Load the reference baseline metadata-only (`LoadInputsMetadataFromPath`) and reload its pixels only where star mode needs them (`mosaic_stars.go:55` already does). This is item 2 of the paused chip-selective loading list in `docs/STATUS.md`; tick it there. Tests: after legacy alignment and a build, no input holds pixels; star mode still opens.

7. [x] **Chunked FITS write.** Replace `binary.Write` in `writeFloat32Data` and `writeImageData` (`fitsio/write.go:253`, `:269`) with a fixed 1 MiB buffer filled by `binary.BigEndian.PutUint32`. In `SaveResultFITS`, convert each context plane while writing it instead of building all int32 copies first. Run the Mosaic save off the Fyne thread with a progress dialog. Tests: files byte-identical to the current writer for float32 and int32 data and odd sizes; allocation per write under 2 MiB (`testing.AllocsPerRun` or a size check).

8. [ ] **Small leaks.** (Measure-mode leak and Flash done 2026-12-11; the Examine part is not.) Clear `measureCentroidCheck.OnChanged` in `exitMeasureMode`. Rework Flash to draw footprint lines on a copy of only the changed rows, or as a vector overlay, and to read workspace state on the Fyne thread. Tell Examine to drop a mosaic image when a rebuild starts, and convert diagnostic layers when selected, not up front. Tests where the code is testable without a window; otherwise state what was checked by hand.

9. [ ] **Honest size guard and a pre-build estimate.** Use `EstimateBuildMemory` in `checkCanvasSize` in place of the 8 bytes per pixel budget, and show the estimated output size and peak memory beside the scale control before building, with a warning when it exceeds available memory. User-visible: update `docs/feature-list.md`. Tests: guard thresholds from the estimate; the label text for a few sizes.

10. [ ] **Downsampled preview.** Keep the Mosaic preview at most 8192 pixels on the long side. Build a linear (unstretched) float32 preview source once per result by block-averaging the canvas (NaN-aware; at most 268 MB), and render every stretch, level edit, Auto and Magic from that source to an RGBA of the same size, so restretching never touches the full canvas and needs no full-size intermediate. The full-resolution linear pixels stay in `Result.Pixels` for Save, Send to Examine and centroiding. Map preview coordinates to canvas coordinates in one helper and use it in measure mode (`centroidNearPreview`), the star picker, footprint borders and the artifact mask editor. Saves most of 1P permanently and most of the level-edit transient. User-visible (zoom beyond the preview resolution shows averaged pixels): update `docs/feature-list.md`. Agree the cap with the user first. Tests: coordinate mapping round trips; a canvas under the cap is unchanged.

11. [ ] **CR model on disk.** `buildMedianModelFromFiles` writes each band to a model file in the CR temp directory instead of filling a canvas-size slice. Each mask worker reads only its frame's output box (already known from `sourceRowsOutputBox`, plus one pixel for bilinear sampling) and passes that sub-image and its offset to `processing.BuildCRMasksFromModel`. Removes 1P from the CR mask stage, leaving worker frames only. Tests: masks identical to the in-memory model on the existing CR tests and on a multi-frame synthetic set; a frame box clamped at the canvas edge.

12. [ ] **Banded final pass with a disk-backed result.** Drizzle the canvas in horizontal bands sized to a memory budget: for each band, accumulate the frames whose output box intersects it into band-size `sums`/`weights`, normalize, and append the rows to the output FITS file; build the downsampled preview (step 10) from the bands as they finish. Frames that span several bands are loaded once per band, so order bands and cache the loaded frame while consecutive bands need it. `Result.Pixels` is nil in this mode and carries the file path; the linear preview source from step 10 is the only in-memory copy and is what the stretch controls work on (auto levels and the histogram are computed from it or accumulated per band); Save becomes a file move, Send to Examine and Compose use the existing large-file path (`compose.largeFiles`). Enable it automatically when `EstimateBuildMemory` exceeds the budget. Memory then no longer grows with canvas size. This is an architecture change: write its own detailed plan and agree it with the user before starting. User-visible: update `docs/feature-list.md`.

## Expected effect

From the plane counts above, not measured:

| State | Rebuild peak | Idle |
|---|---|---|
| Today | about 7.25P + Build internals | 3P |
| After steps 2-8 | about 3P (2P result during the final pass, 1P RGBA) | 2P (pixels + RGBA) |
| After steps 10-11 | about 2P | 1P + a small preview |
| After step 12 | a band budget, independent of canvas size | a small preview |

## Implementation notes (steps 1-8, 2026-12-11)

- Step 1: every `mem[...]` debug-log line now ends with `PeakWS` (process peak working set, Windows only). The workspace logs `workspace: before Build`, `Build returned`, `preview built` and `preview shown`. `mosaic.EstimateBuildMemory(width, height, frames, framePixels, options)` takes the frame size as an extra argument. It is not shown in the UI yet (step 9).
- Step 2: `mosaic.ApplyMemoryLimit` runs at startup (80% of physical memory; a `GOMEMLIMIT` environment variable wins). `mosaic.ReleaseMemory` (GC plus return to the OS) runs after the CR passes, before Build, after a save and after the automatic preview save.
- Step 3: `buildDrizzlePreview` calls `resetPreview` before building, so the old mosaic, its preview, histogram and star-map snapshot are gone while the build runs; Save and Send to Examine are disabled until it finishes. No unsaved-result prompt was added: the user accepted an empty preview after a cancelled or failed build, and a prompt on every rebuild would interrupt normal iteration.
- Step 4: `Result.Weights` is set only with `KeepWeights` or `DiagnosticProducts`. Tests that read weights set `KeepWeights`.
- Step 5: `processing.StretchToGrayRGBA` replaces the two-call path in the Mosaic preview. Histogram Equalization and clip overlays still use the two-call path because they need the whole stretched image.
- Step 6: `releaseInputPixels` (a `TryLock` wrapper around `freeInputPixels`) runs before a build and after legacy alignment. Set Reference Baseline keeps metadata only; the file is still read once in full when it is chosen.
- Step 7: FITS data is encoded through a 1 MiB buffer. Context planes are written through a no-copy int32 view. The Mosaic Save button writes in a background goroutine with a progress dialog.
- Step 8: leaving measure mode clears the centroid callback. Flash draws the outline on the displayed image and removes it again (`footprintOverlay`), with no extra preview copies and no workspace reads off the UI thread. Not done: Examine still keeps a mosaic sent to it (pixels and its own RGBA) across a rebuild, and still converts diagnostic layers up front. Decided by the user 2026-12-11: a mosaic sent to Examine is kept across a rebuild, so that part is closed; only the lazy conversion of diagnostic layers remains.

## Measurements

No before/after peak numbers yet. Read them from the debug log of a real build: the `mem[workspace: ...]` and `mem[finalized]` lines, `PeakWS` field.

## Open questions

- How much physical memory does the machine have, and what canvas size does scale 1 give for the F062 layer? That decides whether steps 2-8 are enough or steps 10-12 are needed.
- Step 3: decided by the user 2026-12-11: a cancelled or failed rebuild may leave nothing on screen.
- Step 10: is an 8192-pixel preview cap acceptable, or is full-resolution inspection in the Mosaic tab needed (as opposed to in Examine)?
- Diagnostic Products at this scale costs about 12P more for 200 inputs. Not addressed here beyond steps 7 and 8; say if it is needed at scale 1.
