package mosaic

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"gofitsv3/internal/debuglog"
	"gofitsv3/internal/processing"
)

// crModelMemBudget bounds the resident memory used while streaming the per-frame
// separate-drizzle products back in to build the median model. The row-band
// height is chosen so (numFrames * band * width * 4 bytes) stays under this. It
// is a var (not const) so tests can shrink it to force multi-band processing.
var crModelMemBudget int64 = 256 << 20 // 256 MB

type firstError struct {
	mu  sync.Mutex
	err error
}

func (f *firstError) Store(err error) {
	if err == nil {
		return
	}
	f.mu.Lock()
	if f.err == nil {
		f.err = err
	}
	f.mu.Unlock()
}
func (f *firstError) Load() error { f.mu.Lock(); defer f.mu.Unlock(); return f.err }

// buildCRMasksDrizzle implements the AstroDrizzle-style separate-drizzle cosmic
// ray pipeline without holding every per-frame drizzled image in memory at once.
//
// It runs in three streamed phases:
//  1. Separate pass: each data frame is drizzled into one output-size buffer and
//     the normalized result is written to a temp file (NaN marks uncovered
//     pixels). Buffers are released immediately, so peak is a small number of
//     output-size arrays rather than one per frame.
//  2. Median model: the temp files are streamed back in horizontal row bands and
//     minmed/median-combined into a single output-size model image.
//  3. CR masks: each frame is reloaded and flagged against the blotted model
//     independently (BuildCRMasksFromModel touches only that frame plus the
//     shared model), and the result is stored as a compact BitMask.
//
// masks[slot] corresponds to dataPlanned[slot]. Temp files are always cleaned up.
func buildCRMasksDrizzle(
	planned []plannedInput,
	dataPlanned []int,
	skyOffsets []float64,
	skyPlanes []skyPlane,
	opts Options,
	width, height int,
	minX, minY, scale float64,
) ([]BitMask, error) {
	n := len(dataPlanned)
	if n < 2 {
		return nil, nil
	}

	// Root the scratch files next to the source images (same drive) rather than
	// the system temp directory, which may live on a small system volume (e.g.
	// C:) that lacks room for large separate-drizzle products.
	tmpBase := crTempBaseDir(planned, dataPlanned)
	if err := os.MkdirAll(tmpBase, 0o755); err != nil {
		return nil, fmt.Errorf("create CR temp base %s: %w", tmpBase, err)
	}
	tmpDir, err := os.MkdirTemp(tmpBase, "gofits-crsep-")
	if err != nil {
		return nil, fmt.Errorf("create CR temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	products := make([]sepProduct, n)
	progressStage := crPreparationProgressStage(planned, dataPlanned)

	// ---- Phase 1: separate drizzle to temp files ----
	logMemStats("CR sep-drizzle start")
	// Each frame is drizzled into, and stored as, only the part of the canvas
	// it can reach. For a mosaic much larger than one detector this removes
	// nearly all of the scratch I/O and lets several frames run at once.
	var maxBox, maxFrame int64
	parallelFor(n, cpuWorkers(), func(slot int) {
		p := &planned[dataPlanned[slot]]
		margin := kernelFootprintMargin(inputDropSize(*p, scale, opts.PixFrac))
		products[slot].Box = sourceRowsOutputBox(p, 0, p.input.HDU.Data.Height, width, height, minX, minY, scale, margin)
	})
	for slot, pi := range dataPlanned {
		if px := products[slot].Box.pixels(); px > maxBox {
			maxBox = px
		}
		if px := int64(planned[pi].input.HDU.Data.Width) * int64(planned[pi].input.HDU.Data.Height); px > maxFrame {
			maxFrame = px
		}
	}
	memBudget := crWorkerMemBudget(width, height)
	sepWorkers := sepConcurrency(memBudget, maxBox, maxFrame)
	debuglog.Log(fmt.Sprintf("buildCRMasksDrizzle: sep pass, %d frames, %d workers", n, sepWorkers))
	sepStart := stageStart()
	sepOpts := opts.withoutAuxPlanes() // the separate drizzle reads science pixels only
	var sepWG sync.WaitGroup
	sepSem := make(chan struct{}, sepWorkers)
	var sepErr firstError
	var sepDone int32
	for slot, pi := range dataPlanned {
		if err := opts.cancelled(); err != nil {
			sepErr.Store(err)
			break
		}
		sepWG.Add(1)
		sepSem <- struct{}{}
		go func(slot, pi int) {
			defer sepWG.Done()
			defer func() { <-sepSem }()
			// The grid is used by this frame's sky plane, drizzle and (rebuilt in
			// phase 3) blot, so the separate drizzle and the blot agree.
			p := planned[pi].withPixelMapGrid()
			pixels, _, _, perr := prepareFramePixels(p, sepOpts, skyOffsets[pi], skyPlanes[pi])
			if perr != nil {
				sepErr.Store(fmt.Errorf("load frame %s: %w", InputKey(planned[pi].input), perr))
				return
			}
			sep := drizzleSepFrame(p, pixels, products[slot].Box, minX, minY, scale,
				inputDropSize(planned[pi], scale, opts.PixFrac), opts.SepKernel, opts.WeightingMode)
			pixels = nil
			if !sep.Box.empty() {
				path := fmt.Sprintf("%s/sep_%03d.f32", tmpDir, slot)
				if werr := writeFloat32File(path, sep.Image); werr != nil {
					sepErr.Store(fmt.Errorf("write sep temp %s: %w", InputKey(planned[pi].input), werr))
					return
				}
				products[slot].Path = path
			}
			done := atomic.AddInt32(&sepDone, 1)
			opts.reportProgress(progressStage, int(done), n)
		}(slot, pi)
	}
	sepWG.Wait()
	e := sepErr.Load()
	if e != nil {
		return nil, e
	}
	if err := opts.cancelled(); err != nil {
		return nil, err
	}

	logStage("CR separate drizzle", sepStart, n, sepWorkers)

	// ---- Phase 2: streamed median model ----
	logMemStats("CR median-model start")
	modelStart := stageStart()
	debuglog.Log("buildCRMasksDrizzle: building median model from temp files")
	model, err := buildMedianModelFromFiles(products, width, height, n, func() bool { return opts.cancelled() != nil })
	if err != nil {
		return nil, err
	}

	logStage("CR median model", modelStart, n, cpuWorkers())

	// ---- Phase 3: per-frame CR masks against the model ----
	maskStart := stageStart()
	logMemStats("CR mask start")
	crSeedSNR := opts.CRSeedSNR
	if crSeedSNR <= 0 {
		crSeedSNR = 4.0
	}
	crDerivScale := opts.CRDerivScale
	if crDerivScale <= 0 {
		crDerivScale = 1.2
	}
	crOpts := processing.DrizzleStyleCROptions{
		SeedSNR:    crSeedSNR,
		DerivScale: crDerivScale,
	}

	masks := make([]BitMask, n)
	var maskWG sync.WaitGroup
	// normalizedPixelsForWeighting copies a frame only when the weighting mode
	// needs a rate and the frame is not one already.
	normalizedCopies := false
	if opts.WeightingMode == WeightExposure || opts.WeightingMode == WeightERR {
		for _, pi := range dataPlanned {
			if !framePixelsAreRate(planned[pi].input) {
				normalizedCopies = true
				break
			}
		}
	}
	maskWorkers := maskConcurrency(memBudget, maxFrame, normalizedCopies)
	maskSem := make(chan struct{}, maskWorkers)
	var maskErr firstError
	for slot, pi := range dataPlanned {
		if err := opts.cancelled(); err != nil {
			maskErr.Store(err)
			break
		}
		maskWG.Add(1)
		maskSem <- struct{}{}
		go func(slot, pi int) {
			defer maskWG.Done()
			defer func() { <-maskSem }()
			pcopy := planned[pi].withPixelMapGrid()
			pixels, errPix, _, perr := prepareFramePixels(pcopy, opts, skyOffsets[pi], skyPlanes[pi])
			if perr != nil {
				maskErr.Store(fmt.Errorf("reload frame %s: %w", InputKey(planned[pi].input), perr))
				return
			}
			crPixels := normalizedPixelsForWeighting(planned[pi].input, pixels, opts.WeightingMode)
			// The ERR plane is the per-pixel 1-sigma in the same units as SCI and
			// is scaled identically by prepareFramePixels, so the same weighting
			// normalization keeps it matched to crPixels. Used as the CR noise
			// model when present.
			var crNoise []float32
			if errPix != nil && len(errPix) == len(crPixels) {
				crNoise = normalizedPixelsForWeighting(planned[pi].input, errPix, opts.WeightingMode)
			}
			pixels = nil
			errPix = nil
			_, sigma := processing.EstimateBackground(crPixels)
			refToSource, ierr := processing.InvertAffineTransform(planned[pi].sourceToRef)
			if ierr != nil {
				refToSource = processing.IdentityTransform()
			}
			fi := processing.FrameInfo{
				Pixels:      crPixels,
				Noise:       crNoise,
				Width:       planned[pi].input.HDU.Data.Width,
				Height:      planned[pi].input.HDU.Data.Height,
				SourceToRef: planned[pi].sourceToRef,
				RefToSource: refToSource,
				Sigma:       sigma,
				MapFunc:     func(x, y float64) (float64, float64) { return pcopy.mapPixel(x, y) },
			}
			boolMasks := processing.BuildCRMasksFromModel(
				[]processing.FrameInfo{fi}, model, width, height, minX, minY, scale, crOpts)
			if len(boolMasks) == 1 && len(boolMasks[0]) > 0 {
				m := NewBitMask(len(boolMasks[0]))
				for px, flagged := range boolMasks[0] {
					if flagged {
						m.Set(px)
					}
				}
				masks[slot] = m
			}
		}(slot, pi)
	}
	maskWG.Wait()
	e = maskErr.Load()
	if e != nil {
		return nil, e
	}
	if err := opts.cancelled(); err != nil {
		return nil, err
	}
	logStage("CR masks", maskStart, n, maskWorkers)
	logMemStats("CR mask done")
	return masks, nil
}

// crPreparationProgressStage avoids implying that Gemini/GMOS inputs contain
// cosmic rays. The same separate-drizzle pass is still used to prepare the
// multi-frame model, but its user-facing label is instrument-appropriate.
func crPreparationProgressStage(planned []plannedInput, dataPlanned []int) string {
	if len(dataPlanned) == 0 {
		return "Cleaning cosmic rays"
	}
	for _, pi := range dataPlanned {
		if pi < 0 || pi >= len(planned) || !IsGeminiHeader(planned[pi].input.PrimaryHeader) {
			return "Cleaning cosmic rays"
		}
	}
	return "Preparing Gemini frames"
}

// crTempBaseDir picks the directory that holds the CR scratch files. It uses the
// working/ subdirectory next to the first source image so the scratch lives on
// the same drive the images were loaded from, never the system temp volume. When
// no usable source path is available it falls back to the system temp dir.
func crTempBaseDir(planned []plannedInput, dataPlanned []int) string {
	for _, pi := range dataPlanned {
		if pi < 0 || pi >= len(planned) {
			continue
		}
		src := planned[pi].input.SourcePath
		if src == "" {
			src = planned[pi].input.Path
		}
		if src == "" {
			continue
		}
		if dir := filepath.Dir(src); dir != "" && dir != "." {
			return filepath.Join(dir, WorkingDirName)
		}
	}
	return os.TempDir()
}

// crWorkerMemFloor is the least memory the concurrent CR passes may plan for.
// It is a var so tests can shrink it.
var crWorkerMemFloor int64 = 2 << 30 // 2 GiB

// crWorkerMemBudget is the transient memory the concurrent CR passes may plan
// for: the size of the two output accumulators the final pass allocates
// afterwards (so the CR passes do not raise the build's peak), and at least
// crWorkerMemFloor.
func crWorkerMemBudget(width, height int) int64 {
	budget := 2 * int64(width) * int64(height) * 4
	if budget < crWorkerMemFloor {
		budget = crWorkerMemFloor
	}
	return budget
}

// sepConcurrency picks how many separate-drizzle frames to process at once.
// Each worker holds two box-size float32 accumulators plus the loaded frame
// (science and a decode scratch plane; ERR is not loaded in this pass).
func sepConcurrency(budget, boxPixels, framePixels int64) int {
	perWorker := 2*4*boxPixels + 2*4*framePixels
	return workersForBudget(cpuWorkers(), budget, perWorker, 1)
}

// maskConcurrency bounds the per-frame CR mask pass. Each worker holds a few
// input-frame-size arrays: science, ERR, the blotted model, the excess map
// and a decode scratch plane (4 bytes per pixel each) plus the one-byte mask,
// 21 bytes per pixel. Frames that are not already a rate also hold normalized
// copies of science and ERR (8 more bytes per pixel). It never drops below the
// earlier fixed limit of four workers.
func maskConcurrency(budget, framePixels int64, normalizedCopies bool) int {
	perPixel := int64(21)
	if normalizedCopies {
		perPixel += 8
	}
	return workersForBudget(cpuWorkers(), budget, perPixel*framePixels, 4)
}

// sepProduct is one frame's separate-drizzle product on disk: the pixels of
// Box, row-major little-endian float32. An empty Path means the frame has no
// product (it does not reach the canvas).
type sepProduct struct {
	Path string
	Box  outputBox
}

// medianSource is an open separate-drizzle product plus the rows of it that
// are currently loaded.
type medianSource struct {
	f       *os.File
	box     outputBox
	buf     []float32
	bufY0   int // first canvas row held in buf
	bufRows int
}

// medianBandRows picks how many canvas rows starting at startRow to combine at
// once, so the rows loaded from the products that overlap the band stay under
// crModelMemBudget.
func medianBandRows(sources []medianSource, startRow, height int) int {
	rows := height - startRow
	for rows > 1 {
		var bytes int64
		for i := range sources {
			b := sources[i].box
			lo, hi := max(startRow, b.Y0), min(startRow+rows, b.Y0+b.H)
			if hi > lo {
				bytes += int64(hi-lo) * int64(b.W) * 4
			}
		}
		if bytes <= crModelMemBudget {
			break
		}
		rows /= 2
	}
	return rows
}

// buildMedianModelFromFiles streams the per-frame separate-drizzle products in
// horizontal row bands and minmed/median-combines them into a single model
// image. Each band reads and visits only the products whose box overlaps it,
// and the band's rows are combined on all CPUs. Uncovered pixels are NaN and
// ignored. n is the original frame count (used for the minmed-vs-median
// threshold), matching the in-memory path.
func buildMedianModelFromFiles(products []sepProduct, width, height, n int, cancel func() bool) ([]float32, error) {
	model := make([]float32, width*height)
	nan := float32(math.NaN())
	for i := range model {
		model[i] = nan
	}

	sources := make([]medianSource, 0, len(products))
	defer func() {
		for i := range sources {
			sources[i].f.Close()
		}
	}()
	for _, p := range products {
		if p.Path == "" || p.Box.empty() {
			continue
		}
		b := p.Box
		if b.X0 < 0 || b.Y0 < 0 || b.X0+b.W > width || b.Y0+b.H > height {
			return nil, fmt.Errorf("sep product %s: box %+v outside %dx%d canvas", p.Path, b, width, height)
		}
		f, err := os.Open(p.Path)
		if err != nil {
			return nil, fmt.Errorf("open sep temp %s: %w", p.Path, err)
		}
		sources = append(sources, medianSource{f: f, box: b})
	}
	if len(sources) == 0 {
		// No frames contributed; the model stays NaN so nothing is flagged.
		return model, nil
	}
	debuglog.Log(fmt.Sprintf("buildMedianModelFromFiles: %d active frames, canvas %dx%d", len(sources), width, height))

	workers := cpuWorkers()
	var scratch []byte
	active := make([]*medianSource, 0, len(sources))
	for startRow := 0; startRow < height; {
		if cancel != nil && cancel() {
			return nil, ErrCancelled
		}
		rows := medianBandRows(sources, startRow, height)
		endRow := startRow + rows

		active = active[:0]
		for i := range sources {
			s := &sources[i]
			lo, hi := max(startRow, s.box.Y0), min(endRow, s.box.Y0+s.box.H)
			if hi <= lo {
				s.bufRows = 0
				continue
			}
			count := (hi - lo) * s.box.W
			if cap(s.buf) < count {
				s.buf = make([]float32, count)
			}
			s.buf = s.buf[:count]
			off := int64(lo-s.box.Y0) * int64(s.box.W) * 4
			var err error
			if scratch, err = readFloat32Into(s.f, off, s.buf, scratch); err != nil {
				return nil, fmt.Errorf("read sep band: %w", err)
			}
			s.bufY0, s.bufRows = lo, hi-lo
			active = append(active, s)
		}
		if len(active) > 0 {
			combineMedianBand(model, width, startRow, endRow, active, n, workers)
		}
		// Rows a later band no longer needs are dropped with the source buffer
		// only when the source is finished, keeping reallocation rare.
		for i := range sources {
			if s := &sources[i]; s.box.Y0+s.box.H <= endRow {
				s.buf = nil
			}
		}
		startRow = endRow
	}
	return model, nil
}

// combineMedianBand fills model rows [startRow, endRow) from the loaded rows
// of the active sources, splitting the rows across workers.
func combineMedianBand(model []float32, width, startRow, endRow int, active []*medianSource, n, workers int) {
	const chunk = 8 // rows handed to a worker at a time
	chunks := (endRow - startRow + chunk - 1) / chunk
	type scratch struct {
		vals []float32
		row  []*medianSource
	}
	pool := sync.Pool{New: func() any {
		return &scratch{vals: make([]float32, 0, len(active)), row: make([]*medianSource, 0, len(active))}
	}}
	parallelFor(chunks, workers, func(c int) {
		sc := pool.Get().(*scratch)
		defer pool.Put(sc)
		y0 := startRow + c*chunk
		y1 := min(y0+chunk, endRow)
		for y := y0; y < y1; y++ {
			sc.row = sc.row[:0]
			xLo, xHi := width, 0
			for _, s := range active {
				if y < s.bufY0 || y >= s.bufY0+s.bufRows {
					continue
				}
				sc.row = append(sc.row, s)
				xLo, xHi = min(xLo, s.box.X0), max(xHi, s.box.X0+s.box.W)
			}
			base := y * width
			for x := xLo; x < xHi; x++ {
				vals := sc.vals[:0]
				for _, s := range sc.row {
					dx := x - s.box.X0
					if dx < 0 || dx >= s.box.W {
						continue
					}
					if v := s.buf[(y-s.bufY0)*s.box.W+dx]; isFinite32(v) {
						vals = append(vals, v)
					}
				}
				if len(vals) > 0 {
					model[base+x] = combineMinMed(vals, n)
				}
			}
		}
	})
}

// combineMinMed sorts vals in place (small n, insertion sort) and returns the
// minmed (min of mean and median) for small stacks (n <= 3) or the plain median
// for larger stacks. Empty input yields NaN. This mirrors buildMedianModel.
func combineMinMed(vals []float32, n int) float32 {
	if len(vals) == 0 {
		return float32(math.NaN())
	}
	for j := 1; j < len(vals); j++ {
		for k := j; k > 0 && vals[k] < vals[k-1]; k-- {
			vals[k], vals[k-1] = vals[k-1], vals[k]
		}
	}
	median := medianSorted(vals)
	if n <= 3 {
		var sum float32
		for _, v := range vals {
			sum += v
		}
		mean := sum / float32(len(vals))
		if mean < median {
			return mean
		}
		return median
	}
	return median
}

// writeFloat32File writes data as little-endian float32 in row-major order.
func writeFloat32File(path string, data []float32) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 1<<20)
	const chunk = 8192
	buf := make([]byte, chunk*4)
	for i := 0; i < len(data); i += chunk {
		end := i + chunk
		if end > len(data) {
			end = len(data)
		}
		b := buf[:(end-i)*4]
		for j, v := range data[i:end] {
			binary.LittleEndian.PutUint32(b[j*4:], math.Float32bits(v))
		}
		if _, err := bw.Write(b); err != nil {
			f.Close()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// readFloat32At reads len(dst) little-endian float32 values starting at byteOff.
func readFloat32At(f *os.File, byteOff int64, dst []float32) error {
	_, err := readFloat32Into(f, byteOff, dst, nil)
	return err
}

// readFloat32Into reads len(dst) little-endian float32 values starting at
// byteOff with positioned reads, using scratch as the byte buffer. It returns
// the (possibly grown) scratch buffer for reuse by the next call.
func readFloat32Into(f *os.File, byteOff int64, dst []float32, scratch []byte) ([]byte, error) {
	const chunk = 1 << 18 // values per read: 1 MiB
	if need := min(len(dst), chunk) * 4; cap(scratch) < need {
		scratch = make([]byte, need)
	}
	for i := 0; i < len(dst); i += chunk {
		end := min(i+chunk, len(dst))
		b := scratch[:(end-i)*4]
		if _, err := f.ReadAt(b, byteOff+int64(i)*4); err != nil {
			return scratch, err
		}
		for j := range dst[i:end] {
			dst[i+j] = math.Float32frombits(binary.LittleEndian.Uint32(b[j*4:]))
		}
	}
	return scratch, nil
}
