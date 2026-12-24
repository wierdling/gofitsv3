# Science tab plan

Goal: a fifth tab, **Science**, that measures calibrated quantities from a
linear drizzle result. Version 1 delivers aperture photometry of point sources
with errors, AB/ST magnitudes, sky coordinates and a catalog export. Mosaic,
Compose and Edit keep producing pictures; nothing stretched, cleaned or
star-treated may reach a measurement.

Status: written 2026-12-24, no step implemented. All decisions below were
confirmed by the user on 2026-12-24.

## How to use this plan (read first)

- One step per request, with `/stage`. Stop after the step. Never start the
  next one unprompted.
- Each step lists files, the exact behaviour, and tests. Do not add features
  that the step does not list.
- Line numbers below were correct on 2026-12-24 and will drift. Always
  `Grep -n` for the symbol first. Never read `internal/mosaic/drizzle.go`
  whole; read ranges of 200 lines or fewer.
- Exclude `.claude/worktrees/` from every search; it holds stale repo copies.
- Steps tagged **[hard]** change the drizzle kernels or unit handling. Run
  them on the strongest available model and run `python -I scripts/check.py
  --all` afterwards. All other steps are **[routine]**.
- New pure code goes in a new package `internal/science`. It must not import
  `fyne` or `internal/ui`. UI code goes in `internal/ui/science_*.go`.
- Follow `docs/unit-test-standards.md`. Every step ends with `/check`.
- Update `docs/feature-list.md` only in the steps that say so (the tab is
  hidden behind a feature flag until step 19).
- Update the "Science tab" entry in `docs/STATUS.md` when a step is finished.

## Decisions

1. **Input contract.** The Science tab opens a FITS file from disk: a
   GoFitsV3 drizzle result (science image in the primary HDU), or an external
   drizzled product with a `SCI` extension (HST `_drz`/`_drc`, JWST `_i2d`).
   Optional planes are found by `EXTNAME`: `ERR` (1-sigma, same unit as the
   science plane) and `WHT`. External products are supported so results can be
   compared with the mission pipelines.
2. **Feature flag.** `features.ScienceTab` (`"science"`), default off until
   step 19. With the flag off the tab is not created.
3. **Catalog formats.** ECSV (text, YAML header, read directly by astropy
   with units), plain CSV, and FITS BINTABLE. The repo has no generic
   BINTABLE writer, so step 11a adds one to `internal/fitsio`.
4. **Pixel convention.** Inside `internal/science`, pixel coordinates are
   0-based with pixel centres on integers, row 0 = first FITS row (the
   `fitsio.ImageData` layout). Exported `x`, `y` columns are 1-based FITS
   coordinates.
5. **Sky coordinates.** A true gnomonic (TAN) projection from the output
   header's `CRPIX`/`CRVAL`/`CD` cards, written new in `internal/science`.
   The existing `pixelToWorldLinear` (`internal/processing/wcs_align.go`) is a
   flat approximation and must not be used for catalog coordinates.
6. **Units.** Calibrated magnitudes are produced only when the science unit is
   a rate (`ELECTRONS/S`, `COUNTS/S`, `DN/S` with `PHOTFLAM`) or a surface
   brightness (`MJy/sr`). Any other or unknown unit gives instrumental flux
   only, with a visible warning. The code never guesses a unit.
7. **Errors.** With an `ERR` plane, flux error is propagated from it. Without
   one, the error is sky-limited (from the annulus scatter) and every row is
   flagged. Mosaic gains an option to write the `ERR` plane (steps 16-17).
8. **Provenance instead of a single "safe" switch.** Mosaic records what it
   did in header cards (step 1). The Science tab turns those cards into
   specific warnings, because the effects differ: background equalisation
   breaks extended-source surface brightness but not local-annulus point-source
   photometry; saturated-core fill breaks only saturated stars.
9. **`EXPTIME` is left untouched.** The mosaic keeps the first
   input's `EXPTIME` because `loadExposureTime` and `NormalizationFor` read it
   when a mosaic is used as an input. The total exposure goes in a new card.
10. **No aperture correction tables in version 1.** The catalog records the
    aperture radius; the user may enter one aperture correction in magnitudes.
11. **Tab order:** Mosaic, Examine, Science, Compose, Edit.
12. **Error plane is opt-in.** Mosaic's "Write error plane (for Science)"
    option defaults to off and stays off after validation, so picture builds
    pay no extra memory.

## Known facts about the current code (surveyed 2026-12-24)

Drizzle output (`internal/mosaic`):
- `Build(inputs []Input, options Options) (*Result, error)` (drizzle.go ~895);
  `SaveResultFITS(path string, result *Result) error` (~2965);
  `buildOutputHeader(...)` (~3195); `normalizeAccumulatedImage(sums, weights)`
  (~3376).
- The science image is the **primary HDU**. `WHT` and other planes are written
  only when `Result.DiagnosticProducts` is set. No `ERR` or variance plane is
  written or computed.
- Output pixels are weighted averages (`sums/weights`). Uncovered pixels are
  NaN.
- `Result.Weights` is kept only when `Options.KeepWeights ||
  Options.DiagnosticProducts`. The UI never sets `KeepWeights`.
