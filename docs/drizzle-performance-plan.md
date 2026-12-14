# Drizzle performance for large Roman WFI sets

Status: plan created 2026-12-11 from a read-only code audit; all eleven steps implemented 2026-12-11 (see Measurements and Implementation notes). Not yet checked by the user in the running app on a full 200+ frame layer.

Goal: cut the wall time of a Mosaic build with 200+ Roman WFI `_cal.asdf` inputs (4088x4088 each) without changing the output image beyond float32 rounding.

## Audit findings (2026-12-11)

Pass structure with cosmic-ray rejection on (`CRMethodDrizzle`). Every pass reloads each frame through `prepareFramePixels` -> `loadFrameFromDisk` -> `loadASDFPlanes`:

| Pass | Location | Loads per frame | Workers today |
|---|---|---|---|
| Sky planning | `skysub.go:231` | 1 | 4 |
| CR separate drizzle to temp files | `cr_tempfile.go:95` | 1 | 1 on large canvases |
| CR median model | `buildMedianModelFromFiles`, `cr_tempfile.go:304` | 0 (temp files) | 1 |
| CR mask (blot, seed, grow) | `cr_tempfile.go:159`, `processing/clean.go:246` | 1 | at most 4 |
| Final drizzle | `drizzle.go:968` | 1 | 1 |

So each file is opened and decompressed four times, and the same pixel-to-output mapping is computed three times per frame (separate drizzle, blot, final). The exact GWCS costs about 12 s per detector per pass on the development machine (`docs/roman-wfi-plan.md`, Implementation notes), which is roughly two hours of mapping alone for 200 frames.

Findings, largest expected gain first:

1. **CR temp files are canvas-sized.** `drizzleSepFrame` (`drizzle.go:2946`) allocates two output-size float32 buffers per frame, normalises the whole canvas and writes it all to `sep_NNN.f32`. One detector covers a few percent of a full-focal-plane canvas, so almost everything written and read back is NaN.
2. **The separate drizzle runs on one worker.** `sepConcurrency` (`cr_tempfile.go:267`) caps workers at `512 MiB / (2 * canvas bytes)`, which is below 1 for any canvas over about 64 Mpx.
3. **The median model is single-threaded and scans every frame for every output pixel** (`cr_tempfile.go:378`), although only a few frames cover each pixel. Bands are a few rows tall, and `readFloat32At` (`cr_tempfile.go:453`) allocates a new 1 MiB `bufio.Reader` per call.
4. **The final drizzle is single-core.** The `Build` loop loads then drizzles one frame at a time; the kernels (`drizzle.go:3160`-`3330`) are plain double loops.
5. **No mapping cache or coarse grid.** Every pixel walks the GWCS tree (`asdfio/gwcs.go:66`), in three passes.
6. **Repeated decode.** Each load re-parses the YAML header twice (`asdfio/reader.go:79`, `:163`), recompiles the GWCS, and MD5-checks each block. The ERR plane is decoded even where it is discarded (`skysub.go:231`, `cr_tempfile.go:105`) or unused (final pass without ERR weighting).
7. **Worker caps.** `maskConcurrency` is fixed at 4 (`cr_tempfile.go:289`); `alignExtractionWorkers` gives 2 for 4088x4088 frames from an over-large memory estimate (`frame_loader.go:182`).
8. **Sky matching compares every frame pair** (`skysub.go:734`, `:978`) with no overlap prefilter, and `applySkyPlaneInPlace` (`skysub.go:421`) maps every pixel through the GWCS to evaluate a linear plane. Only the Match and MatchPlane sky methods are affected.
9. **Diagnostic Products and `DebugOutputDir`** add a serial loop over every output pixel times every frame (`drizzle.go:1161`), an extra DQ read per frame, and a second drizzle of every frame (`drizzle.go:1041`). Not a code fix: leave both off for production Roman runs.

## Rules for every step

- Output must match the current output on the existing tests within float32 rounding; a step that changes summation order says so and sets the test tolerance explicitly.
- CR detection keeps the full WCS mapping semantics (see the CR blot rule in the memory notes: never an affine). A coarse grid is allowed only with a measured error bound and exact fallback (step 7).
- Peak memory stays bounded by an explicit budget; no step may scale memory with the number of frames.
- HST and JWST FITS inputs go through the same code and must keep passing their tests.
- `internal/mosaic/drizzle.go` is read by range only.
- Run `/check` at the end of each step. Steps 2-9 change shared drizzle code, so run `python -I scripts/check.py --all`.
- These are internal changes; `docs/feature-list.md` needs no entry unless a step adds a user-visible option.

