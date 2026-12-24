# GoFitsV3 Feature Inventory

Examine supports read-only ASDF 1.0 / Standard 1.6 files in two layouts: the JWST ImageModel and the Roman WFI `wfi_image` model (Level-2 `_cal.asdf`). Embedded 2-D arrays may be uncompressed or lz4-compressed; float16 uncertainty planes are decoded. The `data`, uncertainty, and DQ planes are available for display with source metadata. Validated JWST MIRI/MIRIMAGE, NIRCam module-B (`NRCB1`-`NRCB4`, `NRCBLONG`), and Roman WFI (`WFI01`-`WFI18`) ASDF profiles can also be loaded as Mosaic/drizzle inputs: native GWCS is evaluated per detector pixel for placement and alignment, while the saved mosaic uses a FITS TAN output WCS. Unknown instruments, detectors, or incomplete GWCS models remain Examine-only until explicitly registered; other ASDF compression codecs and ASDF writing remain unsupported.

This document is a comparison-oriented inventory of features implemented in the GoFitsV3 desktop application as of August 28, 2026. It is organized by what a user is trying to accomplish, rather than by source package. The four primary workspaces are **Mosaic (drizzle)**, **Examine**, **Compose**, and **Edit**.

GoFitsV3 is aimed at producing visually compelling astronomy images from calibrated FITS data, especially Hubble and selected JWST imaging products. It is not presented as a replacement for a mission calibration pipeline or as a photometry/astrometry package. Where an exposed control is disabled, reserved, or subject to an important limitation, that is called out explicitly so this inventory can be used fairly when comparing GoFitsV3 with other programs.

## Experimental features (off by default)

Unfinished capabilities are hidden behind feature flags. A flag is off unless its compiled default in `internal/features/features.go` is changed, the preference `feature.<name>` is `on`, or the environment variable `GOFITS_FEATURES` lists it (comma-separated names, a leading `-` turns one off). Flags are read once at startup.

- `star-tools`: the Compose star tools described below — **Create Star Map**, **Pick Missed Stars**, **Gentler Star Stretch...**, **White Stars...**, **Gentler Star Stretch Preview...**, and the **Star treatment diagnostics** option. With the flag off these menu items and the option are not shown, and Gentler Star Stretch and White Stars settings saved in a Compose project are not applied to the composite, channel tiles, exports, or Send to Edit; the settings are kept and written back when the project is saved. The `starmap` and `starstretch` command-line tools are unaffected.

## Drizzle / Mosaic — align and combine calibrated exposures

### Input discovery and frame management

- Loads individual FITS files with `.fits`, `.fit`, or `.fts` extensions.
- Adds every supported FITS file from a selected directory.
- Scans a directory and builds a selectable filter batch using FITS metadata.
- Shows a metadata-only, numbered drizzle-footprint preview in the Add Filter Batch dialog so overlapping source files can be checkbox-selected before loading; invalid or missing WCS inputs remain listed with a warning and no outline.
- Exports the checked Add Filter Batch file names (one base name per line, dialog order) to a text file so large selections can be checked against an expected file list.
- Filters batch candidates by filter, proposal ID, exposure time, instrument, observation-date range, and product type.
- Recognizes Hubble `_flt` and `_flc` products and JWST and Roman WFI `_cal` products during batch discovery. Roman WFI files group by `optical_element` (for example `F146`) with instrument `WFI`, program, exposure time, and start date.
- Orders a loaded all-Roman-WFI input list by exposure, then detector (`WFI01`-`WFI18`), instead of the spatial grouping used for other instruments, which would pair each detector with its dither in the other exposures. Exposures run nearest first: the reference input's own exposure, then the others by how far their boresight pointing (`meta.pointing.ra_v1`/`dec_v1`) lies from the reference exposure's, which is how far `WFI01` moved and works when an exposure's files do not include `WFI01`. Files without boresight metadata fall back to comparing `WFI01` positions (the reference exposure's lowest detector when it has no `WFI01`); exposures missing that detector then go last by name. The reference input stays first.
- Files that cannot be read during batch discovery are logged with their error, and an empty result names the count and first error instead of failing silently.
- When files fail to load into Mosaic, the load summary dialog gives the failure count and names up to 10 files with their errors; the remaining files still load.
- Loads multi-extension FITS images and treats individual `SCI` extensions/chips as drizzle inputs.
- Allows input frames to be reordered, included/excluded, and locked against later offset changes.
- Opens the Input Frames window at 95% of the screen width (Windows; 960 units elsewhere) with full, untruncated file names; the grid scrolls horizontally when wider than the window.
- Displays input name, observation date, exposure time, load/processing status, offsets, rotation, and inclusion state.
- Supports per-frame manual X/Y offsets and rotation, with an Apply action and a footprint-flash preview.
- Can use a separate FITS image as a reference-only baseline; its pixels are not combined into the result.
- Can lock the output to the reference baseline's exact size, orientation, origin, and plate scale so separately drizzled filters share a compose-ready grid.
- Allows the reference baseline and all loaded inputs to be cleared independently.

### Star maps

Experimental: the desktop entries are shown only with the `star-tools` feature flag on (see Experimental features).

