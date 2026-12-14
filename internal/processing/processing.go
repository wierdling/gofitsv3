package processing

import (
	"context"
	"fmt"
	"image"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gofitsv3/internal/debuglog"
	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/histogram"
	"gofitsv3/internal/models"
	"gofitsv3/internal/parallel"
	"gofitsv3/internal/render"
	"gofitsv3/internal/stretch"
	"gofitsv3/internal/utils"
)

const fitsLiberatorAutoScaledPeak = 10.0

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func AutoScaleLikeFitsLiberator(img *models.LoadedImage) {
	if img == nil {
		return
	}

	if img.White <= img.Black {
		black, white, _, _ := SmartLevels(img.HDU.Data.Pixels)
		img.Black = black
		img.White = white
	}

	img.Background = img.Black
	img.Peak = img.White
	img.ScaledPeak = fitsLiberatorAutoScaledPeak

	if img.Peak <= img.Background {
		img.Peak = img.Background + 1
	}
}

// AutoMTFMidtone selects an MTF midtone for the image using a PixInsight-style
// auto-STF heuristic: it maps the level ~2.8 noise-sigma above the black point
// to a 0.25 target background. It respects the current Background/Peak levels
// (running Auto scaling first only if they look unset) and sets Mode to MTF.
func AutoMTFMidtone(img *models.LoadedImage) {
	if img == nil || len(img.HDU.Data.Pixels) == 0 {
		return
	}
	if img.Peak <= img.Background {
		AutoScaleLikeFitsLiberator(img)
	}
	_, sigma := EstimateBackground(img.HDU.Data.Pixels)
	denom := img.Peak - img.Background
	if denom <= 0 {
		denom = 1
	}
	// Normalised position of the 2.8-sigma reference level above the black point.
	xRef := 2.8 * sigma / denom
	if xRef < 1e-5 {
		xRef = 1e-5
	}
	if xRef > 1 {
		xRef = 1
	}
	// m solving Mtf(m, xRef) == 0.25 (the auto-STF target background).
	m := 3 * xRef / (2*xRef + 1)
	if m < 0.001 {
		m = 0.001
	}
	if m > 0.5 {
		m = 0.5
	}
	img.MTFMidtone = m
	img.Mode = stretch.MTF
}

func ApplyStretchParallel(img *models.LoadedImage) (fitsio.ImageData, []byte) {
	data := img.HDU.Data
	numPixels := len(data.Pixels)

	pixels := make([]float32, numPixels)

	var mask []byte
	if img.ShowClip {
		mask = make([]byte, numPixels)
	}

	// Levels and per-mode parameters (including GHS coefficients) are
	// resolved once; unset tuning values fall back to the stretch defaults.
	scalar := stretch.NewScalar(img.StretchParams())

	mode := img.Mode
	black := img.Black
	white := img.White
	useRawClipOverlay := mask != nil && white > black

	numWorkers := runtime.NumCPU()
	if numWorkers < 1 {
		numWorkers = 1
	}

	chunkSize := (numPixels + numWorkers - 1) / numWorkers

	var wg sync.WaitGroup

	for w := 0; w < numWorkers; w++ {
		start := w * chunkSize
		end := start + chunkSize

		if start >= numPixels {
			break
		}

		if end > numPixels {
			end = numPixels
		}

		wg.Add(1)

		go func(s, e int) {
			defer wg.Done()

			for i := s; i < e; i++ {
				v := float64(data.Pixels[i])

				if math.IsNaN(v) || math.IsInf(v, 0) {
					if mask != nil {
						mask[i] = 3
					}
					pixels[i] = 0
					continue
				}

				// Black/White are now used only as a clip overlay.
				// They do not change the value being stretched.
				if useRawClipOverlay {
					if v < black {
						mask[i] = 1
					} else if v > white {
						mask[i] = 2
					}
				}

				result := scalar.Eval(v)

				if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
					result = 0
				}

				if result > 1.0 {
					result = 1.0
					if mask != nil && mask[i] == 0 {
						mask[i] = 2
					}
				}

				pixels[i] = float32(result)
			}
		}(start, end)
	}

	wg.Wait()

	if mode == stretch.HistEq {
		pixels = stretch.Apply(pixels, stretch.HistEq)
	}

	return fitsio.ImageData{Width: data.Width, Height: data.Height, Pixels: pixels}, mask
}