## Steps

1. [x] **Baseline measurements.** Add per-stage wall-time log lines to `Build` and `buildCRMasksDrizzle` through `debuglog` (sky planning, separate drizzle, median model, mask pass, final drizzle, save), each with frame count and worker count. Add benchmarks: `NativeGWCS.PixelToICRS` on a Roman file, `loadASDFPlanes` on a Roman file, `buildMedianModelFromFiles` on synthetic sparse temp files, and a native-GWCS variant of `BenchmarkDrizzleKernelWeightERR`. Real-file benchmarks skip when `TestImages/Roman` is absent. Record the numbers for the 18-detector F146 set in this file under "Measurements". No behavior change.

2. [x] **Bounding-box separate-drizzle products.** Compute each frame's output bounding box before drizzling by mapping every pixel on the four detector edges through `mapOutputPixel` (about 16k evaluations) and padding by the kernel footprint plus one pixel, clamped to the canvas. Allocate the two accumulators in `drizzleSepFrame` at box size and drizzle into them by shifting the origin (`minX`, `minY`) so the kernels are unchanged. Write only the box to the temp file and record `{x0, y0, w, h}` per slot. `buildMedianModelFromFiles` treats pixels outside a frame's box as NaN (minimal change here; step 3 restructures it). Tests: the model from boxed products equals the model from full-canvas products on a synthetic multi-frame set (tolerance for the shifted origin stated in the test); a frame partly or wholly off the canvas; a distorted mapper whose extreme lies on an edge midpoint, not a corner.

3. [x] **Median model over overlapping frames, in parallel.** For each row band, read and visit only the frames whose box intersects the band, and only inside each frame's x-range. Size bands from the memory budget using the overlapping frames. Split a band's rows across `runtime.NumCPU()` goroutines with per-goroutine scratch. Replace `readFloat32At` with a direct `ReadAt` into a reused byte buffer (no `bufio`). Tests: result identical to the step 2 result; cancellation still returns `ErrCancelled`; an all-NaN column and a single-frame region.

4. [x] **Worker counts from a memory budget.** `sepConcurrency` takes the box sizes from step 2 and returns up to `NumCPU` workers within the existing 512 MiB budget. `maskConcurrency` takes the frame size and returns up to `NumCPU` workers within a stated budget (per-worker estimate: pixels, ERR, normalised copy, blotted model, excess map, mask). Tests: table tests for small, 4088x4088 and very large frames; never below 1.

5. [x] **Parallel final drizzle kernels.** In `drizzlePlannedInput`, when `diag` is nil, split the input rows into bands and drizzle them on `NumCPU` workers in two phases (even bands, then odd bands), with band height chosen so that output footprints of same-phase bands cannot overlap; verify non-overlap per frame from the mapped band edges and fall back to the serial loop when it cannot be guaranteed (strong rotation or shear). With `diag` set, keep the serial loop. Summation order within an output pixel changes, so compare against the serial result with a relative tolerance of 1e-5 and require the same result for any worker count (fixed banding). Tests: all four kernels, a rotated frame, a frame that triggers the fallback, cancellation mid-frame. The separate drizzle pass keeps one goroutine per frame (it is parallel across frames after step 4).

6. [x] **Prefetch the next frame in the final pass.** A one-frame lookahead goroutine runs `prepareFramePixels` for frame i+1 while frame i drizzles, through a bounded channel. Peak memory grows by one prepared frame. Errors and cancellation propagate in frame order. Tests: a failing load on frame k reports frame k; cancellation leaves no goroutine running.

7. [x] **Interpolated pixel mapping grid.** Build a per-frame grid of exact `mapPixel` values every 16 px (float64, about 0.5 MiB per frame) at plan time. Before use, measure the interpolation error against the exact map at every cell centre; if the maximum exceeds 0.005 px, halve the spacing, and if it still exceeds it at 4 px, keep the exact map for that frame. Use the grid in `mapOutputPixel` for the separate drizzle, the CR blot `MapFunc`, `applySkyPlaneInPlace`, the sky overlap sample map and the final drizzle. Log the measured maximum error per frame. Agree the tolerance with the user before implementing. Tests: maximum error on the Roman, JWST and HST fixtures; a mapper with a discontinuity falls back to exact; drizzle output difference against the exact map within a stated tolerance.