- Creates per-mosaic, dimensionless soft star-selection masks in the source directory's `working/` folder through **Create Star Map** in the Compose menu.
- Uses local background/contrast, analytic stellar-profile fitting and an empirical radial-profile consistency check when enough isolated seeds exist. Leaves the alignment detector unchanged.
- Supports native WFC3/UVIS SCI/DQ saturation seeds and independent original-exposure profile confirmations with validated geometry; saved mosaics also support an explicitly identified mosaic-only mode.
- Writes primary mask, integer `LABELS` / `FLAGS`, binary `STARS` catalog and `INPUTS` provenance table with mosaic WCS and science-pixel fingerprint. Masks are excluded from science loading.
- Provides source-stamp review with selection overlays, uncertainty reasons, per-observation counts, manual accept/exclude decisions and adjustable footprint radii. Saved maps can be reopened for the matching science pixels/grid.
- Provides a separate local browser labeling benchmark through `starmap benchmark`: point labels, protected nebular rectangles, development/validation regions, reveal auditing, revisioned JSON annotations, frozen FITS detector runs, and paired precision/recall/footprint-leakage reports. Scoring requires human-reviewed regions and does not establish the precision target without independent labels. See `docs/star-map-benchmark.md`.
- Benchmark point labels support drag-to-reposition and optional science-pixel centering previews with explicit apply/cancel. Centering uses no detector catalog, retains label metadata, and preserves revision/reveal auditing; nearby peaks and blends require human review.
- The benchmark loads local FITS mosaics through a path field or directory browser without restarting, restoring each image's saved workspace. It saves edits before switching, blocks switching during detector runs, and rejects stale browser writes. New regions can be drawn as rectangles on the overview, then named and assigned to development or validation before saving; overlap and size restrictions still apply.
- Runs detection and writing in cancellable background jobs and preserves earlier output on failed publication. Recreating a map replaces earlier review edits; use **Review saved map** to retain them.
- Current scope: one linear, distortion-corrected primary-image mosaic per run; no cross-filter catalog fusion, stellar-flux reconstruction, RGB whitening, automatic spike/bleed removal, or completeness guarantee. The outer 12 pixels are not searched. Scores are diagnostics, not calibrated probabilities; the 99% precision target has not been established.

### FITS, detector, WCS, and quality-data handling

- Reads primary and image-extension FITS headers and floating-point image arrays.
- Reads `SCI`, matching `DQ`, `ERR`, and applicable weight data on a per-chip basis.
- Uses WCS for initial placement, including CD/PC matrix geometry and SIP distortion where present.
- Reads HST detector-to-image distortion lookup tables (`D2IMARR`) when available.
- Applies detector-specific DQ masks before processing; HST bad pixels are repaired and unusable JWST and Roman pixels (`DO_NOT_USE`, `NON_SCIENCE`) are excluded.
- Detects alignment stars in Roman WFI frames with relaxed compact-peak cosmic-ray tests, because the Roman PSF is narrower than a 0.11"/px pixel in the blue filters (F062 and similar) and the pipeline already removes cosmic rays. Other instruments keep the default tests.
- Converts Roman WFI science and error planes from DN/s to MJy/sr at load with each detector's own `conversion_megajanskys` factor, so the 18 detectors share one physical scale before alignment and drizzle; Roman mosaics are written with `BUNIT = 'MJy/sr'`. Each factor's own calibration uncertainty (a few percent) is not removed.
- Uses detector metadata and WCS-derived plate scales for output-scale selection.
- Has explicit detector profiles for:
  - HST WFC3/IR and WFC3/UVIS.
  - HST ACS/WFC, ACS/HRC, and ACS/SBC.
  - HST WFPC2 PC/WF multi-chip data.
  - JWST MIRI imaging (`MIRI` / `MIRIMAGE`) and NIRCam module-B imaging (`NIRCAM` / `NRCB1`-`NRCB4`, `NRCBLONG`) when native GWCS is present.
  - JWST NIRCam short-wave detectors NRCA1–4 and NRCB1–4, and long-wave NRCALONG/NRCBLONG.
  - Roman WFI imaging (`WFI` / `WFI01`-`WFI18`, Level-2 `_cal.asdf`) with native GWCS, including the TweakReg `v2v3corr` correction. Distortion coefficients are read whether the file stores them in binary blocks or inline in the YAML tree (newer pipeline builds). Grism and prism data are not supported.
- Falls back to a conservative generic single-chip profile for unrecognized instruments; this is not the same as explicit instrument support.
- Streams chip data from disk where supported to bound memory use on large datasets.

### Exposure normalization and weighting

- Reviews exposures grouped by filter, including file/extension, `EXPTIME`, `BUNIT`, inclusion, normalization, and scale factor.
- Offers normalization modes:
  - **Off** — keep native units.
  - **Auto** — normalize total-count units when the metadata says normalization is appropriate.
  - **On** — normalize every usable exposure with a valid exposure time.
- Allows normalization and inclusion to be overridden per input.
- Supports drizzle weighting modes:
  - Uniform.
  - Exposure time.
  - `ERR` inverse variance.
- Can normalize mixed-native-scale chips by mapped pixel area to preserve surface brightness, notably for WFPC2 PC/WF data.
- Optionally fills fully saturated star cores of Roman WFI and JWST ASDF inputs (pixels flagged `SATURATED` and `DO_NOT_USE`) with the brightest valid pixel touching each core, so they drizzle as flat tops instead of empty holes. Off by default; the filled values are not photometric, alignment still ignores them, and FITS inputs are unaffected.
- Optionally saves diagnostic mosaic layers alongside the SCI image: accumulated `WHT`, per-pixel `NCONTRIB`, exposure provenance `CTX`, cosmic-ray `CRMASK`, `DQ`, fitted `SKYMODEL`, and `SEAM` planes. The option is off by default so legacy output remains unchanged.