func ComposeRGB(ctx context.Context, imgs []*models.LoadedImage) ([]byte, int, int, [3]histogram.Stats) {
	if len(imgs) < 3 || imgs[0] == nil || imgs[1] == nil || imgs[2] == nil {
		return nil, 0, 0, [3]histogram.Stats{}
	}

	ref := imgs[1]
	w := ref.HDU.Data.Width
	h := ref.HDU.Data.Height

	// Each channel is stretched and written into its byte slot before the
	// next is stretched, so only one stretched plane is alive at a time.
	buf := render.NewRGBABuffer(w, h)
	for slot, img := range []*models.LoadedImage{imgs[2], ref, imgs[0]} {
		data := stretchForReferenceGrid(ctx, img, ref)
		if ctx.Err() != nil {
			return nil, 0, 0, [3]histogram.Stats{}
		}
		if buf != nil {
			render.FillChannel(buf, slot, data.Pixels)
		}
	}
	return buf, w, h, HistogramRGB(buf)
}

// OverlayLayer is a tinted image (e.g. orange, yellow) screen-blended onto the
// base RGB composite.
type OverlayLayer struct {
	Image    *models.LoadedImage
	Settings models.OrangeLayerState
}

func ComposeRGBWithOrange(ctx context.Context, imgs []*models.LoadedImage, orange *models.LoadedImage, settings models.OrangeLayerState) ([]byte, int, int, [3]histogram.Stats) {
	return ComposeRGBWithOverlays(ctx, imgs, []OverlayLayer{{Image: orange, Settings: settings}})
}

// ComposeRGBWithOverlays composes the base RGB image, then screen-blends each
// tinted overlay layer on top, in order.
func ComposeRGBWithOverlays(ctx context.Context, imgs []*models.LoadedImage, overlays []OverlayLayer) ([]byte, int, int, [3]histogram.Stats) {
	if len(imgs) < 3 {
		return nil, 0, 0, [3]histogram.Stats{}
	}
	buf, w, h, _ := ComposeRGB(ctx, imgs)
	if buf == nil || imgs[1] == nil || ctx.Err() != nil {
		return buf, w, h, HistogramRGB(buf)
	}
	ref := imgs[1]
	for _, ov := range overlays {
		if ctx.Err() != nil {
			return nil, 0, 0, [3]histogram.Stats{}
		}
		blendOverlayCtx(ctx, buf, ov.Image, ref, ov.Settings)
	}
	return buf, w, h, HistogramRGB(buf)
}

// ComposeWeightedRGBPlanes aligns and stretches all supplied sources to the
// Channel 2 reference grid, then mixes them simultaneously in float32. The
// standard channels use their stable channel identities; overlays use their
// persisted BlinkID. This path is deliberately separate from the artistic
// compositor so legacy output remains byte-for-byte compatible.
func ComposeWeightedRGBPlanes(ctx context.Context, imgs []*models.LoadedImage, overlays []OverlayLayer, weights []models.ComposeMixWeight) ([3][]float32, int, int, error) {
	var empty [3][]float32
	if len(imgs) < 3 || imgs[0] == nil || imgs[1] == nil || imgs[2] == nil {
		return empty, 0, 0, fmt.Errorf("all three channels are required")
	}
	ref := imgs[1]
	w, h := ref.HDU.Data.Width, ref.HDU.Data.Height
	lookup := make(map[string]models.ComposeMixWeight, len(weights))
	for _, weight := range weights {
		if err := weight.Validate(); err != nil {
			return empty, 0, 0, err
		}
		if weight.BlinkID == "" {
			return empty, 0, 0, fmt.Errorf("compose mix weight BlinkID is required")
		}
		lookup[weight.BlinkID] = weight
	}
	standard := []struct {
		image *models.LoadedImage
		id    string
		color [3]float64
	}{
		{imgs[2], models.ComposeChannel3BlinkID, [3]float64{1, 0, 0}},
		{imgs[1], models.ComposeChannel2BlinkID, [3]float64{0, 1, 0}},
		{imgs[0], models.ComposeChannel1BlinkID, [3]float64{0, 0, 1}},
	}
	sources := make([]WeightedComposeSource, 0, 3+len(overlays))
	for _, item := range standard {
		data := stretchForReferenceGrid(ctx, item.image, ref)
		if err := ctx.Err(); err != nil {
			return empty, 0, 0, err
		}
		weight, ok := lookup[item.id]
		if !ok {
			weight = models.ComposeMixWeight{BlinkID: item.id, Red: item.color[0], Green: item.color[1], Blue: item.color[2]}
		}
		sources = append(sources, WeightedComposeSource{BlinkID: item.id, Pixels: data.Pixels, Weights: weight})
	}
	for i, overlay := range overlays {
		if overlay.Image == nil {
			continue
		}
		id := overlay.Settings.BlinkID
		if id == "" {
			id = fmt.Sprintf("overlay-%d", i+1)
		}
		data := stretchForReferenceGrid(ctx, overlay.Image, ref)
		if err := ctx.Err(); err != nil {
			return empty, 0, 0, err
		}
		weight, ok := lookup[id]
		if !ok {
			opacity := overlay.Settings.Opacity
			if opacity < 0 {
				opacity = 0
			} else if opacity > 1 {
				opacity = 1
			}
			weight = models.ComposeMixWeight{BlinkID: id,
				Red:   float64(overlay.Settings.ColorR) / 255 * opacity,
				Green: float64(overlay.Settings.ColorG) / 255 * opacity,
				Blue:  float64(overlay.Settings.ColorB) / 255 * opacity}
			if weight.Red == 0 && weight.Green == 0 && weight.Blue == 0 {
				continue
			}
		}
		sources = append(sources, WeightedComposeSource{BlinkID: id, Pixels: data.Pixels, Weights: weight})
	}
	result, err := WeightedComposeRGB(ctx, sources, w, h)
	return result, w, h, err
}

