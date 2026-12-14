# Roman WFI calibrated (`_cal.asdf`) support

Status: plan created 2026-12-08; all seven steps implemented 2026-12-08 (see Implementation notes). Not yet checked by the user in the running app.

Goal: Nancy Grace Roman WFI Level-2 `_cal.asdf` exposures appear in the Mosaic filter batch, load, drizzle into mosaics like JWST `_cal` files, and can be used as Compose channels.

## Diagnosis (2026-12-08)

Test file: `TestImages/Roman/r0108303005001005007_0002_wfi07_f146_cal.asdf` (one SCA, WFI07, F146, 4088x4088, 294.1 s).

The filter batch found nothing because `scanFilterHeaders` (`internal/mosaic/filter_scan.go`) loads `.asdf` files through `LoadInputsMetadataFromPath` and silently skips any file that errors. For this file `asdfio.Parse` fails first with:

```
unsupported ASDF block compression 6c7a3400 at offset 68237
```

`0x6c7a3400` is `"lz4\0"`. Every gap between this file and the current JWST-only ASDF path:

1. **Compression.** Roman blocks are lz4-compressed. `scanBlocks` (`internal/asdfio/reader.go`) rejects any compression, and array validation compares the stored block size with the uncompressed array size.
2. **Tree layout.** The model is under a `roman:` root key tagged `asdf://stsci.edu/datamodels/roman/tags/wfi_image-2.2.0`. `validateTree` looks for `data`/`dq`/`err` at the document root, and the metadata/GWCS code looks for `meta` at the root.
3. **Array types.** `data` is float32 and `dq` uint32, but `err` and `var_poisson` are **float16**. Other arrays (`chisq`, `dumo`, `amp33`, border reference pixels, `jump_indices`) are not needed.
4. **Metadata.** Filter is `meta.instrument.optical_element` (`F146`), instrument `meta.instrument.name` (`WFI`), detector `meta.instrument.detector` (`WFI07`), telescope `meta.telescope` (`ROMAN`), exposure `meta.exposure.exposure_time`, start `meta.exposure.start_time` (an `!time/time` tag), program `meta.program`, observation `meta.observation`. Data are DN/s; `meta.photometry.conversion_megajanskys` converts to MJy/sr.
5. **GWCS.** Five frames, not JWST's four: `detector`, `v2v3`, `v2v3vacorr`, `v2v3corr`, `world`. The `v2v3corr` step holds the TweakReg correction and uses `transform/affine`, `transform/divide` and `transform/constant`, which `compileGWCSNode` (`internal/asdfio/gwcs.go`) does not support. `transform/property/bounding_box` appears as an attribute of the detector step, not as a transform to evaluate.
6. **Pseudo-FITS WCS.** `meta.wcsinfo` has `ra_ref`, `dec_ref`, `v2_ref`, `v3_ref`, `roll_ref`, `v3yangle`, `vparity` and `s_region`, but no `CRPIX`/`CRVAL`/`CD`. `asdfMosaicHeader` (`internal/mosaic/input_loader.go`) requires those cards.

## Rules for every step

- Keep the JWST ASDF behavior and its tests unchanged.
- Admission stays registered and explicit: an unknown GWCS graph remains Examine-only, as for JWST.
- No new dependency unless a step says so; lz4 decoding is a small decode-only routine in `internal/asdfio`.
- Real-file tests skip when `TestImages/Roman` is absent, like the existing JWST ASDF fixture tests.
- Run `/check` at the end of each step.

## Steps

1. [x] **Report skipped files in the filter scan.** In `scanFilterHeaders`, log each skipped path and its error through `debuglog`, and log the skip count in `DiscoverFilterFiles`. When every candidate fails to read, make the "no matching calibrated..." error name the skip count and the first error. Test: a directory with one unreadable `_cal.asdf` produces an error that contains the reader error. Fixes the silent failure for any format, not only Roman.

2. [x] **lz4 block decompression in `asdfio`.** Accept compression `lz4\0` in `scanBlocks`; record the block's compressed and uncompressed (`data_size`) sizes in `Block`. Decode the ASDF lz4 layout: a sequence of chunks, each a 4-byte big-endian compressed length followed by an lz4 *block-format* payload that carries a 4-byte little-endian uncompressed size (python-lz4 `store_size=True`); confirm this layout against the test file before writing the decoder. Write a stdlib-only lz4 block decoder with bounds checks on every literal and match copy. Validate array sizes against the uncompressed size. `ReadArray` and `StreamArray` decompress the block (whole-block for compressed blocks; uncompressed blocks keep row streaming). Verify block checksums on the uncompressed bytes, as the ASDF standard defines. Tests: hand-made lz4 vectors (literals only, overlapping match, multi-chunk), corrupt/truncated input errors, and the real file's block 9 decompresses to 4088*4088*4 bytes.

3. [x] **Roman `wfi_image` tree and float16.** In `validateTree`, when the root mapping has a `roman` key tagged `.../roman/tags/wfi_image-*`, read arrays and `meta` from that node; keep the JWST root path as is. Store the model node on `Document` so metadata and GWCS code find `meta` in both layouts. Accept roles `data`, `dq`, `err` (and `var_poisson`/`var_rnoise`/`var_flat` if present); ignore other arrays. Add float16 decoding (IEEE half, including subnormals, Inf and NaN) to `decodePayload`. Tests: float16 table test; real file opens, `data` is 4088x4088 float32 with finite median near `meta.statistics.image_median` (23.45), `err` decodes from float16, `dq` decodes.