- `BUNIT`, `PHOTFLAM`, `PHOTPLAM`, `PHOTFNU`, `PIXAR_SR`, `EXPTIME`, `FILTER`
  are copied from the first science input and never corrected. `BUNIT` stays
  `ELECTRONS` even when weighting or exposure normalisation turned the pixels
  into a rate. `PIXAR_SR` stays at the input pixel area after rescaling.
- ASDF inputs: `asdfMosaicHeader` (input_loader.go ~345) whitelists cards;
  `PHOTMJSR` is dropped and `PIXAR_SR` is not carried. Roman DN/s is converted
  to MJy/sr at load by `asdfFluxScale` (~427) and `BUNIT` set to `'MJy/sr'`.
- Written explicitly today: `OBJECT`, `IMAGETYP='DRIZZLE'`, `NCOMBINE`,
  `DRIZSCAL`, `ORIGOFFX/Y`, `MANUOFFX/Y`. Output `CTYPE` is TAN; SIP is
  removed.
- Input error planes: `Input.ERRPixels` (loaded by `loadERRPixels`,
  input_loader.go ~713, and ASDF `asdf:err`); `Input.WeightPixels` (`WHT`,
  `loadWHTPixels` ~731). The final pass loads them only when
  `WeightingMode == WeightERR` (`Options.finalPassOptions`, drizzle.go ~523).
- Multi-chip HST exposures are combined into `working/*_comb.fits` = SCI +
  `WHT`, where `WHT` is rate-space inverse variance. Such an input has
  `WeightPixels` and no `ERRPixels`.
- Per-frame value and weight: `pixelModel`, `newPixelModel(in *Input,
  weightingMode WeightingMode)`, `.weight(idx)`, `.value(v)` (drizzle.go
  ~3589-3658). Per-frame preparation that scales SCI, ERR and WHT together:
  `prepareFramePixels(p plannedInput, opts Options, skyOffset float64, plane
  skyPlane) (sci, errPix, whtPix []float32, err error)` (frame_loader.go ~311).
- Kernel dispatch: `drizzlePlannedInput(...)` (drizzle.go ~3390); seven
  kernels with deposit functions at ~3879-4081.
- Options: `type Options struct` (drizzle.go ~422). Relevant fields:
  `Skysub.EqualizeDisconnectedBackgrounds`, `FillSaturatedCores`,
  `Skysub.Enabled`, `Skysub.Method`, `WeightingMode`
  (`WeightUniform|WeightExposure|WeightERR`), `SurfaceBrightnessNorm`,
  `Skysub.MIRIArtifactMask`, `Skysub.RowDestripe`, `Skysub.AmpPedestal`,
  `Skysub.NIRCamWisp`, `PixFrac`, `FinalKernel`, `CRMethod`, `Scale`,
  `FinalScale`, `KeepWeights`, `DiagnosticProducts`. Exposure normalisation is
  per input: `Input.NormalizeExposure`, `Input.ExposureScale`.
- Persisted settings: `models.DrizzleSettings` (models.go ~302),
  `models.SkysubSettings` (~355); conversion `drizzleOptionsFromSettings`
  (`internal/ui/mosaic_build.go` ~19).
- Unit classifiers (unexported, `exposure_norm.go`): `bunitIsRate`,
  `bunitIsCalibratedFlux`, `bunitIsTotalCounts`.
- Memory estimate to keep in step: `EstimateBuildMemory` (memory.go ~75).

Reusable pieces:
- Detection (`internal/processing/star_extracting.go`): `type Star struct {
  X, Y, Flux, Peak float64; Area int }` (0-based; `Flux` is a thresholded blob
  sum, **not** aperture flux); `ExtractStarsWithOptions(pixels, width, height,
  thresholdSigma, minArea, opts StarExtractOptions) []Star`;
  `StarExtractOptions{UndersampledPSF bool}` (needed for Roman);
  `CentroidNear(pixels, width, height, x, y, searchRadius) (float64, float64,
  bool)`; `EstimateBackground(pixels) (median, sigma float64)`.
- FITS (`internal/fitsio`): `LoadSelectedHDU(path, name, extver string)
  (Header, HDU, error)` (empty name = primary); `LoadFileMetadata(path)`;
  `HeaderString(header, keys...)`; `HeaderFloat(header, key) (float64, bool)`
  (does not parse Fortran `D` exponents); `FilterString(header)`;
  `WriteFloat32ImageWithExtensions(path, header, data, exts ...ImageExtension)`
  (atomic); `WriteFileAtomic(path, write func(io.Writer) error)`. String card
  values must be stored quoted (`"'MJy/sr'"`), or `/` starts a comment.
- UI (`internal/ui`): tabs built in `Run()` (`app.go` ~77-85); constructor to
  copy: `newExamineWorkspace(app, win) fyne.CanvasObject`
  (`workspace_examine.go` ~93); viewer `newViewport()` (`viewport.go` ~201),
  `vp.imagePointAtPosition`, `mapViewportPositionToImage`
  (`viewer_math.go`); cross-tab globals such as `globalSendToExamine`;
  cancellable jobs `startUIJob(&gens, title, message, win)` with `job.ctx`,
  `job.setMessage`, `job.finish(apply, dropped)` (`progress_dialog.go` ~126;
  example `compose_align_ui.go` ~166-196); CSV save-dialog precedent
  `writeAlignmentResidualCSV` (`alignment_results.go` ~201-233); feature flags
  in `internal/features/features.go`.