// Float32RGBToRGBA converts planar normalized RGB data to RGBA only after all
// float-domain composition and luminance operations have completed.
func Float32RGBToRGBA(rgb [3][]float32, width, height int) ([]byte, error) {
	n := width * height
	if width <= 0 || height <= 0 || len(rgb[0]) < n || len(rgb[1]) < n || len(rgb[2]) < n {
		return nil, fmt.Errorf("invalid RGB dimensions")
	}
	out := make([]byte, n*4)
	parallel.Range(n, func(start, end int) {
		for i := start; i < end; i++ {
			out[i*4] = byte(utils.Clamp01(float64(rgb[0][i]))*255 + .5)
			out[i*4+1] = byte(utils.Clamp01(float64(rgb[1][i]))*255 + .5)
			out[i*4+2] = byte(utils.Clamp01(float64(rgb[2][i]))*255 + .5)
			out[i*4+3] = 255
		}
	})
	return out, nil
}

// blendOverlay combines a single tinted overlay image onto buf in place,
// aligned/stretched to the reference grid, using a highlight-protected additive
// blend: out = base + layer - k*base*layer, where k = settings.HighlightProtect.
// k=1 is a screen blend (soft, never clips); k=0 is pure additive (keeps the
// most overlay detail but can clip in bright regions).
func blendOverlay(buf []byte, overlay, ref *models.LoadedImage, settings models.OrangeLayerState) {
	blendOverlayCtx(context.Background(), buf, overlay, ref, settings)
}

func blendOverlayCtx(ctx context.Context, buf []byte, overlay, ref *models.LoadedImage, settings models.OrangeLayerState) {
	if overlay == nil || ref == nil {
		return
	}
	opacity := settings.Opacity
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}
	if opacity == 0 {
		return
	}
	k := settings.HighlightProtect
	if k < 0 {
		k = 0
	} else if k > 1 {
		k = 1
	}

	overlayData := stretchForReferenceGrid(ctx, overlay, ref)
	rTint := float64(settings.ColorR) / 255
	gTint := float64(settings.ColorG) / 255
	bTint := float64(settings.ColorB) / 255

	blendChannel := func(base byte, layerF float64) byte {
		baseF := float64(base) / 255
		out := baseF + layerF - k*baseF*layerF
		return byte(utils.Clamp01(out)*255 + 0.5)
	}
	// Only pixels with all three color bytes inside buf are blended.
	n := min(len(overlayData.Pixels), (len(buf)+1)/4)
	parallel.Range(n, func(start, end int) {
		for i := start; i < end; i++ {
			idx := i * 4
			strength := utils.Clamp01(float64(overlayData.Pixels[i])) * opacity
			buf[idx] = blendChannel(buf[idx], strength*rTint)
			buf[idx+1] = blendChannel(buf[idx+1], strength*gTint)
			buf[idx+2] = blendChannel(buf[idx+2], strength*bTint)
		}
	})
}

// ComposeRGBFloat32 returns per-channel float32 pixels (values in [0,1]) for
// the three loaded images, aligned and stretched to the green reference grid.
// Channel order: r, g, b matching imgs[2], imgs[1], imgs[0].
func ComposeRGBFloat32(imgs []*models.LoadedImage) (r, g, b []float32, width, height int) {
	if len(imgs) < 3 || imgs[0] == nil || imgs[1] == nil || imgs[2] == nil {
		return nil, nil, nil, 0, 0
	}
	ref := imgs[1]
	rData := stretchForReferenceGrid(context.Background(), imgs[2], ref)
	gData := stretchForReferenceGrid(context.Background(), ref, ref)
	bData := stretchForReferenceGrid(context.Background(), imgs[0], ref)
	return rData.Pixels, gData.Pixels, bData.Pixels, ref.HDU.Data.Width, ref.HDU.Data.Height
}

