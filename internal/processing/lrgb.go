package processing

import (
	"context"
	"fmt"
	"math"
)

// ApplyLRGBToRGBA applies a weighted synthetic luminance to a preview while
// preserving chroma ratios. Dedicated L is handled by ComposeLRGB on planes.
func ApplyLRGBToRGBA(buf []byte, width, height int, cfg LRGBConfig) []byte {
	if cfg.LuminanceWeight <= 0 {
		return buf
	}
	if width <= 0 || height <= 0 || len(buf) < width*height*4 {
		return buf
	}
	pixels := width * height
	r, g, b := make([]float32, pixels), make([]float32, pixels), make([]float32, pixels)
	for i := 0; i < pixels; i++ {
		r[i] = float32(buf[i*4]) / 255
		g[i] = float32(buf[i*4+1]) / 255
		b[i] = float32(buf[i*4+2]) / 255
	}
	planes, err := ComposeLRGB(context.Background(), r, g, b, nil, width, height, cfg)
	if err != nil {
		return buf
	}
	out := append([]byte(nil), buf...)
	for i := 0; i < pixels; i++ {
		out[i*4] = lrgbByte(planes[i])
		out[i*4+1] = lrgbByte(planes[pixels+i])
		out[i*4+2] = lrgbByte(planes[2*pixels+i])
	}
	return out
}

// ApplyDedicatedLToRGBA injects a dedicated luminance plane into an already
// rendered RGB preview. The L plane is resized to the RGB reference grid when
// its source dimensions differ, matching Compose's reference-grid semantics.
func ApplyDedicatedLToRGBA(buf []byte, l []float32, lw, lh, width, height int, cfg LRGBConfig) ([]byte, error) {
	if width <= 0 || height <= 0 || len(buf) < width*height*4 || lw <= 0 || lh <= 0 || len(l) < lw*lh {
		return nil, fmt.Errorf("invalid dedicated luminance dimensions")
	}
	if lw != width || lh != height {
		l = ResizeChannel(l, lw, lh, width, height)
	}
	r := make([]float32, width*height)
	g := make([]float32, width*height)
	b := make([]float32, width*height)
	for i := range r {
		r[i] = float32(buf[i*4]) / 255
		g[i] = float32(buf[i*4+1]) / 255
		b[i] = float32(buf[i*4+2]) / 255
	}
	cfg.UseDedicatedLuminance = true
	planes, err := ComposeLRGB(context.Background(), r, g, b, l, width, height, cfg)
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), buf...)
	n := width * height
	for i := 0; i < n; i++ {
		out[i*4] = lrgbByte(planes[i])
		out[i*4+1] = lrgbByte(planes[n+i])
		out[i*4+2] = lrgbByte(planes[2*n+i])
	}
	return out, nil
}

// lrgbByte quantises a normalized [0,1] value to a byte. NaN maps to 0.
func lrgbByte(v float32) uint8 {
	if !(v > 0) {
		return 0
	}
	if v > 1 {
		return 255
	}
	return uint8(float64(v)*255 + .5)
}

// LRGBConfig controls the optional LRGB combination. Inputs and output are
// normalized float pixels in [0,1]. LuminanceWeight=0 preserves RGB output.
type LRGBConfig struct {
	LuminanceWeight       float64
	ChrominanceSmoothing  float64
	SyntheticWeights      [3]float64
	UseDedicatedLuminance bool
}

// ComposeLRGB combines RGB chrominance with a dedicated or synthetic
// luminance. Chrominance smoothing is performed before luminance injection and
// therefore does not soften the luminance detail.
func ComposeLRGB(ctx context.Context, r, g, b, l []float32, width, height int, cfg LRGBConfig) ([]float32, error) {
	n := width * height
	if width <= 0 || height <= 0 || len(r) < n || len(g) < n || len(b) < n {
		return nil, fmt.Errorf("invalid LRGB dimensions")
	}
	cfg = normalizeLRGBConfig(cfg)
	// Synthetic luminance describes the source filters, not their display
	// smoothing. Keep the original planes for that measurement while allowing
	// the working planes below to provide softened chroma.
	lumR, lumG, lumB := r, g, b
	if cfg.ChrominanceSmoothing > 0 {
		r = blurChroma(r, width, height, cfg.ChrominanceSmoothing)
		g = blurChroma(g, width, height, cfg.ChrominanceSmoothing)
		b = blurChroma(b, width, height, cfg.ChrominanceSmoothing)
	}
	if cfg.LuminanceWeight == 0 {
		out := make([]float32, 3*n)
		copy(out, r)
		copy(out[n:], g)
		copy(out[2*n:], b)
		return out, nil
	}
	if cfg.UseDedicatedLuminance && len(l) < n {
		return nil, fmt.Errorf("dedicated luminance channel is missing")
	}
	out := make([]float32, 3*n)
	for y := 0; y < height; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lo, hi := y*width, (y+1)*width
		var lRow []float32
		if cfg.UseDedicatedLuminance {
			lRow = l[lo:hi]
		}
		lrgbRow(
			[3][]float32{out[lo:hi], out[n+lo : n+hi], out[2*n+lo : 2*n+hi]},
			[3][]float32{r[lo:hi], g[lo:hi], b[lo:hi]},
			[3][]float32{lumR[lo:hi], lumG[lo:hi], lumB[lo:hi]},
			lRow, cfg)
	}
	return out, nil
}