- CLI template: `cmd/starmap/main.go`.

Does not exist and is built by this plan: aperture photometry, flux errors,
zeropoint maths, exported pixel-to-sky, true TAN projection, exported robust
statistics, configurable sky annulus, output variance, generic BINTABLE
writer.

## Formulas

Aperture sum, with `f_i` the fraction of pixel `i` inside the circle:

    N_ap   = sum f_i
    S      = sum f_i * p_i
    sky    = sigma-clipped median of valid annulus pixels (3 rounds, 3 sigma)
    s_sky  = 1.4826 * MAD of the clipped annulus pixels
    F      = S - N_ap * sky

Flux error:

    with ERR plane:   var_F = sum f_i * err_i^2 + N_ap^2 * s_sky^2 / N_sky
    without:          var_F = N_ap * s_sky^2    + N_ap^2 * s_sky^2 / N_sky
    F_err = sqrt(var_F) * R        (R = correlated-noise factor, see step 16;
                                    1 when unknown)

Magnitudes (`F > 0` only; otherwise NaN and `mag_err` NaN):

    mag_err = 1.0857 * F_err / F

    rate units (HST), F in e-/s, K = flux scale card GFFLXSCL (default 1):
      f_lambda = F * K * PHOTFLAM
      STMAG = -2.5*log10(f_lambda) - 21.10
      ABMAG = -2.5*log10(F*K) - 2.5*log10(PHOTFLAM) - 5*log10(PHOTPLAM) - 2.408

    surface brightness (JWST, Roman), F in MJy/sr summed over pixels:
      omega  = |CD1_1*CD2_2 - CD1_2*CD2_1| * (pi/180)^2      [sr per pixel]
      F_Jy   = F * 1e6 * omega
      ABMAG  = -2.5*log10(F_Jy) + 8.90

`omega` always comes from the output header's CD matrix, never from
`PIXAR_SR` (it is stale after rescaling).

TAN projection, `(x, y)` 0-based, angles in radians, `a0 = CRVAL1`,
`d0 = CRVAL2`:

    u = x + 1 - CRPIX1;  v = y + 1 - CRPIX2
    xi  = rad(CD1_1*u + CD1_2*v);  eta = rad(CD2_1*u + CD2_2*v)
    ra  = a0 + atan2(xi, cos(d0) - eta*sin(d0))
    dec = atan2(sin(d0) + eta*cos(d0), sqrt(xi^2 + (cos(d0) - eta*sin(d0))^2))

Wrap `ra` to [0, 360) degrees. If the header has `CDELT`/`PC` or
`CDELT`/`CROTA2` instead of `CD`, build the CD matrix from them.

Source flags (bit values, column `flags`):

    1   aperture or annulus crosses the image edge
    2   NaN or non-finite pixel inside the aperture
    4   fewer than 20 valid sky pixels (sky and error unreliable)
    8   no ERR plane: error is sky-limited
    16  centroid did not converge, or moved more than the aperture radius
    32  another detected source lies inside the sky annulus outer radius

## Steps

### Part A: header truth in Mosaic

- [ ] 1. **[routine] Provenance cards.** In `buildOutputHeader` (or a new
  helper it calls; pass `Options` and the included inputs in), write these
  cards on every drizzle result. Do not change any existing card.

  | Card | Value |
  |---|---|
  | `GFPROV` | `1` (provenance schema version) |
  | `GFWTMODE` | `'UNIFORM'`, `'EXPTIME'` or `'ERR'` |
  | `GFKERNEL` | final kernel name |
  | `GFPIXFRC` | `Options.PixFrac` |
  | `GFCRREJ` | CR method name, or `'NONE'` |
  | `GFSKYSUB` | sky method name, or `'NONE'` when `Skysub.Enabled` is false |
  | `GFEQBKG` | `T`/`F`: `Skysub.EqualizeDisconnectedBackgrounds` |
  | `GFSATFIL` | `T`/`F`: `FillSaturatedCores` applied to any included input |
  | `GFSBNORM` | `T`/`F`: `SurfaceBrightnessNorm` |
  | `GFEXPNRM` | `'NONE'`, `'ALL'` or `'MIXED'`: `Input.NormalizeExposure` over included inputs |
  | `GFDETCOR` | `T`/`F`: any of row destripe, amp pedestal, NIRCam wisp, MIRI artifact mask enabled |
  | `GFTEXPT` | sum of exposure times of included inputs, seconds |

  Tests (`internal/mosaic`): a build with defaults carries all twelve cards
  with expected values; a build with equalisation and saturated-core fill on
  has `GFEQBKG=T`, `GFSATFIL=T`; mixed normalisation gives `'MIXED'`; the
  header still round-trips through `SaveResultFITS` and `fitsio.LoadFile`.