// ApplyRGBLevelsFloat32 applies RGB level adjustments to float32 channel data.
// Input pixels are expected in [0,1]; levels.Min/Max are in the 0-255 scale
// used by the 8-bit pipeline. Returns new slices with values clamped to [0,1].
func ApplyRGBLevelsFloat32(r, g, b []float32, levels *models.RgbLevels) ([]float32, []float32, []float32) {
	channels := [3][]float32{r, g, b}
	out := [3][]float32{}
	for c := 0; c < 3; c++ {
		src := channels[c]
		dst := make([]float32, len(src))
		minF := float32(levels.Min[c]) / 255
		maxF := float32(levels.Max[c]) / 255
		rng := maxF - minF
		if rng <= 0 {
			out[c] = dst // zero-filled
			continue
		}
		for i, v := range src {
			scaled := (v - minF) / rng
			if scaled < 0 {
				scaled = 0
			} else if scaled > 1 {
				scaled = 1
			}
			dst[i] = scaled
		}
		out[c] = dst
	}
	return out[0], out[1], out[2]
}

func ImageDataForReferenceGrid(img, ref *models.LoadedImage) fitsio.ImageData {
	return ImageDataForReferenceGridCtx(context.Background(), img, ref)
}

func ImageDataForReferenceGridCtx(ctx context.Context, img, ref *models.LoadedImage) fitsio.ImageData {
	if img == nil || ref == nil {
		return fitsio.ImageData{}
	}
	// A baked Compose rotation changes the pixel coordinate system without
	// rewriting WCS headers. Do not use those stale headers to warp either the
	// rotated channel or a rotated reference grid.
	skipWCS := img.Rotation90 != 0 || ref.Rotation90 != 0
	if img == ref || (!skipWCS && sharedDrizzleGrid(img, ref)) {
		return fitsio.ImageData{
			Width:  img.HDU.Data.Width,
			Height: img.HDU.Data.Height,
			Pixels: append([]float32(nil), img.HDU.Data.Pixels...),
		}
	}

	if !skipWCS {
		alignedPixels, _, err := AlignChannelUsingWCSCtx(
			ctx,
			img.HDU.Data.Pixels,
			img.HDU.Data.Width,
			img.HDU.Data.Height,
			img.HDU.Header,
			ref.HDU.Data.Pixels,
			ref.HDU.Data.Width,
			ref.HDU.Data.Height,
			ref.HDU.Header,
		)
		if err == nil {
			return fitsio.ImageData{Width: ref.HDU.Data.Width, Height: ref.HDU.Data.Height, Pixels: alignedPixels}
		}
		// A cancelled WCS align is not a failed one: stop instead of paying
		// for the resize/copy fallback the caller will discard.
		if ctx.Err() != nil {
			return fitsio.ImageData{}
		}
	}

	if img.HDU.Data.Width != ref.HDU.Data.Width || img.HDU.Data.Height != ref.HDU.Data.Height {
		resized := ResizeChannel(img.HDU.Data.Pixels, img.HDU.Data.Width, img.HDU.Data.Height, ref.HDU.Data.Width, ref.HDU.Data.Height)
		return fitsio.ImageData{Width: ref.HDU.Data.Width, Height: ref.HDU.Data.Height, Pixels: resized}
	}

	return fitsio.ImageData{
		Width:  img.HDU.Data.Width,
		Height: img.HDU.Data.Height,
		Pixels: append([]float32(nil), img.HDU.Data.Pixels...),
	}
}

func StretchedImageDataForReferenceGrid(img, ref *models.LoadedImage) fitsio.ImageData {
	return stretchForReferenceGrid(context.Background(), img, ref)
}

func stretchForReferenceGrid(ctx context.Context, img, ref *models.LoadedImage) fitsio.ImageData {
	if img == nil || ref == nil {
		return fitsio.ImageData{}
	}
	if img.StarTreatment != nil {
		// The gentler star stretch is defined at source-grid positions, so a
		// treated source is stretched on its own grid and the stretched result
		// is resampled. On a shared grid this is exact; otherwise the order
		// (stretch, then resample) differs from the untreated path by the
		// bilinear interpolation of an already-stretched sample, matching the
		// disk compositor, which also treats at the sampled source position.
		treated, err := TreatedStretchForSource(ctx, img)
		// Cancellation is not a failed treatment; do not fall through to the
		// full untreated stretch for a superseded render.
		if ctx.Err() != nil {
			return fitsio.ImageData{}
		}
		if err == nil {
			if img == ref || sharedDrizzleGrid(img, ref) {
				return treated
			}
			clone := *img
			clone.HDU = img.HDU
			clone.HDU.Data = treated
			return ImageDataForReferenceGridCtx(ctx, &clone, ref)
		}
		debuglog.Log(fmt.Sprintf("stretchForReferenceGrid: star treatment ignored: %v", err))
	}
	if img == ref || sharedDrizzleGrid(img, ref) {
		data, _ := ApplyStretchParallel(img)
		return data
	}
	raw := ImageDataForReferenceGridCtx(ctx, img, ref)
	if ctx.Err() != nil {
		return fitsio.ImageData{}
	}
	clone := *img
	clone.HDU = img.HDU
	clone.HDU.Data = raw
	data, _ := ApplyStretchParallel(&clone)
	return data
}