### Automatic and manual registration

- Starts with WCS-projected placement and refines registration using detected star catalogs.
- Uses centroid refinement and robust/RANSAC-style correspondence rejection.
- Offers four alignment modes:
  - TweakReg-style rotation/scale/translation catalog alignment (default).
  - TweakReg-style general six-parameter affine catalog alignment.
  - Legacy rotation/scale/translation alignment.
  - Legacy general affine alignment.
- Configures star-match search radius in arcseconds.
- Configures how many leading images are treated as pre-aligned references; a target can align to whichever reference it overlaps.
- Aligns each Roman WFI exposure's detectors (`WFI01`-`WFI18`) as one unit in the TweakReg modes when every input is a Roman WFI detector (on by default; **Alignment Settings > Roman WFI**). The stars of all detectors are mapped through each detector's own GWCS into reference pixels and pooled, and one transform is fitted per exposure and applied to every detector; nothing is resampled and no merged file is written. The pooled fit drops stars within 3 px of a detector edge and is refined by a 3-sigma-clipped least-squares fit over every paired star. An exposure fit must be corroborated by at least 12 paired stars with an RMS of at most 1 reference pixel, or it is refused. Exposures that do not overlap the reference align through an overlapping aligned exposure; an exposure that cannot be fitted falls back to per-detector alignment. Each detector is then checked against independent stars (the reference baseline, or other exposures): a detector whose own stars disagree by more than 0.5 px (at least 5 matched stars) gets its own correction on top of the exposure's, when that fit passes the usual checks and lowers its residual. Grouped exposures are held fixed in the global bundle adjustment. The alignment results show the exposure, the detector check, and whether the detector was refined (also in the CSV).
- At the end of a Roman WFI alignment, lists every exposure that does not have all 18 detectors: missing (no file loaded), unreadable, or excluded detectors, on a **Coverage** tab of the results window. Incomplete exposures still align with the detectors they have.
- Frames that fail to match a reference directly align through an already-aligned overlapping frame. A direct fit that passes only on the retry with the full, unfiltered star catalog is held back: a fit through an overlapping aligned frame replaces it when one exists, because a handful of false matches in a sparse catalog can pass every check.
- Extracts alignment stars from Roman images (WFI `_cal` files and Roman drizzles, `TELESCOP = ROMAN`) without the compact-peak cosmic-ray tests, which reject undersampled stars: a 0.44"/px F062 drizzle used as an external reference gave 5192 stars instead of 723.
- Detectors aligned with their Roman exposure are judged in the results by the exposure's pooled fit (stars and RMS), since one detector's footprint may hold only a few reference stars.
- Streams catalogs/pixels in the TweakReg-style modes rather than retaining all full-resolution images.
- For multi-tile external reference baselines, matches each target against reference stars in its projected footprint; if cross-frame consensus over-filters a narrowband catalog, retries with the retained candidate catalog under the same transform-safety checks.
- Shows alignment results before applying them in one window with tabs: **Failed**, **Needs review** and **Succeeded** (with counts), plus **Coverage** for incomplete Roman exposures. Each frame is one line (matched stars, RMS, centre shift, rotation, route); clicking a line opens its diagnostics. The window opens on Failed when anything failed, else on Needs review when anything needs review. Succeeded is sorted worst RMS first.
- Marks a successful alignment as needing review, with the reasons, when the estimator warned (weak solution, clustered stars); fewer than 10 stars matched in the final check; catalog support under half the run's median; RMS above 1 px, or above 3x the run's median RMS (and 0.1 px); a centre shift or rotation more than 5 robust deviations from the run's typical correction; the fit went through another frame (chain) with fewer than 30 stars, or passed only on the raw-catalog retry; or a Roman detector was refined on its own or disagrees with its exposure by more than 0.5 px. Run-relative limits apply only when at least 5 frames were fitted. Needs-review rows start unchecked.
- **Review…** on the Needs review tab opens a window that steps through those frames. It blinks the frame, at its new alignment, against the image it was aligned to (the reference, the chain frame, or for pooled Roman fits the reference detector that overlaps it most), over their shared overlap, alongside nine full-resolution star close-ups that blink with it and the residual plot. **Accept** and **Reject** set the frame's Apply check and move to the next one. Frames load in the background and the next frame is prepared while the current one is shown.
- Provides an alignment diagnostics report for each result: detected/matched/accepted/rejected star counts, X/Y/radial RMS, median and maximum residual, RANSAC inlier percentage, transform decomposition and affine matrix, RScale-versus-affine comparison, residual samples, and warnings for weak, clustered, or overfit solutions.
- Allows successful alignment results to be selectively applied (Select all / Select none per tab; failed rows cannot be applied).
- Exports alignment results to CSV.
- Supports manual reference-star selection when automatic matching needs guidance.
- Saves and reloads selected-star sets.
- Saves per-input alignment transforms as sidecars and can merge later alignment updates into them.
- Saves, loads, and clears per-filter offset files; also updates master offset information. Saving/loading offsets currently requires the inputs to share one directory and one filter.
- Provides a two-point Measure mode that calculates X/Y displacement, can snap measurements to detected centroids, and can move selected input frames by the measured offset.
- The report exports both an aggregate alignment CSV and a per-match residual CSV; visual overlays and residual/vector plots consume the same final-transform residual samples.

