# Alignment results review plan

Goal: after Align/Register Frames, the user should see at a glance which
alignments failed or look doubtful, and check doubtful ones visually, without
scrolling through hundreds of rows.

Decisions (confirmed by the user, 2026-12-12):
- Results window gets tabs: **Failed**, **Needs review**, **Succeeded**, and
  **Coverage** (Roman only, replaces the separate coverage pop-up).
- Tab titles carry counts. The window opens on Failed when anything failed,
  else Needs review when non-empty, else Succeeded.
- One line per image in a virtualized list; clicking a row opens the existing
  Diagnostics window. Succeeded is sorted worst RMS first.
- Needs review rows start unchecked. Apply and Export CSV sit below the tabs
  and act on all tabs; failed rows cannot be applied. Select all / none.
- Needs review triggers (any one; each row shows its reasons):
  1. estimator warning (weak solution, low inlier fraction, clustered stars,
     general affine possibly overfit);
  2. fewer than 10 matched stars, or catalog support under 50%;
  3. RMS above 3x the run's median RMS, or above 1 px;
  4. shift or rotation more than 5 robust deviations (MAD-based) from the
     run's median correction;
  5. aligned through a chain intermediate, or accepted only on the
     raw-catalog retry;
  6. Roman: detector refined on its own, or disagreeing with its exposure by
     more than 0.5 px without refinement.