4. [x] **Roman metadata cards and filter-scan visibility.** Add `collectRomanCards` beside `collectJWSTCards` (`internal/astroio/asdf_decoder.go`): `FILTER`=optical_element, `INSTRUME`=`WFI`, `TELESCOP`=`ROMAN`, `DETECTOR`, `EXPTIME`=exposure_time, `DATE-OBS`=start_time value, `BUNIT`=`DN/s`, `PHOTMJSR`=conversion_megajanskys, and the program number as `PROGRAM`. Change the ASDF branch of `scanFilterHeaders` to read these cards from `astroio` metadata only (no Mosaic admission), so Roman files appear in the filter batch even before GWCS support. Product type stays `cal`. Tests: real file's cards; `DiscoverFilterFiles` on `TestImages/Roman` returns one file under `F146` with instrument `WFI`, exposure `294.10974s`, date `2026-10-08`. After this step the batch lists Roman files, but Build still reports them as Examine-only.

5. [x] **Roman GWCS evaluation.** Add `ProfileRomanWFI` (instrument `WFI`, detector `WFI01`..`WFI18`). Generalize `validateRegisteredGWCSGraph` to a per-profile frame list (Roman: `detector`, `v2v3`, `v2v3vacorr`, `v2v3corr`, `world`) and per-profile required-operation markers. Add forward evaluation of `transform/affine` (matrix + translation), `transform/divide` and `transform/constant`; treat the `bounding_box` property as metadata. Unknown tags still fail compilation. Generate reference pixel-to-ICRS values with python `roman_datamodels` + `gwcs` (`uv run --with roman_datamodels --with gwcs python <evaluator>`, as documented in `internal/asdfio/gwcs_test.go`) at the four corners, the center and a few interior points; require agreement within 1 mas. Cross-check the four corners against `meta.wcsinfo.s_region`.

6. [x] **Mosaic admission and units.** Mark compiled Roman graphs `GWCSMODEL=ROMAN_NATIVE_GWCS` and accept it in `loadASDFInputs`. For Roman, synthesize the internal `CRPIX`/`CRVAL`/`CD`/`CTYPE` cards from the compiled GWCS (CRPIX at the detector center, CRVAL its ICRS position, CD from finite differences), because `wcsinfo` has none; planning still maps pixels through `NativeGWCS`. Apply Roman DQ exclusion (`DO_NOT_USE` and the other bits the JWST path excludes; confirm the Roman bit table in `roman_datamodels` before relying on it). Decide DN/s vs MJy/sr handling with the user before implementing; default proposal: keep DN/s (one SCA set shares the scale) and record `PHOTMJSR` in output headers. Tests: `LoadInputsMetadataFromPath` and pixel load on the real file; a single-input drizzle on the real file whose output footprint matches `s_region`.

7. [x] **Compose, filter classes and docs.** Add Roman filters (`F062`, `F087`, `F106`, `F129`, `F146`, `F158`, `F184`, `F213`) to `classifyFilterName` (`internal/fitsio/filter_bandpass.go`) with their wavelength order, so Compose suggests sensible channel colors. Check Compose channel load (`loadASDFImages`, `internal/ui/compose_load.go`) opens a Roman file. Update `docs/feature-list.md` (Roman WFI `_cal.asdf` supported; limits: imaging only, no grism/prism). User validation in the running app: filter batch, align and build a multi-SCA/multi-dither F146 mosaic from the user's full set (only one file is in `TestImages/Roman`).

## Implementation notes (2026-12-08)

- Test set: `TestImages/Roman/r0102808009001001001_0001_wfi01..wfi18_f146_cal.asdf`, one 60.09 s F146 exposure across all 18 detectors. The first single test file (program 01083) was replaced by this set.
- lz4: asdf writes per chunk a big-endian stored length, then an lz4 block with a little-endian uncompressed size (4 MiB chunks). The block MD5 covers the stored (compressed) bytes. Decoding streams one chunk at a time; `ReadArray` streams into its output, so no stored payload copy is held.
- Units decided by the user: convert to MJy/sr at load. The per-detector factors span 0.176-0.239, so DN/s mosaics would show 36% steps between detectors. PHOTMJSR is kept out of the Mosaic header so the converted output cannot be scaled twice.
- GWCS: Roman goldens from asdf 6.0.0 / gwcs 1.0.3 / roman_datamodels 1.2.0 for WFI01/07/18 agree within 1e-7 deg. `concatenate` now routes inputs by each child's declared arity (needed for `constant & identity`); legacy routing remains when arity is not declared.
- Speed and memory: GWCS evaluation went from 3.4 us to 0.68 us per pixel with zero allocations (power accumulation instead of `math.Pow`, rotation sequences folded into one matrix, pooled scratch arena); JWST goldens unchanged. ASDF DQ is streamed straight into the exclusion mask (no float or uint32 DQ plane), and mask-only loads no longer read the science plane. The YAML header reader no longer rescans the whole header per 4 KiB read.
- Remaining cost: drizzle maps every input pixel through the exact GWCS serially, about 12 s per 4088x4088 detector on the development machine. Parallel row mapping in the drizzle loop would cut this but changes shared drizzle code; not done.
- Compose and Examine show Roman ASDF pixels in native DN/s; only Mosaic converts.

## Open questions

- Whether the user's full Roman set has more than one dither per SCA; alignment across SCAs relies on the GWCS already being TweakReg-corrected (`meta.wcs_fit_results.status: SUCCESS` in the test file).
- Memory: each compressed 4088x4088 float32 plane decompresses whole (about 67 MB). Fine per file; check the streaming drizzle path still bounds memory for large sets.