- [ ] 2. **[hard] Correct `BUNIT` and record the flux scale.** Read
  `pixelModel.value`, `newPixelModel`, `prepareFramePixels`,
  `NormalizationFor` and the `bunitIs*` classifiers to establish, for each
  included input, the unit of the value actually deposited (total counts,
  rate, or calibrated surface brightness). Then:
  - If every included input deposits a rate, write `BUNIT` as the rate form of
    the input unit (`'ELECTRONS/S'`, `'COUNTS/S'`, `'DN/S'`). If every input
    deposits surface brightness, keep `'MJy/sr'`. If every input deposits
    total counts, keep the input unit. If the inputs disagree, write
    `BUNIT = 'UNKNOWN'`.
  - Write `GFUNITOK = T` unless the unit is `'UNKNOWN'`; then `F`.
  - Write `GFFLXSCL` (float): the factor that converts a sum of output pixel
    values over an aperture into the same sum on the native input grid. It is
    `1.0` for surface-brightness units. For per-pixel units **derive it with
    the test below, do not assume a formula**: it depends on `Scale`,
    `FinalScale` and `SurfaceBrightnessNorm`.
  - Remove `PIXAR_SR` from the output header (it is wrong after rescaling) and
    write `GFPIXSR` = output pixel solid angle from the output CD matrix.

  Before changing `BUNIT`, grep every reader of `BUNIT` on a mosaic or
  reference input (`loadBUnit`, `NormalizationFor`, `bunitIsAlreadyRate`,
  Compose and Examine loaders) and confirm a rate mosaic re-used as an input
  is not divided by `EXPTIME` a second time. Report what you found.

  Tests: a synthetic Gaussian star of known total flux in two dithered frames,
  drizzled at output scale 1 and at one other scale, with per-pixel units:
  `sum(aperture) * GFFLXSCL` recovers the input flux within 1% in both cases.
  The same star in `MJy/sr` frames: `sum * omega_out` equals
  `input_sum * omega_in` within 1% and `GFFLXSCL == 1`. Unit cases: counts
  with exposure weighting, counts with uniform weighting, counts with
  normalisation on, mixed inputs.

### Part B: pure science package

- [ ] 3. **[routine] Package and robust statistics.** Create
  `internal/science/stats.go`:
  `Median(v []float64) float64` (does not modify `v`),
  `MAD(v []float64, center float64) float64`,
  `SigmaClip(v []float64, lowSigma, highSigma float64, iters int) (median,
  sigma float64, n int)` using median and `1.4826*MAD`. Non-finite values are
  ignored; empty input returns NaN, NaN, 0. Add `doc.go` with the package
  rule: linear data only, no `fyne`, no `internal/ui`.
  Tests: known arrays, outlier rejection, all-NaN, single value, input not
  mutated.

- [ ] 4. **[routine] TAN WCS.** `internal/science/wcs.go`:
  `type TanWCS struct{ CRPIX1, CRPIX2, CRVAL1, CRVAL2 float64; CD [2][2]float64 }`,
  `ParseTanWCS(h fitsio.Header) (TanWCS, error)` (accepts CD, or CDELT+PC, or
  CDELT+CROTA2; error when `CTYPE` is present and is not `RA---TAN`/`DEC--TAN`,
  or when cards are missing), `(w TanWCS) PixelToSky(x, y float64) (raDeg,
  decDeg float64)`, `(w TanWCS) SkyToPixel(raDeg, decDeg float64) (x, y
  float64, ok bool)`, `(w TanWCS) PixelAreaSr() float64`,
  `(w TanWCS) PixelScaleArcsec() float64` (sqrt of `|det CD|`, in arcsec).
  Use the formulas above.
  Tests: reference pixel maps to `CRVAL`; round trip pixel-sky-pixel within
  1e-6 px at 5000 px from `CRPIX`; a hand-computed point at Dec +60 with a
  rotated CD matrix; RA wrap near 0/360; pole-safe `ok=false` on the far
  hemisphere; pixel area of a 0.05 arcsec pixel.

- [ ] 5. **[routine] Science image loader.** `internal/science/image.go`:

      type Image struct {
          Path          string
          Width, Height int
          Pixels        []float32   // science plane, linear
          Err           []float32   // nil when absent; 1-sigma
          Wht           []float32   // nil when absent
          Header        fitsio.Header // merged primary + science HDU cards
          WCS           *TanWCS     // nil when the header has none
      }
      func Load(path string) (*Image, error)

  Rules: use `fitsio.LoadFileMetadata` to list HDUs. Science plane = primary
  HDU if it has pixels, else the first `SCI` extension. `ERR` and `WHT` are
  taken only when their dimensions equal the science plane. Load each plane
  with `fitsio.LoadSelectedHDU`. For a multi-extension file, science-HDU
  cards override primary cards in `Header`. Refuse (clear error) a file whose
  `IMAGETYP`/name shows it is a star-map mask, and any file with more than
  one `SCI` extension ("not a drizzled product").
  Tests: write small FITS files with `fitsio.WriteFloat32ImageWithExtensions`
  for the three layouts (primary only; primary + `ERR`; empty primary + `SCI`
  + `ERR` + `WHT`), a mismatched-size `ERR` (ignored), two `SCI` (error).