### Sky and detector-background correction

- Optional AstroDrizzle-style sky subtraction/background matching.
- Sky methods:
  - Local minimum.
  - Global minimum.
  - Relative overlap matching.
  - Global minimum plus overlap matching.
  - Overlap matching plus a relative gradient plane.
- Sky statistics: median, mean, or mode.
- Configurable histogram width, optional lower/upper pixel cutoffs, clipping iterations, and lower/upper sigma limits.
- Can equalize mutually disconnected overlap groups to the darkest group for aesthetic seam reduction; this is explicitly non-photometric.
- Applies detector corrections before sky matching when enabled:
  - NIRCam per-amplifier pedestal removal.
  - NIRCam 1/f row-banding removal with mask sigma and trend-window controls.
  - Optional per-input or directory-based NIRCam row-stat exclusion masks.
  - NIRCam wisp subtraction from local detector/filter template FITS files, with automatic or fixed non-negative scaling.
  - Optional per-input or directory-based MIRI artifact masks.
- Does not download reference templates or perform MIRI shower/snowball correction; those ramp-level corrections are expected to be done upstream.

### Artifact-mask authoring

- Creates **MIRI artifact exclusion** masks and **NIRCam row-stat exclusion** masks inside the application.
- Authors a mask on an individual calibrated input; MIRI masks may alternatively be authored on the current mosaic.
- Provides brush, rectangle, and polygon drawing tools.
- Supports add/erase operations, adjustable brush radius, clear, undo, and redo.
- Can preview and accept/reject threshold-based mask regions and grow or shrink the mask morphology.
- Provides fit/preset/custom zoom and a live masked-pixel count.
- Can project a single-input MIRI mask to other loaded MIRI inputs using WCS.
- Projects a mosaic-authored MIRI mask back into every overlapping detector frame.
- Keeps NIRCam row-stat masks detector-local so their dimensions match the calibrated input.
- Reviews export targets with dimensions and masked-pixel counts, and previews detector-space masks.
- Writes per-input binary FITS masks using `<input-stem>_miri_mask.fits` or `<input-stem>_rowmask.fits` naming.
- Preserves existing mask files unless overwrite is explicitly enabled.
- Stores mask documents and project-relative mask-directory references in Mosaic projects and detects stale mask geometry.

### Drizzle, resampling, rejection, and output

- Builds a WCS-aware mosaic/output canvas from one or more included inputs.
- Limits the output canvas by installed physical memory: the two output buffers (8 bytes per pixel) may use 75% of it, so 8 GB allows about 800 megapixels and 12 GB about 1,200. When memory cannot be read (platforms other than Windows and Linux) the limit is 500 megapixels. A canvas over the limit is rejected with its size and the limit.
- Asks for confirmation, showing the canvas size and memory needed, before building a canvas above 2,000 megapixels that still fits in memory.
- Supports output scale as either a direct arcseconds-per-pixel value or an output/input scale multiplier.
- Provides plate-scale presets for recognized HST/JWST detectors and an automatic “match finest input” choice.
- Configures `pixfrac` from greater than zero through 1.0.
- Resampling kernels:
  - Square.
  - Point.
  - Turbo.
  - Gaussian.
  - Tophat.
  - Lanczos-2.
  - Lanczos-3.
- Exposes separate “Sep Kernel” and “Final Kernel” selectors.
- **Current limitation:** only the Sep Kernel governs the current drizzle implementation; Final Kernel is stored but reserved for a future two-pass final-combination stage.
- Offers no cosmic-ray rejection or AstroDrizzle-style multi-frame rejection.
- Multi-frame cosmic-ray rejection builds a clean model, blots it back to inputs, uses local noise/`ERR` information, flags and grows candidates, and excludes them from the final drizzle.
- Configures cosmic-ray seed SNR and derivative/sharpness scale.
- Cosmic-ray masks and frames are streamed/disk-backed to reduce peak memory use on large stacks.
- Can save aligned/debug chip FITS files to an optional debug-output directory.
- Can automatically save the full floating-point result as `<filter>_preview.fits` when Save Preview is enabled; this requires inputs from one directory and one filter.
- Shows a stretched mosaic preview, histogram, mean, standard deviation, and image dimensions.
- Starting a build clears the previous mosaic and its preview first to free memory, so a cancelled or failed build leaves the preview empty. Saving the drizzle FITS runs in the background with a progress dialog.
- Limits the Go heap to 80% of physical memory at startup (a `GOMEMLIMIT` environment variable overrides it).
- Preview stretches: Linear, Log, Asinh, Square Root, Histogram Equalization, and MTF.
- Preview level tools: manual background/peak/scaled peak/black/white, Auto Scaling, Auto MTF, and Magic presets (Balanced, Nebula, Galaxy).
- Preview zoom includes fit, fixed percentages from 6% through 400%, custom percentage, and step zoom.
- Saves the completed mosaic as a floating-point FITS image with output WCS metadata.
- Saves the completed mosaic as an 8-bit grayscale PNG (**Save PNG**) at full mosaic resolution, using the levels and stretch mode currently shown in the preview. The preview's input-footprint borders are not written. The PNG carries no WCS and is not a substitute for the drizzle FITS that Compose loads.
- Reference-only baselines contribute output WCS geometry only; exposure and provenance metadata come from the first combined science input.
- Sends the in-memory result directly to Examine.
- Opens a separate blinker over saved debug/aligned FITS outputs.