// StretchForDisplay is ApplyStretchParallel with the source's star treatment
// applied when one is attached and current. The clip mask is still produced
// from the ordinary stretch when ShowClip is set; a stale treatment renders
// untreated, as in the compositors.
func StretchForDisplay(img *models.LoadedImage) (fitsio.ImageData, []byte) {
	if img == nil || img.StarTreatment == nil {
		return ApplyStretchParallel(img)
	}
	treated, err := TreatedStretchForSource(context.Background(), img)
	if err != nil {
		debuglog.Log(fmt.Sprintf("StretchForDisplay: star treatment ignored: %v", err))
		return ApplyStretchParallel(img)
	}
	var mask []byte
	if img.ShowClip {
		_, mask = ApplyStretchParallel(img)
	}
	return treated, mask
}

// TreatedStretchForSource renders a source through its attached star
// treatment on its own grid. It fails, rather than falling back, when the
// treatment was prepared for other stretch settings or another grid.
func TreatedStretchForSource(ctx context.Context, img *models.LoadedImage) (fitsio.ImageData, error) {
	if img == nil || img.StarTreatment == nil {
		return fitsio.ImageData{}, fmt.Errorf("no star treatment attached")
	}
	t := img.StarTreatment
	if !t.MatchesStretch(*img) {
		return fitsio.ImageData{}, fmt.Errorf("star treatment was prepared for different stretch settings")
	}
	w, h := img.HDU.Data.Width, img.HDU.Data.Height
	if tw, th := t.SourceSize(); tw != w || th != h {
		return fitsio.ImageData{}, fmt.Errorf("star treatment was prepared on a %dx%d grid, source is %dx%d", tw, th, w, h)
	}
	if len(img.HDU.Data.Pixels) != w*h {
		return fitsio.ImageData{}, fmt.Errorf("source pixel count does not match its dimensions")
	}
	out := make([]float32, w*h)
	numWorkers := max(1, runtime.NumCPU())
	rowsPer := (h + numWorkers - 1) / numWorkers
	var wg sync.WaitGroup
	for y0 := 0; y0 < h; y0 += rowsPer {
		y1 := min(h, y0+rowsPer)
		wg.Add(1)
		go func(y0, y1 int) {
			defer wg.Done()
			for y := y0; y < y1; y++ {
				if ctx.Err() != nil {
					return
				}
				row := img.HDU.Data.Pixels[y*w : (y+1)*w]
				for x, v := range row {
					out[y*w+x] = t.TreatedStretch(v, float64(x), float64(y))
				}
			}
		}(y0, y1)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return fitsio.ImageData{}, err
	}
	return fitsio.ImageData{Width: w, Height: h, Pixels: out}, nil
}

func sharedDrizzleGrid(img, ref *models.LoadedImage) bool {
	if img == nil || ref == nil {
		return false
	}
	if img.HDU.Data.Width != ref.HDU.Data.Width || img.HDU.Data.Height != ref.HDU.Data.Height {
		return false
	}
	imgScale, ok1 := fitsio.HeaderFloat(img.HDU.Header, "DRIZSCAL")
	refScale, ok2 := fitsio.HeaderFloat(ref.HDU.Header, "DRIZSCAL")
	imgOffX, ok3 := fitsio.HeaderFloat(img.HDU.Header, "ORIGOFFX")
	refOffX, ok4 := fitsio.HeaderFloat(ref.HDU.Header, "ORIGOFFX")
	imgOffY, ok5 := fitsio.HeaderFloat(img.HDU.Header, "ORIGOFFY")
	refOffY, ok6 := fitsio.HeaderFloat(ref.HDU.Header, "ORIGOFFY")
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6) {
		return false
	}
	const tol = 1e-6
	return math.Abs(imgScale-refScale) <= tol &&
		math.Abs(imgOffX-refOffX) <= tol &&
		math.Abs(imgOffY-refOffY) <= tol
}

func ApplyRGBLevels(buf []byte, levels *models.RgbLevels) []byte {
	if buf == nil || levels == nil {
		return buf
	}
	// A byte has 256 possible values, so the level mapping is computed once
	// per value and channel instead of once per pixel.
	var lut [3][256]byte
	for c := 0; c < 3; c++ {
		minV := levels.Min[c]
		maxV := levels.Max[c]
		for v := 0; v < 256; v++ {
			if maxV <= minV {
				lut[c][v] = clampByte(maxV)
				continue
			}
			val := float64(v)
			if val < minV {
				val = minV
			}
			if val > maxV {
				val = maxV
			}
			lut[c][v] = clampByte((val - minV) / (maxV - minV) * 255)
		}
	}
	parallel.Range(len(buf)/4, func(start, end int) {
		for p := start; p < end; p++ {
			i := p * 4
			buf[i] = lut[0][buf[i]]
			buf[i+1] = lut[1][buf[i+1]]
			buf[i+2] = lut[2][buf[i+2]]
			buf[i+3] = 255
		}
	})
	return buf
}