- [ ] 6. **[routine] Provenance reader.** `internal/science/provenance.go`:
  `type Provenance struct` with one field per card of step 1 and step 2 plus
  `Known bool` (false when `GFPROV` is absent), and
  `ReadProvenance(h fitsio.Header) Provenance`,
  `(p Provenance) Warnings() []string`. Warning texts (exact wording may be
  tuned, meaning may not):
  - not `Known`: "Not a GoFitsV3 drizzle with provenance; processing history
    is unknown."
  - `GFEQBKG`: "Background offsets were equalised between disconnected
    regions: extended-source surface brightness is not valid. Point-source
    photometry with a local sky annulus is unaffected."
  - `GFSATFIL`: "Saturated star cores were filled: photometry of saturated
    stars is not valid."
  - `GFUNITOK=F`: "Inputs had mixed units: only instrumental fluxes are
    available."
  - `GFEXPNRM='MIXED'`: "Exposure normalisation was applied to some inputs
    only."
  - `GFWTMODE='UNIFORM'` with unequal exposures cannot be detected from the
    header; no warning.
  Tests: table-driven, one row per warning, plus a clean header giving none.

- [ ] 7. **[routine] Aperture geometry.** `internal/science/aperture.go`:
  `circleWeights(cx, cy, r float64, width, height int, visit func(idx int, f
  float64))`. A pixel whose centre is more than `r + 0.7072` from the centre
  gets 0; less than `r - 0.7072` gets 1; otherwise the fraction is found by
  8x8 sub-sampling. Pixels outside the image are skipped and the function
  returns whether any were skipped.
  Tests: summed weights equal `pi*r^2` within 0.5% for r = 2, 3.5, 10 at
  integer and half-pixel centres; symmetry under 90-degree rotation; edge
  clipping reported.

- [ ] 8. **[routine] Aperture measurement.** Same file:

      type ApertureParams struct {
          Radius, SkyInner, SkyOuter float64 // pixels
          Recenter       bool
          RecenterRadius int                 // pixels, default 3
      }
      type Measurement struct {
          X, Y        float64 // 0-based, after recentring
          NAp         float64
          Sum         float64
          Sky, SkySigma float64
          NSky        int
          Flux, FluxErr float64
          Flags       uint32
      }
      func Measure(img *Image, x, y float64, p ApertureParams) Measurement
      func (p ApertureParams) Validate() error

  Behaviour: optional recentring with `processing.CentroidNear`; sky from the
  annulus by `SigmaClip(…, 3, 3, 3)` over finite pixels; flux and error by the
  formulas above (use `img.Err` when present, else the sky-limited form and
  flag 8); set flags 1, 2, 4, 16. NaN pixels inside the aperture are skipped
  (not counted in `NAp`) and flag 2 is set. `Validate` requires
  `0 < Radius < SkyInner < SkyOuter`.
  Tests: synthetic Gaussian star of known flux on a flat sky with Gaussian
  noise (fixed seed): recovered flux within 3 x `FluxErr` and `FluxErr`
  within 15% of the analytic value, with and without `Err`; sloped sky
  removed by the median; NaN in aperture; star at the edge; recentring from a
  2 px offset; invalid params.

- [ ] 9. **[routine] Calibration.** `internal/science/calib.go`:

      type UnitKind int // UnitUnknown, UnitRate, UnitSurfaceBrightness, UnitCounts
      type Calibration struct {
          Kind       UnitKind
          BUnit      string
          PhotFlam, PhotPlam float64 // 0 when absent
          PixelAreaSr float64        // from WCS; 0 when no WCS
          FluxScale  float64         // GFFLXSCL, default 1
          ApCorrMag  float64         // user value, subtracted from magnitudes
          Reason     string          // why magnitudes are unavailable, or ""
      }
      func CalibrationFor(img *Image) Calibration
      func (c Calibration) Mags(flux, fluxErr float64) (ab, st, magErr, fluxJy float64)

  `Kind` from `BUNIT` (case-insensitive, quotes and spaces trimmed):
  contains `MJY/SR` → surface brightness; ends with `/S` → rate;
  `ELECTRONS`, `COUNTS`, `DN` → counts; else unknown. Rate needs `PHOTFLAM`
  and `PHOTPLAM` for AB, `PHOTFLAM` alone for ST. Surface brightness needs a
  WCS. `GFUNITOK=F` forces unknown. Values that cannot be computed are NaN and
  `Reason` says why. Parse `PHOTFLAM` yourself if it uses a Fortran `D`
  exponent (`fitsio.HeaderFloat` does not).
  Tests: hand-computed AB and ST for one HST case (`PHOTFLAM`, `PHOTPLAM`
  chosen in the test) and AB for one `MJy/sr` case with a 0.03 arcsec pixel;
  non-positive flux gives NaN; each unavailable case gives a `Reason`.