### Projects and batch drizzle

- Saves and loads Mosaic projects as JSON.
- Project state includes inputs and chip selections, inclusion/lock/normalization state, offsets and affine transforms, reference baseline, drizzle settings, alignment settings, sky/JWST settings, active filter, exposure-normalization mode, and artifact-mask documents.
- Uses project-relative paths for portable mask directories where possible.
- Runs multiple saved Mosaic projects sequentially in a Drizzle Queue.
- Allows per-job alignment to be enabled or disabled.
- Supports adding/removing/reordering jobs, cancelling the current job, or stopping after the current job.
- Shows per-job stage, progress, status, output path, errors, completion summary, and desktop notification.
- Generates per-filter Mosaic projects directly from a directory, using an existing project as the settings/reference template.
- Generated-project discovery can select all, `.flc`, `.flt`, or `.cal` products and selected filters.

## Examine — inspect FITS/ASDF image planes or a drizzle result

### Loading and navigation

- Loads `.fits`, `.fit`, `.fts`, and supported JWST and Roman WFI `.asdf` files. Examine and Compose show Roman ASDF pixels in their native DN/s; only Mosaic converts to MJy/sr.
- Lists every supported FITS image HDU and every supported ASDF image plane, with format-neutral stable selection identities.
- Reloads the current file from disk while preserving each plane's stretch settings and the selected plane when possible; decoding runs in the background.
- Receives a Mosaic result directly without an intermediate save/reload.
- Lists every supported image plane and allows switching among FITS extensions or ASDF arrays, including uncertainty and data-quality planes when present.
- Provides fit and percentage zoom, zoom-in/out, scrolling, and image-size-aware display.
- Can flip the displayed image vertically.

### Data inspection

- Displays the selected FITS headers or ASDF source metadata in a dedicated Headers tab.
- Shows the image histogram, mean, and standard deviation.
- Reports the cursor's pixel coordinates.
- Two-click ruler reports start/end coordinates, signed X/Y delta, and Euclidean distance in pixels.
- Clears the current measurement independently.

### Stretch and handoff

- Preview stretches: Linear, Log, Asinh, Square Root, Histogram Equalization, and MTF.
- Manual controls for background, peak, scaled peak, black point, white point, and MTF midtone.
- Optional clipped-pixel display.
- Auto Scaling modeled after FITS Liberator-style level estimation.
- Auto MTF starting-point calculation.
- Magic auto-level presets for Balanced, Nebula, and Galaxy targets, followed by Auto MTF.
- Sends the selected image, chip, and current stretch settings directly to Compose Channel 1, 2, or 3.

## Compose — stretch filters, register channels, and build color

### Channel and filter loading

- Loads one FITS image into each of three base channels labeled Blue, Green, and Red, and uses the same custom FITS file picker for added colored channels.
- Accepts a handoff from Examine into any base channel.
- Loads a filter set from a directory by discovering named `_drz.fits`, `_driz.fits`, and `_drizzle.fits` products.
- In filter-set loading, assigns each discovered filter to Blue, Green, Red, or a custom-colored overlay, and applies a selected Magic preset plus a shared robust-background Auto MTF stretch.
- Supports up to 16 additional custom-colored FITS overlay layers beyond the three base channels.
- Saves any base channel or overlay as a stretched grayscale image.
- Views each base channel's FITS headers and saves those headers as text.
- Clears channels, resets the complete Compose state, or resets pixel data to undo alignment and cleaning.

### Per-channel stretch and positioning

- Independent stretch modes per base channel and overlay:
  - Linear.
  - Logarithmic.
  - Asinh, with softening control.
  - Square Root.
  - Histogram Equalization.
  - MTF, with midtone control.
  - GHS (Generalised Hyperbolic Stretch), with strength, local parameter, and symmetry/stretch-point controls.
- Independent background, peak, scaled peak, black point, and white point.
- Numeric level fields support precise decimal entry and reject malformed values while typing.
- Optional lock between black/background and between white/peak controls.
- Optional clipped-pixel display.
- Per-channel Auto Scaling, Auto MTF, and Magic (Balanced, Nebula, Galaxy).
- Applies Magic plus a shared robust-background Auto MTF stretch to all currently loaded base and overlay channels in one operation, keeping representative fields from whitening.
- Copies Channel 1 stretch/position settings to Channels 2 and 3.
- Matches one channel's stretch to a selected reference channel, optionally using star-core anchors while ignoring saturated cores.
- Supports manual X/Y translation and rotation for each base channel.
- Rotates a base channel 90 degrees clockwise.
- Provides pixel-value readout and image-region median pickers for black and white points.
- Measures each base channel's stellar PSF/FWHM, suggests a common target, and non-destructively convolves sharper channels to match it. Normal in-memory Compose includes optional saturated-core protection and a visual before/after representative-star preview.

### Registration, cleaning, and color combination