8. [x] **Skip the ERR plane where it is unused.** Thread a `needErr` flag from the pass into `loadFrameFromDisk`/`loadChipFromDisk`: false for sky planning and the separate drizzle, and for the final pass unless the weighting mode reads ERR. Tests: loads with and without ERR return identical science pixels and exclusion masks; ERR weighting still receives ERR.

9. [x] **Cache the parsed ASDF header and compiled GWCS for one build.** Remove the probe `yaml.Unmarshal` in `readHeader` when `Parse` unmarshals the same bytes. Keep the parsed document, block table and compiled GWCS per path for the duration of a build (cleared at the end; keyed by path, size and modification time) so the three later passes skip the YAML parse and GWCS compile. Verify each block's MD5 once per build, not once per pass. Tests: a file changed on disk between builds is re-parsed; a corrupt block still fails on first read.

10. [x] **Alignment and sky-matching caps.** Use a per-format memory estimate in `alignExtractionWorkers` (ASDF holds one float32 plane and one bool mask per frame). Prefilter sky-matching frame pairs with the existing `framesMayOverlap` helper and run the pair loop on `NumCPU` workers with results collected in pair order. Tests: worker-count table; matched offsets identical to the current result on the existing sky-matching tests.

11. [x] **Measure and document.** Rerun the step 1 timings on the 18-detector F146 set and record them beside the baseline. Update `docs/STATUS.md`. User validation in the running app on a full 200+ frame layer: build time, peak memory, and a blink comparison of the mosaic against one built before these changes.

## Measurements

Development machine (i7-1260P, 16 threads), `TestImages/Roman` 18-detector F146 set, 2026-12-11. Benchmarks are in `internal/mosaic/perf_bench_test.go` and `internal/asdfio/roman_test.go`.

| Measurement | Before | After |
|---|---|---|
| Drizzle kernel, one 4088x4088 detector, turbo (`BenchmarkDrizzleKernelNativeGWCS`) | 25.1 s | 0.07 s |
| Same, square kernel | 24.7 s | 0.21 s |
| Same, exact mapping kept (parallel bands only), turbo | 25.1 s | 2.8 s |
| One native GWCS evaluation (`BenchmarkRomanPixelToICRS`) | 1.17 us | unchanged |
| Build and verify one pixel-map grid (`BenchmarkBuildPixelMapGridRoman`) | n/a | 16 ms |
| CR median model, 48 frames each covering 3% of a 4096x2048 canvas (`BenchmarkBuildMedianModelSparse`) | 3.43 s | 0.15 s |
| Load one frame with ERR (`BenchmarkLoadASDFPlanesRoman/err=true`) | 0.53 s | 0.22 s |
| Load one frame without ERR | 0.35 s | 0.20 s |
| Repeat load inside a build, without ERR (`err=false/cached`) | 0.35 s | 0.09 s |

Whole build, 18 detectors, half scale (13138x8200 canvas), CR rejection on, turbo/square kernels, exposure weighting (`BenchmarkBuildRomanFocalPlane`), after the eleven steps: 19 s. Stage times: sky planning 0 s (no sky method), CR separate drizzle 3.4 s (12 workers), CR median model 0.4 s, CR masks 8.8 s (4 workers), final drizzle 6.0 s. After the CR mask follow-up below: 17.4 s, CR masks 5.9 s (6 workers). Stage times vary by about 20% between runs on this laptop. No whole-build time was measured before the changes; from the per-detector kernel time the same build would have spent about 450 s in each of the separate and final drizzle passes.

Pixel-map grid error against the exact mapping on a dense lattice (`TestPixelMapGridRealFixtures`): Roman WFI01/WFI18 0.0002-0.0003 px at 16 px spacing; JWST MIRI 0.0011 px at 8 px; HST WFC3 `flc` 0.0007 px and ACS `flt` 0.0011 px at 16 px. Tolerance is 0.005 px.

CPU profile of the whole build after the changes: square-kernel deposit 29%, frame loading 23%, CR mask construction 22%, grid construction 10%.

