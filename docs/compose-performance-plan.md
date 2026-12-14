# Compose memory and speed for mosaic-size channels

Status: plan created 2026-12-12 from a read-only code audit. Part A implemented 2026-12-12: steps 1-3 and 5-9; step 4 is closed without the fused pass (see notes). Not yet tried in the running app. Plane counts and "slow" findings are from code reading, not measured; step 1 produces the measurements.

Goal: make the Compose tab usable with Roman WFI mosaics as channels, in both modes the user works in: normal (in-memory) mode with reduced-size mosaics for preview work, and large-file mode with full-size mosaics (300-500 Mpx).

Notation: **P** is one full-resolution float32 plane (4 bytes per pixel). An RGBA image is 1P; a float64 plane is 2P; a byte mask is 0.25P.

## Audit findings (2026-12-12)

### Normal mode, three channels, composite on

| Moment | Planes |
|---|---|
| Idle | 7P: 3 raw, 3 full-resolution channel previews, 1 composite |
| After Align | 9P: one cached warp per aligned channel (`renderCache`) |
| Any refresh | peak 18-19P live, about 16P of garbage per refresh |
| Dedicated L channel | peak 22-27P |
| Each overlay layer | +2P idle (raw plus its window's RGBA) |
| Export, Send to Edit | about 12P |

Every refresh goes through `startGeneration` (`compose_render.go:36-187`) and reruns the whole pipeline at full resolution: all channel stretches, all previews, the composite, all histograms.

1. **The composite is built twice per refresh.** `buildComposePreviewData` (`compose_preview.go:99-106`) calls `processing.ComposeRGB` and then the `composeRGB` callback, which is always set; the first result is discarded.
2. **Previews are full resolution**: channel tiles (`compose_preview.go:55-77`), the composite (`:114`), overlay windows (`compose_overlay_ui.go:94`), blink frames (`compose_blink.go:43`).
3. **Stretching makes float copies only to produce bytes**: per channel a 1P stretch and a 0.25P clip mask (channels load with `ShowClip: true`, `compose_load.go:64`), kept alive in `channelPixels` for the shared histogram; `ComposeRGB` holds three stretched planes (`processing.go:186-200`, `render/renderer.go:9-27`).
4. **Buffer copies**: `image.NewRGBA` plus `copy` of an existing RGBA buffer at `compose_preview.go:114-115`, `compose_channels.go:188-189`, `compose_render.go:126-127`, `export/exporter.go:45-46`; `finalBuf` is held while the export dialog is open (`compose_export.go:180`).
5. **No debounce and no effective cancellation.** Overlay opacity and highlight-protect sliders refresh on every `OnChanged` (`compose_overlay_ui.go:401-430`). `renderGen.begin` cancels the context but the preview channel loop and `ApplyStretchParallel` never check it, so superseded renders keep running and allocating.
6. **Serial full-image loops** on the refresh and export path: `render.ComposeRGB`, `ToGrayRGBA`, `ApplyRGBLevels` (float64 math per byte), `HistogramRGB`, `histogramRGBLuminance`, `histogram.Compute`, `Float32RGBToRGBA`, `blendOverlayCtx`, `WeightedComposeRGB`, `buildSharedScaleChannelHistograms`, `ResizeChannel`, `RotateImageData90CW`, `WarpImageToSizeCtx` (`transformation.go:103-156`).
7. **Uncached work per refresh**: WCS warps for channels not on a shared drizzle grid (`processing.go:445`, `:514`); overlay warps (`renderCache` has length 3, `workspace_compose.go:177`); `TreatedStretchForSource` runs before the cache check (`compose_render.go:400`); PSF matching (`psf_match.go:86-111`).
8. **Heavy work on the UI thread**: Send to Edit (`compose_channels.go:179-191`), `refreshLayerPreview`, Magic (`magic_levels.go:260, 386-468`), Rotate 90, in-memory Reset Data (`compose_reset.go:151-168`), `saveChannelGray`, the pixel clones in Match Channel Stretch (`compose_stretch_ui.go:214-224`).
9. **`blurChroma`** (`lrgb.go:166-189`) is a naive serial 2D Gaussian calling `math.Exp` per tap. LRGB paths allocate about 10P (`lrgb.go:11-69`).
10. **Match Channel Stretch**: clones every channel's pixels (3P) though they are not changed; `composePercentile` (`compose_stretch_match.go:171-184`) makes a float64 copy (2P) and fully sorts it, four times per target.
11. **In-memory alignment** re-extracts star catalogs per pair and builds a full warp it then discards (`compose_align_ui.go:174-191`, `tweakreg_align.go:505-539`).
12. **Cross-channel clean** peaks near 20P (estimated): crop copies even when sizes match, three channels in parallel, per-pass copies and a uint32 visit plane (`compose_cross_channel_ui.go:69-113`, `clean.go:43-49`).
13. **FITS load** decodes every HDU, including diagnostic planes of a mosaic saved with Diagnostic Products, and allocates a raw byte buffer per HDU (`fitsio.go:44-96, 476-483`). Project load opens all files at once and keeps the previous images for rollback (`compose_project.go:189, 296-314`).
14. **Stale state**: `clearChannels` and `resetCompose` do not clear `renderCache`, `blinkPrepared` or `dedicatedL` (`compose_reset.go:184-268`). `runtime.GC` plus `debug.FreeOSMemory` run only there.

### Large-file mode

Manual only (`compose.largeFiles`, switchable only with nothing loaded). Idle near 0P (previews at most 1600x1600), peak about 3.25P (Match Stretch, Align). Dedicated L, LRGB and Blink are not supported.

15. **RGB Levels have no effect.** `RGBLevels` is never read in `disk_compose.go` (`:48`), the preview passes nil levels (`:225`) and `compose_render.go:117-127` does not apply them; each edit still triggers a full recompose.
16. **Rotate 90 does one full-plane read per output row** (`compose_large_store.go:693-707`, `compose_large_stretch.go:354-369`, `fitsio/stream.go:620-643`).
17. **Every refresh runs a full `ComposeDisk`**: three map-and-stretch passes, three planes written, single-threaded, one row per read; `diskCompositePreview` then reads every row but uses every step-th (`disk_compose.go:1087-1098`).
18. **Metadata-only changes load a full plane**: `largeJob` (`compose_channel_controls.go:50`) materializes the artifact for Mode, ShowClip and similar.
19. **I/O waste**: `ReplaceFromFITS` writes each plane twice (`compose_large_store.go:659-681`); large export encodes through per-pixel `At()` with a context check per pixel (`export/artifact_export.go:142-165`).
20. **Match Stretch and Align** materialize a plane and reuse the same float64-sort percentile (finding 10), about 3.25P per channel.

## Rules for every step

- Exported pixels must not change, except in the steps that say so. A step that changes preview pixels only says so.
- Peak memory must not rise in any step.
- Heavy work runs in a goroutine with UI updates through `fyne.Do`; preserve existing Compose patterns and the file split described in `AGENTS.md`.
- Never revert the Compose invariants in memory notes: pixel-space alignment with the full fitted affine, highlight-protected additive overlays, stretch-then-combine.
- Run `/check` at the end of each step; steps that touch `internal/processing` or `internal/fitsio` run `python -I scripts/check.py --all`.
- Update `docs/feature-list.md` in the steps marked user-visible.

## Steps

Part A is normal mode with no output change. Part B changes how refresh works. Part C is large-file mode. Part D is slower single operations. Each part is independent of the others except where noted.

### Part A: normal mode, no output change

1. [x] **Measure.** Add stage timing and memory lines to the Compose refresh (`startGeneration`): per-channel stretch, compose, levels, histograms, total, with `PeakWS` as in the mosaic log (`mosaic.LogMemory`, or move that helper to a shared package). Add benchmarks on synthetic 8k x 8k channels for `buildComposePreviewData`, `ComposeRGB`, `ApplyRGBLevels`, `HistogramRGB`, `WarpImageToSizeCtx`, `blurChroma`. Record a baseline in "Measurements". No behavior change.

2. [x] **Remove the duplicate composite.** In `buildComposePreviewData`, call the plain `processing.ComposeRGB` only when `composeRGB` is nil or fails. Test: the callback result is used and `ComposeRGB` is not called when the callback succeeds.

3. [x] **Stop copying RGBA buffers.** Wrap an existing buffer as `&image.RGBA{Pix: buf, Stride: 4 * w, Rect: ...}` at the five sites in finding 4, and release `finalBuf` references as soon as the encoder has it. Tests: image bytes unchanged; no second allocation of image size.

4. [ ] **Fused channel preview.** (Closed 2026-12-12 without the fused pass: stretched planes are released per channel; see notes.) Extend `processing.StretchToGrayRGBA` to handle `ShowClip` inline (same clip colors) and to fill histogram bins in the same pass, and use it for Compose channel tiles and overlay windows so no stretched float plane or mask is kept. Histogram Equalization keeps the two-step path. Tests: RGBA bytes and histogram identical to the current path for every mode, with and without clip overlay and NaN pixels.

5. [x] **Compose straight into bytes.** In `ComposeRGB` (and `render.ComposeRGB`), stretch each channel directly into its byte slot of the output buffer, one channel at a time and row-parallel, instead of holding three stretched planes. Same for the artistic overlay blend where it does not need the float plane. Tests: byte-identical composite for every stretch mode, alignment state and overlay set covered by the existing tests.

6. [x] **Parallel row loops.** Parallelize by rows (existing `parallelRows`) the loops in finding 6, and replace `ApplyRGBLevels` per-byte float math with an exact 256-entry lookup table per channel. Compute mean and variance from the 256-bin histogram in one pass where the input is bytes. Tests: byte-identical outputs; statistics equal within 1e-9 relative (summation order changes).

7. [x] **Debounce and real cancellation.** Coalesce refresh requests so at most one render runs and one is queued; debounce overlay sliders (about 100 ms, or render on change end). Check the context per channel in the preview loop and per chunk in `ApplyStretchParallel` and the fused pass. Tests: a burst of N requests produces at most two renders; a cancelled render returns without building the composite.

8. [x] **Clear stale state and free memory.** Clear `renderCache`, `blinkPrepared` and `dedicatedL` in `clearChannels` and `resetCompose`; grow `renderCache` with the number of sources so overlays are cached; check the cache before computing star treatment; drop `previousImgs` as early as rollback allows. Call `mosaic.ReleaseMemory` (or a shared equivalent) after channel replacement, project load, export and Send to Edit. Tests: caches empty after clear; an aligned overlay is warped once across two refreshes.

9. [x] **UI-thread work to goroutines.** Move the operations in finding 8 off the UI thread with a progress dialog where they take more than a moment. For Magic, evaluate the star test only at the strided sample points instead of building a full mask. Tests: Magic levels identical to the current implementation on the existing fixtures.

### Part B: how refresh works

10. [ ] **Dirty tracking.** Keep per-channel preview and stretched-byte results keyed by that channel's stretch parameters, alignment and source identity; on a refresh rebuild only what changed. An RGB Levels edit re-applies the lookup table to a cached pre-levels composite and does nothing else. Cost: the cached pre-levels composite (1P at preview size after step 11). Tests: a levels edit triggers no channel stretch; a single-channel edit restretches one channel.

11. [ ] **Display-resolution previews.** Build channel tiles, the composite, overlay windows and blink frames from a cached linear downsample of each source (long side at most 8192, matching Mosaic plan step 10; agree the cap with the user). Export and Send to Edit stay full resolution through the existing full compose. Pixel picker and alignment tools read the full-resolution data through one coordinate-mapping helper. Preview pixels and preview statistics change slightly for images above the cap; images at or below it are unchanged. User-visible: update `docs/feature-list.md`. Tests: coordinate mapping round trips; a source under the cap renders byte-identically to before.

12. [ ] **Automatic large-file mode offer.** When a file being loaded would exceed a memory estimate for normal mode (from the plane counts here and physical memory), offer to switch to large-file mode before loading. User-visible: update `docs/feature-list.md`. Tests: threshold decisions from stubbed memory sizes.

### Part C: large-file mode

13. [ ] **Apply RGB Levels in large mode.** Read `RGBLevels` in the disk compose preview and in export and Send to Edit, using the same lookup table as step 6, and make a levels-only edit re-apply levels to the cached preview without a recompose. This is a behavior fix: large-mode previews and exports change to match normal mode. User-visible: update `docs/feature-list.md`. Tests: large-mode output equals normal-mode output for the same levels on a small image.

14. [ ] **Blocked rotate.** Replace the row-at-a-time rotate in `RotateArtifact90CW`, `largeRotateChannel` and `ReadRowRotatedCW` users with a blocked transpose that reads strips of K source rows sized to a memory budget and writes K columns. Tests: output identical to the current rotate on odd sizes; read count bounded by height / K.

15. [ ] **Preview without a full disk compose.** Build the large-mode composite preview by sampling the source artifacts at preview resolution through the same mapping and stretch code, and run the full-resolution `ComposeDisk` only for Export and Send to Edit. Skip unused rows in `diskCompositePreview`. Preview pixels may differ slightly from the downsample of a full compose; exports do not change. Tests: preview within a stated tolerance of the downsampled full compose; export unchanged.

16. [ ] **Metadata-only changes without loading a plane.** In `largeJob`, materialize the artifact only for operations that read pixels (Auto, AutoMTF, Magic, Match); Mode, ShowClip, Apply and Offset update metadata and re-render the preview. Tests: no artifact lease taken for a mode change.

17. [ ] **Parallel and strip-based disk I/O.** Run `ComposeDisk` passes over row strips in parallel with multi-row reads; write `ReplaceFromFITS` planes once; give the export encoders row or strip RGBA access with a context check per row instead of per pixel. Tests: outputs byte-identical; benchmark before and after.

### Part D: single operations

18. [ ] **Percentiles without float64 sort.** Replace `composePercentile` with a selection on one float32 scratch copy (exact, 1P instead of 2P and no full sort), compute reference statistics once per Match, and drop the pixel clones in Match Channel Stretch. Applies to both modes. Tests: identical percentile values on fixtures including NaN.

19. [ ] **Separable chroma blur and LRGB in strips.** Make `blurChroma` a separable Gaussian with a precomputed kernel, row-parallel, and process `ApplyLRGBToRGBA` and `ApplyDedicatedLToRGBA` in row strips to cut the 10P of planes. Output differs only by floating-point rounding. Tests: within 1 byte level of the current output on fixtures.
    Note 2026-12-12: `blurChroma` is already a separable Gaussian with a precomputed kernel (step 6 of `docs/luminance-layer-plan.md`), serial. Remaining here: row-parallel blur and the strip processing of `ApplyLRGBToRGBA` / `ApplyDedicatedLToRGBA`.

20. [ ] **Parallel affine warp and cached WCS warps.** Parallelize `WarpImageToSizeCtx` by rows; cache the WCS-warped raw plane for channels not on a shared grid, keyed by source and reference. Tests: warp output identical; a second refresh does not warp.

21. [ ] **Alignment without repeated extraction.** In-memory alignment extracts each channel's catalog once and fits on catalogs (`selectSpatiallyDistributedStars` plus `FitCatalogResidual`, as large mode does), without building the discarded warp. Keep the fitted affine identical. Tests: same affine as today on the alignment fixtures.

22. [ ] **Cross-channel clean buffers.** Skip crop copies when dimensions match, clean into the final buffer, reuse buffers between passes, use a smaller visit-mark type, and bound channel concurrency by memory. Tests: identical cleaned output.

23. [ ] **Selective, chunked FITS load.** Load only the SCI (and DQ where used) HDU for Compose channels with `LoadFileSelective`, decode in chunks without a whole-HDU byte buffer, and bound project-load concurrency by memory. Tests: loaded pixels identical; a mosaic with diagnostic extensions loads only SCI.

## Expected effect

From plane counts, not measured.

| State (normal mode, 3 channels) | Refresh peak | Idle |
|---|---|---|
| Today | 18-19P | 7P |
| After Part A | about 8P (3 raw, 4 old previews, 1 new composite, new previews replacing old) | 7P |
| After Part B, above the preview cap | 3P raw plus small previews | 3P raw plus small previews |

Large-file mode stays near 0P idle; Part C removes the full recompose per refresh, the quadratic rotate and the dead RGB Levels.

## Implementation notes (Part A, 2026-12-12)

- New package `internal/parallel`: `Chunks` and `Range` run a loop over fixed 262144-element chunks. Reductions combine per-chunk results in chunk order, so results do not depend on the CPU count. Inputs of one chunk or less run exactly as the old serial loops.
- Step 1: the refresh logs `mem[compose refresh: start]` and `mem[compose refresh: computed]` (with `PeakWS`), plus compose and levels timings. Only `BenchmarkBuildComposePreviewData` was added; the other benchmarks listed in the step were not.
- Step 2: `buildComposePreviewData` runs the plain `processing.ComposeRGB` only when the workspace compositor is absent or fails.
- Step 3: `rgbaImageFromBuffer` wraps the buffer at the composite preview, the legacy `updatePreviews` and Send to Edit; `export.FromRGBABytes` wraps too. The large-mode preview copy (`compose_render.go`, at most 1600x1600) is unchanged.
- Step 4, closed without the fused pass: the per-channel stretched planes are kept past their own channel only when the shared-scale histogram is on. The fused stretch-to-RGBA pass was not written: channel statistics (`histogram.Compute`, `EstimateBackground`) are computed on the stretched plane, and its histogram bins depend on the plane's min and max, so a byte-identical version needs two stretch passes per channel. That doubles the stretch time on every refresh to save one transient plane, which is a poor trade; display-resolution previews (step 11) remove the cost instead. One stretched plane and its clip mask are still allocated per channel, one channel at a time.
- Step 5: `ComposeRGB` stretches one channel at a time into its byte slot (`render.NewRGBABuffer`, `render.FillChannel`), so one stretched plane is alive instead of three. It still makes the float plane; stretching straight to bytes was not done.
- Step 6: parallel and exact: `render.ComposeRGB`, `ToGrayRGBA`, `ApplyRGBLevels` (256-entry table), `Float32RGBToRGBA`, `blendOverlayCtx`, shared-scale histograms. Parallel with last-digit changes in mean or deviation on inputs above one chunk: `histogram.Compute`, `HistogramRGB`, `histogramRGBLuminance`. Also parallel and exact (second pass, same day): `WeightedComposeRGB`, `ResizeChannel`, `RotateImageData90CW`, `WarpImageToSizeCtx` (the row-parallel half of step 20; the WCS warp cache is still open) and the star-peak scan in `detectStarMask`.
- Step 7: `composeRenderQueue` allows one running render and one waiting; a new request cancels the running one and replaces the waiting one, keeping every completion callback. The preview loop checks the context per channel. No timed debounce was added because requests now coalesce; `ApplyStretchParallel` still has no context check, so a cancelled render finishes the channel it is on.
- Step 8: `clearRenderCaches` runs in Clear Channels and Reset Compose (warp cache, blink frames, and a dedicated luminance image that has a path to reload from). The warp cache grows to cover overlay layers. A cached treated warp is reused before the star-treated stretch is recomputed. `mosaic.ReleaseMemory` runs after an export, a channel load, a project load, Send to Edit and a gray channel save. `previousImgs` is still held until a project load succeeds: it is the rollback copy, so it cannot be dropped earlier.
- Step 9: Send to Edit, in-memory Reset Data and Save Channel Gray run in background jobs with a progress dialog; overlay window previews render in a goroutine with a per-layer generation; Match Channel Stretch no longer copies pixel planes. Magic and Rotate 90 still run on the UI thread, but their loops are now parallel (the star-peak scan and the rotate); moving them needs job plumbing in the channel-controls helper. The strided-sample idea for Magic was not used because dilated star masks depend on every peak, so it would not be identical.

## Measurements

`BenchmarkBuildComposePreviewData` (three 4096x4096 channels, composite on, after Part A, 12th Gen i7-1260P): 1.25 s and 888 MB allocated per refresh. No baseline was taken before the changes.

## Open questions

- Step 11: is an 8192-pixel preview cap acceptable in Compose, with full resolution only at Export and Send to Edit?
- Step 13 changes large-mode output (levels start working). Confirm that is wanted as described.
- Which operations hurt most in practice (slider lag, load, align, export)? That can reorder Parts A-D.
- Dedicated L, LRGB and Blink are unsupported in large mode; adding them is not in this plan.