- Aligns Channels 1 and 3, plus every loaded extra colored layer, to Channel 2 using pixel-space star detection/matching and a full affine fit; it does not trust cross-filter WCS agreement for this operation.
- Applies manual X/Y/rotation adjustments on top of automatic alignment.
- Normalizes channel scales relative to Channel 2 for a balanced starting point.
- Cross-channel cleaning identifies defects present in only one color channel, builds a protective star mask, and replaces isolated cosmic-ray/hot-pixel remnants while preserving real stars.
- Builds a live RGB color composite from the three base channels, with optional simultaneous multi-channel mixing when additional filters are loaded.
- Offers Auto, Weighted multi-channel, and Artistic overlays composition modes; Auto uses weighted mixing when four or more sources are loaded while retaining artistic behavior for three-filter sets.
- Provides editable non-negative RGB contribution weights for every loaded base channel and overlay. Weights persist by stable overlay identity and filter-set custom colors seed their initial values.
- Provides an editable wideband cross-mix preset (default 8%, bounded to 0–50%) that blends each blue/green/red base filter into neighboring color outputs while preserving overlay weights and selecting explicit Weighted mode.
- Provides a wavelength-aware Compose color-mapping preset for arbitrary two-or-more filter sets. It uses valid FITS `PHOTPLAM` metadata or supported filter-name detection (including the suffix-less Roman WFI filters `F062`-`F213` when the header identifies Roman/WFI), accounts for unequal wavelength spacing, keeps continuum columns neutral, and shares one editable aggregate accent budget across narrowband sources. Resolved wavelengths and RGB weights are shown for manual correction; the generated values are persisted as stable-ID Weighted mix settings.
- Offers optional White Stars treatment from a reviewed reference star map, with per-star diagnostic reasons. Force process closes the diagnostic dialog before refreshing the composite. Forced overrides survive White Stars setting changes and project save/reopen, including when whitening is temporarily disabled; changing the reference source clears its catalog-specific overrides.
- Applies per-channel RGB output levels in a separate levels window.
- Supports optional LRGB-style combination with a luminance layer or synthetic luminance from selected RGB filters, adjustable luminance contribution, and chrominance-only smoothing that preserves luminance detail. LRGB settings persist in Compose projects. Normal and disk-backed Compose apply the same LRGB math; disk-backed Compose runs it in a bounded row-streaming pass, with a rolling window of rows for chrominance smoothing.
- Adds custom-colored layers with independently adjustable RGB tint, opacity, and highlight protection; overlays are blended into the composite.
- A layer can instead be the luminance layer (role selector in the layer window, or **Compose > Add Luminance Layer...**): its stretched image, with the layer's alignment and Manual Offset, replaces the composite's luminance at the layer's "L contribution" while the channels and coloured layers keep supplying colour. One luminance layer at a time; it takes precedence over synthetic LRGB, is not tinted, blended or colour-mixed, and is saved with the project. Works in normal and disk-backed Compose; disk-backed Compose applies it in a bounded row-streaming pass. The former separate Dedicated L input (**Load Dedicated L...** / **Clear Dedicated L**) is replaced by the luminance layer; a project saved with a Dedicated L loads it as a luminance layer whose L contribution is the saved luminance weight.
- Displays a color legend describing base filters, active overlay colors, and the luminance layer (neutral swatch, listed first).
- Color legends can be added to Edit as one draggable overlay, resized from 100–600%, and flattened into every export format.
- Measures the composite with a two-point pixel ruler.

### Comparison and large-data workflow

- Shows individual channel previews, per-channel histograms/statistics, and the combined composite in a four-pane layout.
- Supports a shared histogram scale across filters or per-filter automatic histogram scaling.
- Can maximize one preview and restore the four-pane layout.
- Blinks any chosen set of two or more base channels and colored overlays and allows the blink set to be changed.
- Offers an opt-in disk-backed large-file mode that streams processing artifacts instead of retaining full channel arrays in memory, including weighted multi-channel mixing with bounded row processing.
- **Current limitation:** Blink is disabled in disk-backed large-file mode.
- Fills small groups of NaN pixels (detector bad pixels, drizzle holes with no coverage) when a channel or layer is loaded, growing values in from the finite neighbours; groups larger than the "Fill NaN holes up to N px" setting (default 25, 0 = off, max 500), such as mosaic borders and chip gaps, stay NaN. Applies to channel, layer, filter-set, project and reset loads in normal and disk-backed Compose; the setting is an app preference and affects images loaded after it changes. The saved mosaic files are not changed.
- Can disable live composite construction to reduce processing load while adjusting channels.

### Projects and output

- Saves and loads Compose projects, including base-channel files, stretch settings, transforms, RGB levels, overlay layers, colors/opacity/highlight protection, composition mode, and stable per-source weighted-mix settings.
- Exports the composed RGB image directly.
- Sends the composite directly to Edit; the in-memory composite is rendered in the background with a cancellable progress dialog. In-memory Reset Data and Save Channel Gray also run in the background with a progress dialog.
- Preview refreshes are serialized: a change made while a refresh is running cancels it and one new refresh follows, so dragging a control does not stack up renders.
- Direct Compose and Edit exports support:
  - PNG at 8-bit or 16-bit depth.
- JPEG with quality from 1–100.
- JPEG export shows an estimated encoded size that updates with quality.
  - Deflate-compressed TIFF.
  - Lossless WebP.
- Disk-backed Compose can stream full-resolution RGB output to export without first materializing the complete image in RAM.

## Edit — final raster-image adjustments and export

### Input and viewing