// normalizeLRGBConfig clamps the luminance weight to [0,1] and fills in the
// default Rec. 709 synthetic weights. lrgbRow expects a normalized config.
func normalizeLRGBConfig(cfg LRGBConfig) LRGBConfig {
	if cfg.LuminanceWeight < 0 {
		cfg.LuminanceWeight = 0
	}
	if cfg.LuminanceWeight > 1 {
		cfg.LuminanceWeight = 1
	}
	if cfg.SyntheticWeights == [3]float64{} {
		cfg.SyntheticWeights = [3]float64{0.2126, 0.7152, 0.0722}
	}
	return cfg
}

// lrgbRow applies the LRGB combination to one row; it is the kernel shared by
// in-memory and disk-backed Compose. chroma holds the R, G, B rows that carry
// colour (already chroma-smoothed when smoothing is on), luma the unsmoothed
// R, G, B rows that synthetic luminance is measured from, and l the dedicated
// luminance row, read only when cfg.UseDedicatedLuminance is set. out receives
// R, G, B and may alias chroma. All rows have the same length. cfg must come
// from normalizeLRGBConfig. A zero LuminanceWeight copies chroma unchanged.
func lrgbRow(out, chroma, luma [3][]float32, l []float32, cfg LRGBConfig) {
	r, g, b := chroma[0], chroma[1], chroma[2]
	if cfg.LuminanceWeight == 0 {
		copy(out[0], r)
		copy(out[1], g)
		copy(out[2], b)
		return
	}
	for i := range r {
		lum := float64(luma[0][i])*cfg.SyntheticWeights[0] + float64(luma[1][i])*cfg.SyntheticWeights[1] + float64(luma[2][i])*cfg.SyntheticWeights[2]
		if cfg.UseDedicatedLuminance {
			lum = float64(l[i])
		}
		if lum < 0 {
			lum = 0
		}
		if lum > 1 {
			lum = 1
		}
		// Preserve each channel's chroma ratio relative to synthetic RGB luma.
		// Compare the selected synthetic/dedicated luminance with the RGB
		// luminance of the source. Using the synthetic weights for both sides
		// would make every synthetic recipe a no-op.
		base := .2126*float64(r[i]) + .7152*float64(g[i]) + .0722*float64(b[i])
		if base < 1e-6 {
			base = 1e-6
		}
		factor := 1 + cfg.LuminanceWeight*(lum/base-1)
		out[0][i] = lrgbClampUnit(float64(r[i]) * factor)
		out[1][i] = lrgbClampUnit(float64(g[i]) * factor)
		out[2][i] = lrgbClampUnit(float64(b[i]) * factor)
	}
}

func lrgbClampUnit(x float64) float32 {
	if x < 0 {
		x = 0
	}
	if x > 1 {
		x = 1
	}
	return float32(x)
}

// chromaBlurKernel returns the one-dimensional Gaussian taps of the chroma
// blur for sigma, 2r+1 values with r = round(3*sigma), or nil when the blur
// is a no-op (r < 1).
func chromaBlurKernel(sigma float64) []float64 {
	r := int(sigma*3 + 0.5)
	if r < 1 {
		return nil
	}
	k := make([]float64, 2*r+1)
	for i := range k {
		d := float64(i - r)
		k[i] = math.Exp(-(d * d) / (2 * sigma * sigma))
	}
	return k
}

// chromaBlurRow writes the horizontal pass of the chroma blur of src to dst.
// Taps that fall outside the row are dropped and the rest renormalized.
func chromaBlurRow(dst, src []float32, k []float64) {
	r := len(k) / 2
	w := len(src)
	for x := 0; x < w; x++ {
		var sum, norm float64
		for i := maxInt(0, x-r); i <= minInt(w-1, x+r); i++ {
			q := k[i-x+r]
			sum += q * float64(src[i])
			norm += q
		}
		dst[x] = float32(sum / norm)
	}
}

// chromaBlurColumn writes the vertical pass of the chroma blur to dst. rows
// are the horizontally blurred rows y-r..y+r that exist in the image, in
// order, and taps their kernel values.
func chromaBlurColumn(dst []float32, rows [][]float32, taps []float64) {
	var norm float64
	for _, q := range taps {
		norm += q
	}
	for x := range dst {
		var sum float64
		for j, row := range rows {
			sum += taps[j] * float64(row[x])
		}
		dst[x] = float32(sum / norm)
	}
}

// blurChroma applies the chroma blur, a Gaussian truncated at 3 sigma and
// renormalized at the image edges, as two separable passes. In-memory and
// disk-backed Compose share the row functions so they smooth identically.
func blurChroma(src []float32, w, h int, sigma float64) []float32 {
	k := chromaBlurKernel(sigma)
	if k == nil {
		return src
	}
	r := len(k) / 2
	horizontal := make([]float32, len(src))
	for y := 0; y < h; y++ {
		chromaBlurRow(horizontal[y*w:(y+1)*w], src[y*w:(y+1)*w], k)
	}
	out := make([]float32, len(src))
	rows := make([][]float32, 0, len(k))
	for y := 0; y < h; y++ {
		lo, hi := maxInt(0, y-r), minInt(h-1, y+r)
		rows = rows[:0]
		for j := lo; j <= hi; j++ {
			rows = append(rows, horizontal[j*w:(j+1)*w])
		}
		chromaBlurColumn(out[y*w:(y+1)*w], rows, k[lo-y+r:hi-y+r+1])
	}
	return out
}