// HistogramRGB returns per-channel statistics of an RGBA byte buffer. The
// histogram is counted in parallel; mean and standard deviation are then
// computed from the 256 bins, which is exact for the mean (integer sums) and
// equal to the per-pixel sum up to floating-point rounding for the deviation.
func HistogramRGB(buf []byte) [3]histogram.Stats {
	var stats [3]histogram.Stats
	pixels := len(buf) / 4
	if pixels == 0 {
		return stats
	}
	parts := make([][3][256]int, parallel.NumChunks(pixels))
	parallel.Chunks(pixels, func(chunk, start, end int) {
		h := &parts[chunk]
		for p := start; p < end; p++ {
			i := p * 4
			h[0][buf[i]]++
			h[1][buf[i+1]]++
			h[2][buf[i+2]]++
		}
	})
	for i := range parts {
		for c := 0; c < 3; c++ {
			for v, n := range parts[i][c] {
				stats[c].Hist[v] += n
			}
		}
	}
	for c := 0; c < 3; c++ {
		stats[c].Count = pixels
		stats[c].Min = 0
		stats[c].Max = 255
		stats[c].Mean, stats[c].Std = byteHistogramMoments(stats[c].Hist, pixels)
	}
	return stats
}

// byteHistogramMoments returns the mean and standard deviation of count byte
// values described by their histogram.
func byteHistogramMoments(hist [256]int, count int) (mean, std float64) {
	if count <= 0 {
		return 0, 0
	}
	var sum float64
	for v, n := range hist {
		sum += float64(v) * float64(n)
	}
	mean = sum / float64(count)
	var variance float64
	for v, n := range hist {
		diff := float64(v) - mean
		variance += diff * diff * float64(n)
	}
	return mean, math.Sqrt(variance / float64(count))
}

// SmartLevels returns initial stretch values for astronomical FITS data.
//
// For the current ApplyStretchParallel implementation, keep these paired:
//
//	black      == background
//	white      == peak
//
// That avoids fighting between the pre-clamp step and the stretch step.
func SmartLevels(pixels []float32) (black, white, background, peak float64) {
	if len(pixels) == 0 {
		return 0, 1, 0, 1
	}

	values := finiteSample(pixels, 1_000_000)
	if len(values) == 0 {
		return 0, 1, 0, 1
	}

	sort.Float64s(values)

	q001 := percentileSorted(values, 0.01)
	q01 := percentileSorted(values, 0.1)
	q50 := percentileSorted(values, 50.0)
	q995 := percentileSorted(values, 99.5)
	q998 := percentileSorted(values, 99.8)
	q999 := percentileSorted(values, 99.9)

	bg, _ := EstimateBackground(pixels)
	if math.IsNaN(bg) || math.IsInf(bg, 0) {
		bg = q50
	}

	sigma := robustSigma(values, bg)

	// Put the background/black point just below the estimated sky.
	// This preserves faint signal above the background without letting
	// extreme low outliers define the black point.
	background = bg - 0.5*sigma

	// Do not let a few extreme negative pixels pull the black point too far down.
	if background < q01 {
		background = q01
	}

	// But if the image has an unusually tight distribution, avoid collapse.
	if background >= bg {
		background = q001
	}

	// Peak controls where the stretch reaches white.
	// 99.8 is usually a good initial compromise:
	//   lower  = brighter faint nebulosity, more saturated stars
	//   higher = less saturation, dimmer faint structure
	peak = q998

	// If 99.8 is too close to the background, fall back to 99.9 or 99.5.
	if peak <= background {
		peak = q999
	}
	if peak <= background {
		peak = q995
	}
	if peak <= background {
		peak = background + 1
	}

	black = background
	white = peak

	return black, white, background, peak
}

func finiteSample(pixels []float32, maxSamples int) []float64 {
	if maxSamples <= 0 {
		maxSamples = 1_000_000
	}

	stride := 1
	if len(pixels) > maxSamples {
		stride = (len(pixels) + maxSamples - 1) / maxSamples
	}

	values := make([]float64, 0, minInt(len(pixels)/stride+1, maxSamples))

	for i := 0; i < len(pixels); i += stride {
		v := float64(pixels[i])
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		values = append(values, v)
	}

	return values
}