- Receives a color composite directly from Compose.
- Loads PNG, JPEG, and TIFF images from disk.
- Fit, fixed 10%–400%, custom, and step zoom with scrollable image viewing.
- Displays separate red, green, and blue histograms with level markers.
- Reset restores the last loaded/received/committed image and resets adjustment controls.

### Adjustments and repair tools

- Per-channel RGB input levels with independent minimum and maximum sliders.
- Interactive tone curves for All/luminance, Red, Green, and Blue.
- Unsharp-mask sharpening with adjustable strength and Gaussian radius.
- Color/dark-speck cleaner for small single-color remnants and near-black dropout dots, with maximum blob size and intensity controls.
- Clone/heal tool with selectable source point, click/drag destination painting, adjustable brush size, and one-level undo (`Ctrl+Z` or button).
- Interactive rectangular crop tool; an applied crop becomes the new edit base.
- Adjustment Apply combines levels, curves, and sharpening without cumulatively reapplying them on each preview.

### Export and large-data limitation

- Saves PNG (8- or 16-bit), JPEG (quality control), TIFF (Deflate), or lossless WebP.
- Disk-backed Compose results retain a bounded Edit preview (maximum 1600×1600), while Levels, Curves, Sharpen, Clean, Crop, and Clone/heal adjustments are recorded and replayed tile-by-tile against the full-resolution source during Apply or export.
- Disk-backed Edit exports stream the full-resolution adjusted result without materializing the complete image in memory.
- **Current limitation:** Edit can export WebP but its file-open dialog does not load WebP.

## Shared utilities and operational features

- Batch-resizes FITS files by power-of-two block averaging, with file selection, output-size preview, explicit edge-pixel discard notice, progress, and cancellation.
- Stores the last-used directory and relevant display/workflow preferences.
- Runs expensive loading, alignment, drizzle, Compose, cleaning, resize, and export preparation work with progress dialogs and cancellation where implemented.
- Shows current application memory usage.
- Provides an in-app debug log viewer with clear and text-export actions.
- Uses a desktop GUI on Windows, Linux, and macOS through Fyne; the application also contains Windows-specific maximize behavior.

## Important comparison boundaries

- The primary processing inputs are calibrated FITS products; raw detector calibration remains limited to the explicitly documented Gemini GMOS overscan, bias, flat-field, and BPM workflow. GoFitsV3 does not claim to replace a complete HST/JWST calibration pipeline.
- Gemini GMOS raw imaging is recognized and grouped by effective filter. The loader handles unnamed three-chip extensions, trims DATASEC after row-wise BIASSEC overscan subtraction, and adjusts CRPIX. Complete selections of compatible master bias/flat calibration and BPM files are applied before chip combination; three-chip twilight flats share one focal-plane normalization so relative chip response is retained. Dark, fringe, and illumination corrections are not provided.
- Mosaic includes a cancellable Gemini GMOS Calibration action that discovers compatible bias, twilight-flat, and BPM files, rejects incomplete selections, and atomically reloads the current GMOS science workspace. An external reference baseline remains geometry-only and is preserved unchanged during calibration. Saved Mosaic projects and Drizzle Queue jobs restore and apply the same validated recipe before combining inputs.
- The program is optimized for aesthetic image production. Some options, especially disconnected-background equalization and manual/artifact cleanup, are intentionally non-photometric.
- Cosmic-ray rejection is a multi-exposure drizzle feature and works best with comparable overlapping frames; it is not a general single-image cosmic-ray removal pipeline.
- Explicit detector support is concentrated on the HST, JWST, and Roman WFI imagers listed above. Generic FITS files may load, but instrument-specific scale, chip, distortion, and DQ behavior is not guaranteed.
- The application provides image statistics, headers, pixel coordinates, and pixel-distance measurements, but does not claim catalog querying, source photometry, astrometric solving, spectral analysis, deconvolution, or scientific uncertainty propagation through final Edit output.
- Project files are local JSON files; no cloud catalog, collaboration, or remote archive integration is implemented in the desktop workflow.

## Inventory evidence

This inventory was cross-checked against the current UI entry points, settings dialogs, processing models, and export paths, principally:

- `internal/ui/workspace_mosaic.go` and the `mosaic_*` UI files.
- `internal/ui/workspace_examine.go`.
- `internal/ui/workspace_compose.go` and Compose support dialogs.
- `internal/ui/workspace_edit.go`.
- `internal/ui/drizzle_settings_window.go`, `alignment_settings_window.go`, `skysub_settings_window.go`, `exposure_review_window.go`, and `artifact_mask_editor.go`.
- `internal/mosaic`, `internal/processing`, `internal/fitsio`, `internal/instrument`, and `internal/export`.

Planning or roadmap documents were not treated as proof of an implemented feature.

- The star-map benchmark offers an optional original-exposure verification checkbox (off by default). Mosaic-only runs bypass native profile and saturation checks; enabled runs require two independent confirmations. Each saved run records its evidence mode and verification choice.

- Star maps can infer severely saturated stars directly from the mosaic using multiscale wing fits, central-light deficits or excesses, and persistent diffraction-spike pairs. This conservative rescue requires neither native DQ flags nor original-exposure confirmation; spike-free or edge-truncated cases may remain uncertain. Inferred saturation is identified in the source reason, with a larger feathered core/halo footprint rather than a mask for the entire spike pattern.

