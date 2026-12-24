# Work status

Open TODO lists and the state of multi-session work. Plans themselves live in `PLAN.md` and `docs/*-plan.md`; this file says where each one stands so any session or model can resume. Update it when pausing or finishing an item. Dates are absolute.

## In progress

### Science tab (plan 2026-12-24)
Plan: `docs/science-tab-plan.md`, 20 steps (1-19 plus 11a) in six parts; no step implemented. Version 1: aperture photometry with errors, AB/ST magnitudes, TAN sky coordinates and ECSV/CSV/FITS-table catalogs from a linear drizzle result, in a new `internal/science` package, `cmd/photom`, and a Science tab behind `features.ScienceTab` (default off until the user validates against photutils in step 19). Mosaic gains provenance cards, a corrected `BUNIT`, and an optional propagated `ERR` plane. Steps 2 and 16 are tagged hard (unit handling, drizzle kernels). The plan's decisions were confirmed by the user on 2026-12-24 (flag off until validated, FITS table export added, `EXPTIME` untouched, tab after Examine, error plane opt-in).

### Alignment results review (implemented 2026-12-12)
Plan: `docs/alignment-review-plan.md` (all 7 steps implemented; not yet tried in the running app). Tabbed results (Failed / Needs review / Succeeded / Coverage), run-relative review triggers, stepping blink review window with star stamps and residual plot.

### Roman WFI exposure-group alignment (implemented 2026-12-12)
Plan: `docs/roman-exposure-align-plan.md`, all seven steps implemented; checks pass; not yet checked by the user in the running app. Each Roman exposure's detectors (`WFI01`-`WFI18`) are aligned as one rigid unit: their stars are pooled in reference pixel space through each detector's exact GWCS, one polished transform is fitted per exposure and applied to every detector, and a per-detector check refines a detector only when its own stars disagree by more than 0.5 px. No merged file is written (the user chose this over a merged 18-extension FITS). Missing, unreadable or excluded detectors are listed per exposure at the end of alignment. Deviations from the plan, with reasons, are in its Implementation notes (setting stored inverted; edge-star filter and `processing.PolishCatalogFit`; grouped exposures held fixed in bundle adjustment). Open: the user's run of the F062 set against the F146 drizzle reference, compared with the 2026-12-10 per-detector run (`wfi03` should be flagged and refined), then a blink against the earlier mosaic.

### Roman WFI `_cal.asdf` support (implemented 2026-12-08)
Plan: `docs/roman-wfi-plan.md`, all seven steps implemented and tested on the 18-detector F146 set in `TestImages/Roman`. Not yet checked by the user in the running app (filter batch, align, full 18-detector build). Open: drizzle maps each pixel through the exact GWCS serially (~12 s per detector); parallel row mapping is a possible follow-up.

2026-12-10: alignment of the user's 186-file F062 set to an F146 drizzle reference failed for every frame because star extraction found 0-1 stars (cosmic-ray tests rejected the undersampled PSF). Fixed with `StarExtractOptions.UndersampledPSF` for Roman inputs; 185/185 readable files now align in a scratch run. Follow-up the same day: `r0108303005001002004_0001_wfi02` had passed only on the raw-catalog retry with 3 supporting stars (-72 px, 0.42 deg) and `..004_0003_wfi06` chained off it; raw-retry direct fits are now provisional and lose to a chain fit (both now within 0.14 px of the pipeline WCS). `..004_0001_wfi03`'s +22 px correction is real: its pipeline WCS disagrees by (-3, +22) px with every overlapping frame, including its own dither. The truncated `..006_0003_wfi18` was moved to the Recycle Bin for re-download. Not yet checked in the running app.

### Drizzle performance for large Roman sets (implemented 2026-12-11)
Plan: `docs/drizzle-performance-plan.md`, all eleven steps implemented with measurements recorded there. One Roman detector drizzles in 0.07-0.21 s (was 25 s); the 18-detector half-scale test build with CR rejection takes 17 s. Changes: box-sized CR temp files, parallel overlap-only median model, budgeted CR workers, banded parallel drizzle kernels, next-frame prefetch, a verified pixel-map interpolation grid (0.005 px tolerance), ERR skipped where unused, per-build ASDF pixel cache, sky pair prefilter. Not yet checked by the user in the running app on a full 200+ frame layer (build time, peak memory, blink against an earlier mosaic). CR mask follow-up done the same day (row-parallel blot, concurrent ASDF plane decode, six mask workers). Open: confirm the grid tolerance; `combineMinMed` frame-count question.