- [ ] 10. **[routine] Source detection and catalog.**
  `internal/science/catalog.go`:

      type DetectParams struct {
          ThresholdSigma float64 // default 5
          MinArea        int     // default 5
          MaxSources     int     // 0 = no limit
          Undersampled   bool
      }
      type Source struct {
          ID int
          Measurement
          RA, Dec float64 // degrees; NaN without WCS
          ABMag, STMag, MagErr, FluxJy float64
          Peak float64
      }
      type Catalog struct {
          Sources []Source
          Aperture ApertureParams
          Calib   Calibration
          Prov    Provenance
          ImagePath, Filter string
      }
      func Detect(ctx context.Context, img *Image, d DetectParams) ([]processing.Star, error)
      func BuildCatalog(ctx context.Context, img *Image, positions [][2]float64,
          ap ApertureParams, progress func(done, total int)) (*Catalog, error)

  `Detect` copies the pixels with NaN replaced by the global median from
  `processing.EstimateBackground` before calling
  `processing.ExtractStarsWithOptions` (the detector is not NaN-safe), and
  does not modify `img`. `BuildCatalog` measures every position in parallel
  (`internal/parallel`), checks `ctx` between sources, sets flag 32 from
  neighbour distances, fills sky coordinates and magnitudes, sorts by `Flux`
  descending and numbers IDs from 1. Results must not depend on worker count.
  Tests: a synthetic field of 20 stars with known positions and fluxes
  recovers all 20 within 0.1 px and 3 sigma; cancellation returns
  `ctx.Err()`; a close pair sets flag 32; identical output for 1 and 8
  workers.

- [ ] 11. **[routine] Catalog export.** `internal/science/export.go`:
  `WriteECSV(w io.Writer, c *Catalog) error` and `WriteCSV(w io.Writer, c
  *Catalog) error`. Columns in this order: `id, x, y, ra, dec, flux,
  flux_err, sky, sky_sigma, n_sky, n_ap, ab_mag, st_mag, mag_err, flux_jy,
  peak, flags`. `x`, `y` are 1-based. ECSV header: `# %ECSV 1.0`, a `datatype`
  list with `unit` for `ra`/`dec` (`deg`), `flux_jy` (`Jy`), magnitudes
  (`mag`), `flux` (the image `BUNIT`), and a `meta` block with image path,
  filter, aperture radii, aperture correction, calibration kind and reason,
  the provenance warnings, and the flag bit meanings. NaN is written as
  `nan`. Fixed formatting (`%.4f` positions, `%.8f` degrees, `%.6g` fluxes,
  `%.4f` magnitudes) so output is byte-stable.
  Tests: golden-file comparison for a three-source catalog in both formats;
  NaN handling; the ECSV header parses as YAML if a YAML parser is already a
  dependency (do not add one for the test).

- [ ] 11a. **[routine] FITS BINTABLE catalog.** Two parts.

  Generic writer, new file `internal/fitsio/bintable.go`:

      type TableColumn struct {
          Name, Unit string
          Float64 []float64 // TFORM 'D'; set exactly one of the two slices
          Int32   []int32   // TFORM 'J'
      }
      func EncodeBinTable(w io.Writer, extName string, extra Header, cols []TableColumn) error
      func WriteBinTableFile(path string, primary Header, extName string, extra Header, cols []TableColumn) error

  `EncodeBinTable` writes one `XTENSION= 'BINTABLE'` HDU: `BITPIX=8`,
  `NAXIS=2`, `NAXIS1` = row bytes, `NAXIS2` = rows, `PCOUNT=0`, `GCOUNT=1`,
  `TFIELDS`, then `TTYPEn`/`TFORMn`/`TUNITn` (omit `TUNITn` when `Unit` is
  empty), `EXTNAME`, then the `extra` cards in sorted key order. Rows are
  big-endian, column values interleaved per row; NaN is written as IEEE NaN.
  Header blocks are padded with **spaces** and data blocks with zero bytes to
  2880 (the existing image writer pads headers with NUL; do not copy that;
  `writeStarHeader` in `internal/mosaic/star_map_fits.go` shows the correct
  form). Errors: no columns, unequal column lengths, a column with both or
  neither slice set, a column name or card value that does not fit one
  80-character card. `WriteBinTableFile` writes a data-less primary HDU
  (`SIMPLE=T`, `BITPIX=8`, `NAXIS=0`, `EXTEND=T`, plus `primary` cards) and
  the table, through `WriteFileAtomic`.

  Catalog export, `internal/science/export.go`:
  `WriteFITSTable(path string, c *Catalog) error`, extension `CATALOG`, the
  same columns and order as ECSV (`id`, `n_sky`, `flags` as `J`, the rest
  `D`), same units, `x`/`y` 1-based. Metadata as cards in `extra`: `IMAGE`
  (base file name only), `FILTER`, `APRAD`, `SKYIN`, `SKYOUT`, `APCORR`,
  `CALKIND`, `BUNIT`, and one `GFWARNn` card (n from 1) per provenance warning,
  truncated to fit one card.

  Tests: byte-level check of a two-column, three-row table (header cards,
  block sizes multiples of 2880, big-endian values); each error case; file
  reads back with `fitsio.LoadFile` (it exposes a BINTABLE's bytes one
  `float32` per byte: decode rows from that, as `LoadStarMapFITS` does) and
  the decoded values equal the catalog. No new dependencies.

### Part C: command-line tool

- [ ] 12. **[routine] `cmd/photom`.** Model on `cmd/starmap/main.go`.
  `go run ./cmd/photom -input mosaic.fits -output cat.ecsv [-radius 4]
  [-sky-in 8] [-sky-out 12] [-sigma 5] [-min-area 5] [-max 0] [-undersampled]
  [-apcorr 0] [-positions file.csv]`. The output format follows the
  `-output` extension: `.ecsv`, `.csv`, or `.fits` (BINTABLE); any other
  extension is an error. `-positions` reads `x,y` (1-based) and skips
  detection. Prints the provenance warnings, the
  calibration kind or its reason, the source count and the output path.
  Refuses to overwrite an existing output unless `-force`. No new
  dependencies.
  Tests: flag parsing and one end-to-end run on a synthetic FITS written by
  the test.
  This tool is the validation path: the user compares its catalog against
  photutils/astropy on the same file before the tab is enabled (step 19).