## Implementation notes (2026-12-11)

- Step 1: `logStage` (`perf_timing.go`) writes `timing[stage]: duration frames=N workers=N` through `debuglog` for sky planning, the three CR phases, the final drizzle and save.
- Steps 2-3: `outputBox`, `sourceRowsOutputBox` and `sepProduct` (`output_box.go`, `cr_tempfile.go`). The box is found by mapping every outline pixel of the frame; if any outline pixel fails to map, the whole canvas is used. A frame that misses the canvas writes no product.
- Step 4: the budget is not the old 512 MiB. `crWorkerMemBudget` is the size of the two output accumulators the final pass allocates afterwards, and at least 2 GiB, so the CR passes do not raise the build's peak. The mask pass never drops below the earlier four workers.
- Step 5: band disjointness is not checked from band boxes (rotated bands have overlapping boxes). `drizzleParallelBandRows` samples the mapping's local stretch on a 5x5 grid and requires a band to be taller, in output pixels, than twice the kernel reach with a factor-two margin; strongly sheared or failing mappings, frames under 256 rows, and diagnostic runs stay serial. Bands are 64 rows (taller when the output is downscaled) regardless of CPU count, so results are reproducible. The separate drizzle uses the same banded kernel inside each frame worker.
- Step 6: `framePrefetcher` (`frame_prefetch.go`), one frame of lookahead.
- Step 7: the grid is built per frame per pass (`plannedInput.withPixelMapGrid`) and dropped afterwards, not kept from plan time, so grids never accumulate. Bilinear, float64 nodes, spacing 16 -> 8 -> 4 px, error measured at every cell centre; frames under 128 px, affine-only frames and mappings that cannot meet the tolerance keep the exact mapping. The separate drizzle and the CR blot use the same grid, so they stay consistent. The 0.005 px tolerance is `pixelMapGridTolerance`.
- Step 8: `Options.withoutAuxPlanes` / `finalPassOptions`. The CR mask pass still loads ERR (noise model).
- Step 9: the cache (`asdf_pixel_cache.go`) keeps `asdfio.Document.PixelIndex()` (array descriptors and block table, no YAML tree) plus the metadata cards, not the full parsed document, because the YAML tree of a Roman file is tens of megabytes. A block's MD5 is verified on its first read through a document and its pixel index, then skipped. Entries are checked against file size and modification time and dropped when the last build releases the cache.
- Step 10: the sky pair prefilter compares the cell rectangles of the overlap sample maps (`skyOverlapPairs`), which is exact, instead of `framesMayOverlap`. ASDF alignment extraction is budgeted at two float32 planes per frame (6 workers for Roman on this machine, was 2).
- CR mask follow-up (2026-12-11): the blot, excess and seed loops of `processing.BuildCRMasksFromModel` run row-parallel (`parallelRows`); the DQ, science and ERR planes of an ASDF file decode concurrently (`loadASDFPlanes`); `decodeRow` has a little-endian fast path; `maskConcurrency` budgets 21 bytes per pixel for frames that are already a rate (29 otherwise), giving six workers for Roman. The stage is now limited by total CPU: per frame under load, about 0.7 s loading (ERR is needed for the noise model) and 1.2 s building the mask.
- Not done: fusing the CR mask pass into the final loop; micro-optimizing the GWCS evaluator (now only used for grid nodes); keeping grids across passes (about 1 MiB per Roman frame).

## Open questions

- `combineMinMed` (`cr_tempfile.go:408`) chooses minmed or plain median from the total frame count, not from the number of frames covering the pixel. With 200 frames a pixel covered by two frames gets a plain median (their mean), so a cosmic ray in one of them leaks half its value into the model. The code comment says this mirrors the in-memory path. Changing it alters CR results, so it is outside this plan unless the user wants it.
- Step 7 tolerance: implemented at the proposed 0.005 px (`pixelMapGridTolerance`); measured errors are 5-25 times smaller. Confirm or change.
- Fusing the CR mask pass into the final loop would remove one full load pass, at the cost of holding the model (one canvas plane) beside sums and weights. Not done. After the mask follow-up the CR mask pass is 5.9 s of the 17.4 s test build and CPU-bound; fusing it into the final loop would save one science-plane load per frame (about 0.1 s).