func percentileSorted(sorted []float64, pct float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}

	if pct <= 0 {
		return sorted[0]
	}
	if pct >= 100 {
		return sorted[n-1]
	}

	pos := (pct / 100.0) * float64(n-1)
	i := int(math.Floor(pos))
	f := pos - float64(i)

	if i >= n-1 {
		return sorted[n-1]
	}

	return sorted[i]*(1.0-f) + sorted[i+1]*f
}

func robustSigma(sortedValues []float64, center float64) float64 {
	if len(sortedValues) == 0 {
		return 1
	}

	deviations := make([]float64, len(sortedValues))
	for i, v := range sortedValues {
		deviations[i] = math.Abs(v - center)
	}

	sort.Float64s(deviations)

	medianAbsDeviation := percentileSorted(deviations, 50.0)
	sigma := 1.4826 * medianAbsDeviation

	if sigma > 0 && !math.IsNaN(sigma) && !math.IsInf(sigma, 0) {
		return sigma
	}

	// Fallback if the image is very flat.
	q16 := percentileSorted(sortedValues, 16.0)
	q84 := percentileSorted(sortedValues, 84.0)
	sigma = (q84 - q16) / 2.0

	if sigma > 0 && !math.IsNaN(sigma) && !math.IsInf(sigma, 0) {
		return sigma
	}

	return 1
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func AutoLevels(pixels []float32) (float64, float64) {
	if len(pixels) == 0 {
		return 0, 1
	}
	var min, max float64
	initialized := false
	for _, v := range pixels {
		fv := float64(v)
		if math.IsNaN(fv) || math.IsInf(fv, 0) {
			continue
		}
		if !initialized {
			min, max = fv, fv
			initialized = true
		} else {
			if fv < min {
				min = fv
			}
			if fv > max {
				max = fv
			}
		}
	}
	if !initialized {
		return 0, 1
	}
	if min == max {
		max = min + 1
	}
	return min, max
}

func ToGrayRGBA(data fitsio.ImageData, mask []byte) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, data.Width, data.Height))
	parallel.Range(len(data.Pixels), func(start, end int) {
		for i := start; i < end; i++ {
			idx := i * 4
			var maskVal byte
			if mask != nil && i < len(mask) {
				maskVal = mask[i]
			}
			switch maskVal {
			case 1:
				img.Pix[idx], img.Pix[idx+1], img.Pix[idx+2] = 0, 0, 255
			case 2:
				img.Pix[idx], img.Pix[idx+1], img.Pix[idx+2] = 0, 255, 0
			case 3:
				img.Pix[idx], img.Pix[idx+1], img.Pix[idx+2] = 255, 0, 0
			default:
				b := byte(utils.Clamp01(float64(data.Pixels[i])) * 255)
				img.Pix[idx], img.Pix[idx+1], img.Pix[idx+2] = b, b, b
			}
			img.Pix[idx+3] = 255
		}
	})
	return img
}

// StretchToGrayRGBA renders img to a gray RGBA image with the same bytes as
// ApplyStretchParallel followed by ToGrayRGBA, but without the intermediate
// float32 copy of the image: each pixel is stretched and written straight to
// the RGBA buffer. Clip overlays and histogram equalization need the whole
// stretched image, so those take the two-step path.
func StretchToGrayRGBA(img *models.LoadedImage) *image.RGBA {
	if img.ShowClip || img.Mode == stretch.HistEq {
		stretched, mask := ApplyStretchParallel(img)
		return ToGrayRGBA(stretched, mask)
	}
	data := img.HDU.Data
	width, height := data.Width, data.Height
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	if width <= 0 || height <= 0 {
		return out
	}
	scalar := stretch.NewScalar(img.StretchParams())
	parallelRows(0, height, func(y int) {
		start := y * width
		if start >= len(data.Pixels) {
			return
		}
		row := data.Pixels[start:min(start+width, len(data.Pixels))]
		pix := out.Pix[start*4:]
		for x, raw := range row {
			var result float64
			if v := float64(raw); !math.IsNaN(v) && !math.IsInf(v, 0) {
				result = scalar.Eval(v)
				if math.IsNaN(result) || math.IsInf(result, 0) || result < 0 {
					result = 0
				}
				if result > 1.0 {
					result = 1.0
				}
			}
			// The float32 round trip matches the stretched image the
			// two-step path stores before converting to bytes.
			b := byte(utils.Clamp01(float64(float32(result))) * 255)
			idx := x * 4
			pix[idx], pix[idx+1], pix[idx+2], pix[idx+3] = b, b, b, 255
		}
	})
	return out
}

func FlipImageData(data fitsio.ImageData) fitsio.ImageData {
	w, h := data.Width, data.Height
	temp := make([]float32, w)
	for y := 0; y < h/2; y++ {
		copy(temp, data.Pixels[y*w:(y+1)*w])
		copy(data.Pixels[y*w:(y+1)*w], data.Pixels[(h-1-y)*w:(h-y)*w])
		copy(data.Pixels[(h-1-y)*w:(h-y)*w], temp)
	}
	return data
}