### Part D: the tab

- [ ] 13. **[routine] Feature flag and empty tab.** Add
  `features.ScienceTab Flag = "science"` (default false) following the
  `StarTools` pattern, including the `internal/ui` test `TestMain` override if
  tests need it. New `internal/ui/science_workspace.go` with
  `type scienceWorkspace struct` (fields: `app`, `win`, `img *science.Image`,
  `vp *viewport`, `catalog *science.Catalog`, aperture and detect params,
  `jobs jobGeneration`) and `internal/ui/workspace_science.go` with
  `newScienceWorkspace(app fyne.App, win fyne.Window) fyne.CanvasObject`
  (state and wiring only, as `workspace_compose.go` does). In `Run()`
  (`app.go`), create and insert the tab between Examine and Compose only when
  the flag is on. Layout: toolbar (**Open drizzle FITS...**), viewer on the
  left using `newViewport()`, right panel with a file summary (path, size,
  filter, `BUNIT`, pixel scale, planes present) and a warnings list from
  `Provenance.Warnings()` plus the calibration `Reason`. Loading runs through
  `startUIJob`; display uses the same linear-to-screen stretch path Examine
  uses for a single plane (find it in `workspace_examine.go`; reuse, do not
  copy the stretch maths). The stretch is for display only and never touches
  `img.Pixels`.
  Tests: flag off gives four tabs, flag on gives five in the decided order;
  the summary/warnings text builder is a pure function with table tests.

- [ ] 14. **[routine] Aperture settings and click-to-measure.** New
  `internal/ui/science_measure.go`. Right panel gains entries for aperture
  radius, sky inner, sky outer (pixels, with the equivalent arcsec shown when
  a WCS exists), a **Recentre** check and an aperture-correction entry (mag).
  Invalid combinations disable measuring and show `Validate()`'s message.
  Clicking the image (map the position with `vp.imagePointAtPosition`, same
  flip handling as Examine) calls `science.Measure` and shows one result
  block: position (1-based x, y; RA/Dec in degrees and sexagesimal), flux ±
  error, sky ± sigma, AB/ST magnitude ± error, flags spelled out. Draw the
  aperture and annulus circles as a viewport overlay (see how
  `setMeasurementOverlay` / `setDiagnosticOverlay` draw; add one small overlay
  method rather than changing those).
  Tests: the result-text formatter and the flags-to-text helper (pure);
  sexagesimal formatting including negative declination between 0 and -1
  degrees.

- [ ] 15. **[routine] Detect all, table, export.** New
  `internal/ui/science_catalog.go`. **Detect sources** (threshold sigma, min
  area, max sources, **Undersampled PSF** check, preset on for Roman by the
  same test Mosaic uses in `alignStarExtractOptions`) runs
  `science.Detect` + `science.BuildCatalog` in a `startUIJob` with progress
  and cancel. Results fill a virtualized `widget.Table` (ID, x, y, RA, Dec,
  flux, error, AB mag, error, flags); clicking a row centres the viewer on the
  source and shows its result block; source positions are drawn as overlay
  markers. **Export catalog...** offers ECSV, CSV or FITS table with the
  save-dialog pattern from `alignment_results.go`; ECSV and CSV write through
  `fitsio.WriteFileAtomic`, FITS through `science.WriteFITSTable`. Changing an aperture setting marks the catalog
  stale (label "settings changed, re-run") instead of silently re-measuring.
  Opening a new file clears the catalog.
  Tests: the table cell formatter; stale-state logic as a pure function.

### Part E: error plane from Mosaic