- Saturated-star wing rescues take precedence over competing core fits during duplicate suppression, preventing reconstructed bright cores from hiding an otherwise accepted star.

- Desktop Star Map creation exposes minimum SNR (3–100), maximum residual (greater than 0 through 1), and FWHM (0 = auto, up to 8 pixels). Settings apply to current and saved mosaics and are stored in the output FITS; review-only mode uses the saved map.

Desktop Star Map Review offers brightness, source ID, uncertain-first, and saturated-first sorting while preserving the selected source. With the list focused, Up/Down navigate, Left accepts, and Right excludes; decisions do not reorder the list and require Save FITS to persist.

- Changing the Star Map Review sort returns keyboard focus to the star list after the dropdown closes, so arrow-key review continues immediately.

Star Map Review keeps its visible rows and selection rendering synchronized during resizing, scrolling, and keyboard navigation.

### Gentler stellar stretch: experimental preview

- Compose's **Star treatment diagnostics** toggle immediately shows or clears processed-star circles in the channel and composite views without requiring an image resize. Force-eligible stars in the White Stars reference map show a `+` on hover; clicking it applies the persisted force-process override. Skipped stars that cannot be forced show a red circle only while hovered. Clicking a diagnostic circle opens its details and automatically copies the source, star ID, position, status, saturation/halo flags, and recorded reason to the clipboard for debugging. Circles and plus markers follow the displayed image scale and centering when using Max or Restore.
- Star treatment can validate resolved, unsaturated diffraction-ring stars with an empirical radial profile when the ordinary stellar fit fails. The fallback checks radial oscillations and angular consistency before using the existing measured footprint and observed-light treatment; it does not reconstruct a missing core. Ambiguous, contaminated, or insufficiently sampled profiles remain skipped.
- **Compose > Gentler Star Stretch...** enables a gentler stellar stretch per loaded source with a strength, prepared in the background from the original linear file and its reviewed star map. Treated sources render through the same footprint model in normal and disk-backed Compose, channel tiles, exports and Send to Edit; footprints are re-prepared automatically when the source's stretch changes. The per-source setting persists with the project.
- **Compose > Gentler Star Stretch... > Star geometry** optionally uses one source's reviewed star map for every treated source (footprints borrowed, each source's own star backgrounds measured), so all channels compress over the same area.
- **Compose > White Stars...** neutralizes star color in the composite using one reference source's reviewed star map to seed each star's geometry, then remaps coherent stellar wings from the current stretched RGB on every render/apply: stellar light above the local background moves toward a neutral level (white core with a feathered profile, or luminance-preserving) in the selected output channels, in normal and disk-backed Compose; artistic only, saved with the project.
- White Stars searches farther for large stellar halos and measures paired diffraction spikes in the current RGB composite, including spikes extending beyond the reference footprint. Spike corrections stay confined to feathered arms; signal, symmetry, and neighbor checks limit growth into surrounding nebulosity. Complex backgrounds and asymmetric or contaminated spikes can still leave residual color.
- **Compose > Gentler Star Stretch Preview...** compares normal and reduced stellar stretching for selected stars from an existing reviewed map. It reloads the original linear mosaic and uses the selected source's scalar stretch settings; it does not apply changes to the composite.
- Shows normal, gentler and feather-mask cutouts, with explicit reasons for skipped stars. Treatment preserves the fitted local background; inaccurate separation from complex nebulosity remains a limitation. Ordinary-star footprints with significant directional wing residuals are conservatively skipped, including faint curved rims exceeding the fitted stellar tail and noise allowance. Known-background tests cover curved rims, an offset knot, a filament and planar controls. Symmetric knots indistinguishable from stellar profiles and saturated-star background separation remain limitations. Source selection honors saved accept/exclude decisions and validates the science/map identity.
- Supports source-grid diagnostics for Linear, Log, Asinh, Sqrt and MTF. Full Compose alignment, cleaning, PSF matching, weighted RGB application, histogram equalization, GHS and clipped-core recovery are not implemented in this preview.
- Extended support can include a measured circular halo and four paired, rotated orthogonal diffraction-spike arms, with independent outer-background fitting and finite feathers along and across each arm. Mask display and rendering use the same two-dimensional support. Searches are bounded to 192 pixels; incomplete, contaminated, neighbor-limited or unvalidated components are reported explicitly. Arbitrary asymmetric halos, curved spikes and a full spatial PSF remain unsupported.
- Display-clipped stars can be previewed at the current source settings: stellar excess is compressed before display clipping, with a measured full-core/halo feather and neighbor boundaries. Saturation-tagged stars use separate wing validation, excluding the suspect core from fitting while treating its recorded finite pixels. This reduces their appearance without reconstructing lost core flux. Insufficient wings, invalid samples, poor fits and overlapping/truncated footprints remain explicit skips. Skipped rows show only the original image and a reason; the report displays the stretch settings used.
- `go run ./cmd/fitsinfo <file>` prints a FITS file's HDU layout, key header cards, derived plate scale/rotation (with a SIP distortion flag) and, with `-hdu N -stats`, robust pixel statistics for one extension. It reads headers only unless statistics are requested and never modifies the file.
- `go run ./cmd/starstretch` produces a new HTML/PNG/JSON diagnostic report with radial profiles, extended-coverage diagnostics and clickable full-resolution cutouts. Original FITS and maps remain unchanged; existing report directories are never overwritten.