### Drizzle memory use for large mosaics (plan 2026-12-11)
Plan: `docs/drizzle-memory-plan.md`. Steps 1-7 and part of step 8 implemented 2026-12-11; checks pass; not yet tried in the running app on a full Roman layer. Done: Go memory limit and collections at stage boundaries, old result and preview released before a rebuild, weights plane dropped unless asked for, preview rendered without the stretch copy and mask, input pixels freed before a build, chunked FITS write with Save off the UI thread, measure-mode leak, Flash without preview copies. Expected rebuild peak falls from about seven canvas planes to about three (from plane counts, not measured). A mosaic sent to Examine stays in memory across a rebuild by the user's decision. Open: steps 9-12 (size estimate in the UI, downsampled preview, CR model on disk, banded disk-backed final pass) only if scale 1 still does not fit; peak numbers from a real build's debug log.

### Compose memory and speed for mosaic-size channels (plan 2026-12-12)
Plan: `docs/compose-performance-plan.md`, 23 steps in four parts. Part A implemented 2026-12-12 (checks pass, not yet tried in the running app): steps 1-3 and 5-9; step 4 closed without the fused preview pass (reason in the plan's "Implementation notes"). Done: composite built once per refresh, RGBA buffers wrapped not copied, one stretched plane at a time in the compose, parallel levels/histogram/gray/overlay loops (`internal/parallel`), one running and one waiting render, caches cleared on Clear and Reset, Send to Edit off the UI thread. Also parallel: weighted compose, resize, rotate, affine warp, Magic star scan; Reset Data, gray save and overlay previews run in the background. Magic and Rotate 90 still run on the UI thread. Open: Part B (dirty tracking, display-resolution previews), Part C (large-file mode, including RGB Levels reported as having no effect there; not verified), Part D.

### Luminance layer in both Compose modes (plan 2026-12-12)
Plan: `docs/luminance-layer-plan.md`, seven steps; step 1 (layer `Role`, luminance layers excluded from blend, weights and weighted count; no UI) and step 2 (`lrgbRow` kernel extracted from `ComposeLRGB`, bit-identical) and step 3 (normal-mode render uses the luminance layer as L, `compose_luminance.go`; also fixed artistic-mode LRGB bytes being clamped to 0/1) and step 4 (role selector in the layer window, **Compose > Add Luminance Layer...**, one luminance layer at a time, refused in large-file mode) and step 5 (large-file mode: streaming LRGB pass in `disk_lrgb.go` for a luminance layer and synthetic LRGB; chrominance smoothing and Dedicated L still rejected there) and step 6 (separable chroma blur shared by both modes, rolling-window smoothing in large-file mode) done 2026-12-12. Step 7 (Dedicated L folded into the luminance layer: old projects migrate on load, the Dedicated L menu items and state are gone) done 2026-12-12. All seven steps are implemented. Not checked in the running app (normal and large-file mode, an old project with Dedicated L). Open: the plan's open questions 1, 2, 4, 5 were implemented with the plan's assumptions and never confirmed. A layer gets a colour or luminance role; the luminance layer's aligned, stretched plane feeds the existing LRGB math through one row kernel shared by normal and large-file mode (streaming pass in `ComposeDisk`).

### Star tools behind a feature flag (2026-12-10)
The Compose star tools (star maps, Gentler Star Stretch, White Stars, preview, diagnostics) are not production ready and are hidden behind `features.StarTools` (`internal/features`, default off). Enable with `GOFITS_FEATURES=star-tools` or by flipping the default. With the flag off, saved star settings are kept in projects but not applied (`composeStarTreatments.sync`, `whiteningReference`). `internal/ui` tests run with the flag on (`TestMain` in `features_test.go`). Not yet checked in the running app. Open: decide what the star code needs before the flag default becomes on.

### Chip-selective loading (paused 2026-06)
Goal: every FITS data-load site reads only the chips/extensions it needs.

Done: shared helpers in `internal/mosaic/input_loader.go` (`chipDecodePredicate`, `loadChipFromDisk`, `loadCleanedSCIForExtraction`); Build reload `loadFrameFromDisk` (`frame_loader.go`) uses them. Guarded by `TestLoadCleanedSCIForExtractionMatchesFullLoad` and `TestLoadFrameFromDiskMatchesFullLoad`.

Remaining, in order:
1. Project load (`internal/ui/mosaic_project.go`, inputs loop and reference): calls `mosaic.LoadInputsFromPath` per saved input, loading the whole file with pixels. Switch to `mosaic.LoadInputsMetadataFromPath` and pick the saved `SCIExt` chip; align/build stream pixels later. Verified safe: post-load only uses dims/status/preview-reset.
2. Set Reference Baseline (`internal/ui/workspace_mosaic.go`): `mosaic.LoadInputFromPath(path)` loads pixels for a reference that only needs metadata. Check nothing uses `referenceInput` pixels before align/build (`enterStarMode` uses input[0]).
3. `ensureInputPixelsLoadedAt` (`internal/ui/mosaic_methods.go`): single-input reload still loads the whole file; could use `loadChipFromDisk`. Low priority.
4. Review and probably leave: `blinker_window.go`, Compose channel load, `badpix/clean.go` use `fitsio.LoadFile` for a single displayed image.

Rule: prefer metadata-only load when pixels are not needed yet; use `loadChipFromDisk` when one chip's pixels are.

### Disk-backed Compose (large-file mode)
Plan and checkboxes: `PLAN.md`. Weighted multi-channel steps 1-3 done; step 4 (bounded disk-backed weighted composition) and step 5 (regression/docs) open. The nine-step completion plan below it is unstarted.

### NIRCam sky background matching
Plan: `docs/sky-background-matching-plan.md`. All three stages implemented as of 2026-07-12 (`computeDifferenceSkyPlanes` / `match+plane`, per-cell median overlap samples with outlier-edge dropping, amp pedestal + row destripe). Not yet validated together on the user's OMC3_SE NIRCam set. Revised diagnosis: the visible flat steps are dither-coverage boundaries, not amplifier boundaries; `match` pins each connected component to its own zero point, `globalmin+match` partially mitigates. Never reintroduce own-frame background plane fitting on nebula data.

### Exposure combine (multi-chip exposures into one working/ FITS before alignment)
Approved 2026-07-03 as six pause-safe stages; the plan file was kept outside the repo and is no longer present. Known design: drizzle an exposure's chips at load time into one combined FITS in `working/` beside the sources, with the WHT weight map as an IMAGE extension consumed verbatim by `drizzlePixelWeight` (WeightERR output weights are rate-space inverse variance). Status: stage 1 was implemented (per-exposure combine into cached working FITS, commit 2026-07-05); later stages need the plan rewritten into `docs/exposure-combine-plan.md` before continuing.

## Finished multi-session work (for orientation)
- Mosaic workspace refactor (2026-05-30): `workspace_mosaic.go` constructor plus `mosaicWorkspace` methods across `mosaic_*.go`. Conversion technique that stayed compiler-safe: promote a local to a `ws` field and delete the local so the compiler flags every use; convert closures to methods in dependency order; repoint call sites by whole-token replace (never replace bare `preview`, a substring of several identifiers).
- Compose workspace refactor (2026-09): see `docs/compose-workspace-refactor-plan.md` and the Large files section of `AGENTS.md`.
- Drizzle and alignment streaming (2026-06): inputs stream from disk, CR models use temp files, alignment runs on star catalogs extracted under a memory budget. Legacy warp modes (`RScale`, `GeneralAffine`) still need resident pixels.

## Audits
The 2026-10-29 cloud code review produced a numbered findings list (H1..H6 and others) that was not saved into the repo. When it is recovered or redone, put it in `docs/audit.md` with one checkbox per finding.