func FlipMask(mask []byte, w, h int) []byte {
	if mask == nil {
		return nil
	}
	temp := make([]byte, w)
	for y := 0; y < h/2; y++ {
		copy(temp, mask[y*w:(y+1)*w])
		copy(mask[y*w:(y+1)*w], mask[(h-1-y)*w:(h-y)*w])
		copy(mask[(h-1-y)*w:(h-y)*w], temp)
	}
	return mask
}

func FlipRGBA(buf []byte, w, h int) []byte {
	row := w * 4
	temp := make([]byte, row)
	for y := 0; y < h/2; y++ {
		copy(temp, buf[y*row:(y+1)*row])
		copy(buf[y*row:(y+1)*row], buf[(h-1-y)*row:(h-y)*row])
		copy(buf[(h-1-y)*row:(h-y)*row], temp)
	}
	return buf
}

// RotateImageData90CW returns data rotated one quarter-turn clockwise. The
// output dimensions are swapped and the source pixels are left untouched.
func RotateImageData90CW(data fitsio.ImageData) fitsio.ImageData {
	w, h := data.Width, data.Height
	if w <= 0 || h <= 0 || len(data.Pixels) == 0 {
		return data
	}
	out := make([]float32, w*h)
	// Iterate output rows: each worker then writes one contiguous row and
	// rows never overlap. Output row x holds source column x, bottom to top.
	parallelRows(0, w, func(x int) {
		row := out[x*h : (x+1)*h]
		for y := 0; y < h; y++ {
			row[h-1-y] = data.Pixels[y*w+x]
		}
	})
	data.Width, data.Height = h, w
	data.Pixels = out
	return data
}

func ResizeChannel(pixels []float32, oldW, oldH, newW, newH int) []float32 {
	if oldW <= 0 || oldH <= 0 || newW <= 0 || newH <= 0 || oldW > len(pixels)/oldH || newW > int(^uint(0)>>1)/newH {
		return nil
	}
	out := make([]float32, newW*newH)
	xRatio := float64(oldW) / float64(newW)
	yRatio := float64(oldH) / float64(newH)
	parallelRows(0, newH, func(y int) {
		for x := 0; x < newW; x++ {
			px := float64(x) * xRatio
			py := float64(y) * yRatio
			xBase := int(px)
			yBase := int(py)
			xDiff := px - float64(xBase)
			yDiff := py - float64(yBase)
			idx := yBase*oldW + xBase
			if xBase >= oldW-1 || yBase >= oldH-1 {
				if finite(float64(pixels[idx])) {
					out[y*newW+x] = pixels[idx]
				} else {
					out[y*newW+x] = float32(math.NaN())
				}
				continue
			}
			a := float64(pixels[idx])
			b := float64(pixels[idx+1])
			c := float64(pixels[(yBase+1)*oldW+xBase])
			d := float64(pixels[(yBase+1)*oldW+xBase+1])
			if !finite(a) || !finite(b) || !finite(c) || !finite(d) {
				if !finite(a) {
					out[y*newW+x] = float32(math.NaN())
				} else {
					out[y*newW+x] = float32(a)
				}
				continue
			}
			out[y*newW+x] = float32(a*(1-xDiff)*(1-yDiff) + b*xDiff*(1-yDiff) + c*(1-xDiff)*yDiff + d*xDiff*yDiff)
		}
	})
	return out
}

func GetPixelScale(headerLines []string) float64 {
	getVal := func(keys ...string) (float64, bool) {
		for _, line := range headerLines {
			for _, key := range keys {
				if len(line) >= len(key) && line[:len(key)] == key {
					parts := strings.SplitN(line, "=", 2)
					if len(parts) == 2 {
						valStr := strings.SplitN(parts[1], "/", 2)[0]
						valStr = strings.TrimSpace(valStr)
						if v, err := strconv.ParseFloat(valStr, 64); err == nil {
							return v, true
						}
					}
				}
			}
		}
		return 0, false
	}
	cd11, ok11 := getVal("CD1_1")
	cd21, ok21 := getVal("CD2_1")
	if ok11 && ok21 {
		return math.Sqrt(cd11*cd11+cd21*cd21) * 3600.0
	}
	cdelt1, okDelt := getVal("CDELT1")
	if okDelt {
		return math.Abs(cdelt1) * 3600.0
	}
	pixscale, okPix := getVal("PIXSCALE")
	if okPix {
		return pixscale
	}
	return 1.0
}

func clampByte(v float64) byte {
	if v < 0 {
		v = 0
	}
	if v > 255 {
		v = 255
	}
	return byte(math.Round(v))
}