- One review window steps through the Needs review list (Previous / Next,
  Accept / Reject set the row's Apply check and advance). It shows:
  - overlap blink: the frame resampled with its new alignment onto the
    reference grid, cropped to the shared overlap, alternating with the base
    image (~2 Hz auto, or A/B manual);
  - a 3x3 grid of zoomed star stamps around matched stars, blinking the same
    way;
  - the existing residual plot (`alignmentPlotImage`) beside the blink.
- "Base" = the image the frame was aligned to: the reference baseline, the
  chain intermediate, or for Roman the overlapping reference-exposure
  detector.

Reuse found:
- `mosaic.plannedInput.mapPixelExact` (drizzle.go) maps a frame pixel to
  reference pixels with WCS + ManualTransform.
- `mosaic.resolveFramePixels` / `loadChipFromDisk` reload pixels for streamed
  inputs.
- `processing.StretchToGrayRGBA` turns a plane into a stretched image.
- `alignmentPlotImage` (alignment_results.go) draws the residual panels.
- No existing blink helper takes two arbitrary images (Mosaic Blinker scans
  `debug_*.fits`, Compose blink is workspace state), so a small one is new.

## Steps

- [x] 1. **Record how each result was reached.** Add `StarAlignmentResult`
  fields `AlignedVia string` (`direct`, `chain`, `group`, `detector`,
  `propagated`), `ProvisionalRetry bool`, `BaseIndex int` (input index of the
  image it was fitted against; -1 for a pooled reference) and
  `CatalogSupport float64`. Set them in every success path of
  `alignInputsByStars`. Tests: synthetic runs cover direct, chain and group
  routes.
- [x] 2. **Classify results.** New pure `ui` (or `mosaic`) helper
  `classifyAlignmentResults(results) []alignmentVerdict` with
  `{Status: failed|review|ok, Reasons []string}` implementing triggers 1-6
  with run-relative medians/MADs. Tests: table-driven per trigger, small runs
  (fewer than 5 successes skip the run-relative triggers 3b/4), all-good run
  gives an empty review list.
- [x] 3. **Tabbed results window.** Replace the row/scroll body in both
  results dialogs in `workspace_mosaic.go` (main align flow and the second
  copy) with one shared builder `newAlignmentResultsView` in a new
  `internal/ui/alignment_results_view.go`: AppTabs with counted titles,
  `widget.List` rows (check, name, shift, rotation, RMS, stars, reasons),
  row tap opens Diagnostics, Select all / none, shared Apply / Export CSV,
  Coverage tab replacing `showRomanCoverageDialog` in that flow. Initial tab
  per the rule above. Tests: view-model tests for tab membership, counts,
  default checks, initial tab.
- [x] 4. **Overlap renderer.** New `mosaic.RenderAlignmentPair(target, base
  Input, result StarAlignmentResult, maxSide int) (AlignmentPairImages,
  error)`: compute the overlap box in reference pixels from both footprints,
  sample both images onto that box (bilinear, inverse mapping through the
  exact mappers, downsampled so the longer side <= maxSide), and cut nine
  64x64 full-resolution stamps around the brightest matched stars spread
  over the overlap. Both planes share one stretch (computed from the base).
  Runs in a background goroutine with a progress dialog. Tests: synthetic
  pair with a known offset renders stars at the same pixel after alignment
  and offset before; non-overlapping pair returns an error.
- [x] 5. **Two-image blink widget.** Small reusable widget in
  `internal/ui/blink_pair.go`: two `image.Image`s, auto toggle on a ticker
  (stopped on window close), manual A/B button, label showing which image
  is visible. UI updates through `fyne.Do`.
- [x] 6. **Review window.** `showAlignmentReviewWindow` stepping through the
  Needs review rows: header with name and reasons, overlap blink, stamp grid
  blink, residual plot, Previous / Next, Accept / Reject (sets the row's
  check in the results view and advances). Opened by a "Review..." button on
  the Needs review tab. Renders the current item in the background and
  prefetches the next one.
- [x] 7. **Docs.** `docs/feature-list.md`, `docs/user-guide.md` (results
  tabs, triggers, review window), `docs/STATUS.md`; `/check`.

## Risks

- Run-relative triggers need enough successes; tiny runs fall back to the
  absolute limits only.
- The review renderer loads two full frames per item (~1-3 s for a 4088 px
  Roman detector); prefetch hides most of it.
- Two results-dialog copies in `workspace_mosaic.go` must both move to the
  shared builder, or they will drift.

## Implementation notes (2026-12-12)

- Step 1: `StarAlignmentResult` gained `AlignedVia` (`direct`, `chain`, `exposure`, `exposure chain`, `sibling chip`), `ProvisionalRetry`, `BaseIndex` and the centre shift (`CenterShiftX/Y`, `HasCenterShift`, computed in the final loop). `CatalogSupport` was not added: the existing `FinalSupportPercent` serves.
- Step 2: `classifyAlignmentResults` (`internal/ui/alignment_review.go`). Additions to the agreed triggers: the run-relative RMS test also needs RMS > 0.1 px, and the correction outlier test uses robust-scale floors of 0.5 px and 0.01 deg, because all detectors of a Roman exposure share one correction and make the spread near zero. "affine fit is not materially better than RScale" is not a review reason.
- Step 3: both results dialogs call `showAlignmentResults` (`alignment_results_view.go`). Reference rows stay in Succeeded and checked, as before.
- Step 4: `mosaic.RenderAlignmentPair` (`alignment_pair.go`) inverts each frame's mapping by Newton iteration on a 16-px node grid and interpolates between nodes; each image gets its own percentile stretch (not one shared stretch), because the base may be in other units.
- Steps 5-6: `blinkPair` (`blink_pair.go`) and `showAlignmentReviewWindow` (`alignment_review_window.go`); renders are cached per row and the next row is prefetched.
- Revised after the first real run (432 Roman F213 detectors against an external baseline, all flagged): "low RANSAC inlier fraction", "low final support fraction" and "general affine fit may be overfit" are no longer review reasons. The fraction warnings divide by the whole source catalog, which is low whenever the frame's catalog is deeper than the reference's; support is now flagged only below half the run's median. The overfit warning fires on six or fewer final pairs, so the matched-star test (now including 0 matches) covers it. Row lines show stars and RMS first.
- Second real run (2026-12-12): the review showed the F213 group fits "way off". Causes: (1) the F062 drizzle reference gave only 723 stars because the compact-peak cosmic-ray tests ran on it (Roman drizzles are now extracted as undersampled: 5192 stars); (2) a pooled exposure fit with 6 pairs, 4 supporting stars and RMS 5 px was accepted as a provisional fit (pooled fits now need 12 pairs and RMS <= 1 px, in `fitPooled`). After both, all 24 F213 exposures align within 0.35 reference px. Grouped detectors are now judged by the exposure fit (`GroupMatchedStars`, `GroupRMS`), and chain fits are flagged only below 30 stars.
- Not done: user validation in the running app.