- [ ] 16. **[hard] Propagate variance through the final drizzle pass.** Add
  `Options.PropagateVariance bool` and `Result.Err []float32`. When set:
  - Load each frame's error source in the final pass even when
    `WeightingMode != WeightERR` (extend `Options.finalPassOptions`). Per
    frame, variance per pixel is `errPix^2` when `prepareFramePixels` returns
    an error plane, else `1/whtPix` when the frame has an inverse-variance
    `WHT` (the `working/*_comb.fits` case), else unavailable.
  - If any included frame has no variance source, do not produce `Result.Err`;
    set a `Result` field explaining which input, and write `GFERRPLN='NONE'`.
    Never write a partial error plane.
  - Allocate one extra canvas plane `varSums`. At every place a kernel
    deposits `c = w*a` into `weights` (and `c*v` into `sums`), also add
    `c*c*sigma2` to `varSums`. Find every deposit site: grep the functions
    called from `drizzlePlannedInput` (drizzle.go ~3390, deposits ~3879-4081)
    and list them in your report before editing. Keep the non-variance path
    free of extra work (nil check outside the inner loop, or a separate
    deposit function).
  - After normalisation: `Err[i] = sqrt(varSums[i]) / weights[i]`, NaN where
    `weights[i] == 0`.
  - Cosmic-ray-masked and DQ-rejected pixels contribute to neither plane.
  - Update `EstimateBuildMemory` for the extra plane and the retained error
    inputs.
  - Write `GFERRPLN='PROPAGATED'` and `GFNCORR` = correlated-noise factor `R`.
    With `p` = pixfrac and `s` = output pixel size in input pixels,
    `r = p/s`: `R = r / (1 - 1/(3r))` when `r >= 1`, else `R = 1 / (1 - r/3)`
    (Fruchter & Hook 2002 / Casertano et al. 2000). **Check this against the
    DrizzlePac handbook's correlated-noise section before coding and cite the
    section in a code comment.** It is exact only for the square kernel; for
    other kernels write the value and add `GFNCORRK='APPROX'`. Establish what
    `Scale`/`DRIZSCAL` means (output per input, or the inverse) from the code
    before computing `s`.

  Tests: two identical frames with constant `ERR = e`, uniform weights, scale
  1, square kernel, pixfrac 1: output `Err` is `e/sqrt(2)` within 1% away
  from edges. ERR weighting with unequal errors matches
  `1/sqrt(sum 1/e_k^2)`. A frame without ERR gives no plane and the reason.
  A Monte Carlo check: 200 noise realisations of a blank field, the standard
  deviation of an aperture sum agrees with `sqrt(sum Err^2) * R` within 15%
  at pixfrac 1 and at pixfrac 0.6 with a finer output scale. Existing drizzle
  tests still pass bit-identically with the option off.

- [ ] 17. **[routine] Save and expose the error plane.** `SaveResultFITS`
  writes `Result.Err` as an IMAGE extension `ERR` (independent of
  `DiagnosticProducts`), and writes `WHT` whenever `Result.Weights` is kept.
  `PropagateVariance` sets `KeepWeights`. Add
  `DrizzleSettings.PropagateVariance` (JSON field, default false), map it in
  `drizzleOptionsFromSettings`, and add a Mosaic drizzle-settings check
  **"Write error plane (for Science)"** with a tooltip stating the memory
  cost (one more canvas plane) and that it needs ERR or WHT in every input.
  Show the "no error plane, because ..." reason after a build.
  `science.Load` already picks up `ERR` (step 5); `CalibrationFor` /
  `Measure` now read `GFNCORR` as `R` (default 1 when absent; external
  products get 1 and a warning that errors ignore correlated noise).
  Old project files without the field load with it off.
  Tests: round trip of a result with `Err` through save and `science.Load`;
  settings JSON back-compat; `R` applied in `Measure`.
  Update `docs/feature-list.md` (Mosaic: error-plane output and provenance
  cards; corrected `BUNIT`).

### Part F: hand-off, validation, release

- [ ] 18. **[routine] Send to Science.** Mosaic gets a **Send to Science**
  button beside **Send to Examine** (visible only with the flag on). It
  passes the in-memory `Result` (pixels, `Err`, `Weights`, `OutputHeader`)
  through a `globalSendToScience` function set by `newScienceWorkspace`, and
  selects the tab. The Science tab copies nothing: it holds references, and a
  rebuild in Mosaic must not mutate them (check what Mosaic does to
  `state.result` buffers on rebuild; the Examine hand-off has the same
  constraint). `Image.Path` is `"(unsaved drizzle result)"`.
  Tests: `science.Image` built from a `mosaic.Result` equals the one loaded
  from the same result saved to disk.

- [ ] 19. **[routine, needs the user] Validate and enable.** The user runs
  `cmd/photom` and the tab on (a) one HST mosaic built here, (b) the matching
  MAST `_drc.fits`, (c) one JWST `_i2d.fits`, and compares fluxes and AB
  magnitudes with photutils using the same apertures. Record the comparison
  (median offset, scatter, sources compared) under "Validation" in this file.
  Only after the user accepts the numbers: flip the `ScienceTab` default to
  on; update `docs/feature-list.md` (new Science section; rewrite line 7 and
  the "does not claim ... source photometry" sentence near line 359 to say
  exactly what is and is not provided); move the `docs/STATUS.md` entry to
  finished.

## Open questions for the user

None. The five questions raised with the first draft were answered on
2026-12-24 and are recorded as decisions 2, 3, 9, 11 and 12.

## Known limits of version 1 (state them in the feature list)

- Circular apertures only; no PSF fitting, so crowded fields are unreliable
  (flag 32 marks neighbours, it does not correct them).
- No aperture-correction tables; one user-entered value.
- Saturation is not detected in a mosaic (no DQ in the science file).
- Sky coordinates are only as good as the mosaic WCS. Mosaic places frames
  with a flat-sky approximation, so absolute positions away from the
  reference pixel are not verified. A Gaia tie is a later plan.
- Errors ignore systematic terms (flat field, zeropoint, sky-model error).
- External products get `R = 1`: their errors ignore correlated noise.

## Later plans (not part of this plan; write a new `docs/*-plan.md` each)

Radial profile and curve of growth; 5-sigma depth map from `ERR`; Gaia
absolute astrometry; empirical-PSF photometry; narrowband continuum
subtraction and line-ratio maps; cross-filter matched catalogs and
colour-magnitude diagrams.

## Implementation notes

(Record deviations from the plan here, with the reason, as steps are done.)

## Validation

(Step 19 results go here.)
