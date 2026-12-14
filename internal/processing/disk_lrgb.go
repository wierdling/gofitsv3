package processing

import (
	"context"
	"errors"
	"math"
	"os"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/models"
	"gofitsv3/internal/stretch"
)

// diskLuminanceOverlay returns the luminance layer of a disk render: the
// first luminance-role overlay that has an artifact, or nil.
func diskLuminanceOverlay(overlays []DiskOverlay) *DiskOverlay {
	for i := range overlays {
		if overlays[i].Settings.IsLuminance() && overlays[i].Channel.ArtifactPath != "" {
			ov := overlays[i]
			return &ov
		}
	}
	return nil
}

// diskLRGBPass is the LRGB stage of a disk-backed render. It mirrors normal
// Compose: a luminance layer with an L contribution above 0 is injected as
// dedicated luminance and takes precedence; otherwise an enabled LRGB
// Combination applies its synthetic luminance. The pass streams rows through
// lrgbRow, the kernel normal Compose uses, and never holds a full plane.
type diskLRGBPass struct {
	// active is false when the render has no LRGB stage.
	active bool
	cfg    LRGBConfig
	// luminance is the layer to prepare as L; nil for synthetic luminance.
	luminance *DiskOverlay
	ref       models.LoadedImage
	w, h      int
	// scratch is the prepared L artifact, removed by cleanup.
	scratch string
}

// newDiskLRGBPass validates the LRGB request before any raster work so an
// unsupported recipe fails with an actionable message instead of rendering
// something different from normal Compose.
func newDiskLRGBPass(req DiskComposeRequest, luminance *DiskOverlay, w, h int) (*diskLRGBPass, error) {
	pass := &diskLRGBPass{ref: req.Channels[1].Image, w: w, h: h}
	// Chrominance smoothing belongs to LRGB Combination and applies only
	// while it is enabled, with or without a luminance layer.
	smoothing := 0.0
	if req.LRGB.Enabled {
		smoothing = req.LRGB.ChrominanceSmoothing
	}
	if luminance != nil {
		weight := math.Max(0, math.Min(1, luminance.Settings.Opacity))
		if weight > 0 {
			pass.active = true
			pass.luminance = luminance
			pass.cfg = LRGBConfig{LuminanceWeight: weight, ChrominanceSmoothing: smoothing, UseDedicatedLuminance: true}
			pass.scratch = req.Output[0] + ".luminance-prepared"
		}
		return pass, nil
	}
	if !req.LRGB.Enabled {
		return pass, nil
	}
	// The UI turns a project's Dedicated L into a luminance layer on load;
	// this guards other callers that still pass the legacy path.
	if req.LRGB.DedicatedLPath != "" {
		return nil, errors.New("disk-backed Compose does not support Dedicated L; add the image as a luminance layer (Compose > Add Luminance Layer...) or use normal Compose")
	}
	if req.LRGB.LuminanceWeight > 0 {
		pass.active = true
		pass.cfg = LRGBConfig{LuminanceWeight: req.LRGB.LuminanceWeight, ChrominanceSmoothing: smoothing, SyntheticWeights: req.LRGB.SyntheticWeights}
	}
	return pass, nil
}

// cleanup removes the prepared luminance artifact on every exit path.
func (p *diskLRGBPass) cleanup() {
	if p != nil && p.scratch != "" {
		_ = os.Remove(p.scratch)
	}
}

// apply runs the LRGB stage in place on the R, G, B plane artifacts.
func (p *diskLRGBPass) apply(ctx context.Context, planes [3]string) error {
	if p == nil || !p.active {
		return nil
	}
	lPath := ""
	if p.luminance != nil {
		if err := prepareDiskLuminance(ctx, *p.luminance, p.ref, p.w, p.h, p.scratch); err != nil {
			return err
		}
		lPath = p.scratch
	}
	return applyDiskLRGB(ctx, planes, lPath, p.cfg, p.w, p.h)
}

// prepareDiskLuminance maps the luminance layer to the reference grid and
// stretches it with the layer's own settings, exactly as a colour layer is
// prepared.
func prepareDiskLuminance(ctx context.Context, lum DiskOverlay, ref models.LoadedImage, w, h int, dst string) error {
	meta := lum.Channel.Image
	applyStretch := meta.Mode != stretch.HistEq
	prepareMeta := meta
	if !applyStretch {
		prepareMeta.Mode = stretch.Linear
	}
	if err := prepareDiskChannel(ctx, lum.Channel, ref, prepareMeta, w, h, dst, applyStretch); err != nil {
		return err
	}
	if meta.Mode != stretch.HistEq {
		return nil
	}
	cdf, err := diskHistEqCDF(ctx, dst, meta)
	if err != nil {
		return err
	}
	return stretchDiskArtifact(ctx, dst, meta, cdf)
}

// chromaBlurWindow holds the horizontally blurred rows y-r..y+r of one plane
// so the vertical pass can run while the plane is streamed: 2r+1 rows, never
// the plane.
type chromaBlurWindow struct {
	k    []float64
	r, h int
	// rows is a ring: image row j lives in rows[j % len(rows)].
	rows [][]float32
	view [][]float32
}

func newChromaBlurWindow(k []float64, w, h int) *chromaBlurWindow {
	cw := &chromaBlurWindow{k: k, r: len(k) / 2, h: h, rows: make([][]float32, len(k)), view: make([][]float32, 0, len(k))}
	for i := range cw.rows {
		cw.rows[i] = make([]float32, w)
	}
	return cw
}

// put stores the horizontal pass of image row y.
func (cw *chromaBlurWindow) put(y int, raw []float32) {
	chromaBlurRow(cw.rows[y%len(cw.rows)], raw, cw.k)
}

// blurred writes the fully blurred image row y to dst. Rows max(0,y-r) to
// min(h-1,y+r) must have been put.
func (cw *chromaBlurWindow) blurred(dst []float32, y int) {
	lo, hi := maxInt(0, y-cw.r), minInt(cw.h-1, y+cw.r)
	cw.view = cw.view[:0]
	for j := lo; j <= hi; j++ {
		cw.view = append(cw.view, cw.rows[j%len(cw.rows)])
	}
	chromaBlurColumn(dst, cw.view, cw.k[lo-y+cw.r:hi-y+cw.r+1])
}

// applyDiskLRGB applies lrgbRow to the R, G, B plane artifacts in place, one
// row at a time. lPath is the prepared luminance artifact on the same grid,
// or empty for synthetic luminance. With chrominance smoothing the pass reads
// r rows ahead of the row it writes and keeps 2r+1 horizontally blurred rows
// per plane; rows are written only after every row that needs their original
// values has been read.
func applyDiskLRGB(ctx context.Context, planes [3]string, lPath string, cfg LRGBConfig, w, h int) (err error) {
	cfg = normalizeLRGBConfig(cfg)
	cfg.UseDedicatedLuminance = lPath != ""
	if cfg.LuminanceWeight == 0 {
		return nil
	}
	var lArtifact *fitsio.Float32Artifact
	var lRow []float32
	if lPath != "" {
		if lArtifact, err = fitsio.OpenFloat32ArtifactReadOnly(lPath); err != nil {
			return err
		}
		defer lArtifact.Close()
		if lArtifact.Width != w || lArtifact.Height != h {
			return errors.New("luminance artifact does not match the composite grid")
		}
		lRow = make([]float32, w)
	}
	var artifacts [3]*fitsio.Float32Artifact
	// raw holds the unsmoothed rows synthetic luminance is measured from;
	// chroma the rows that carry colour and receive the output.
	var raw, chroma [3][]float32
	for c, path := range planes {
		if artifacts[c], err = fitsio.OpenFloat32Artifact(path); err != nil {
			return err
		}
		defer closeWritableDiskArtifact(artifacts[c], &err)
		raw[c] = make([]float32, w)
		chroma[c] = raw[c]
	}
	kernel := chromaBlurKernel(cfg.ChrominanceSmoothing)
	var windows [3]*chromaBlurWindow
	if kernel != nil {
		for c := range windows {
			windows[c] = newChromaBlurWindow(kernel, w, h)
			chroma[c] = make([]float32, w)
		}
	}
	loaded := -1 // last row placed in the blur windows
	for y := 0; y < h; y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if kernel != nil {
			for last := minInt(h-1, y+len(kernel)/2); loaded < last; {
				loaded++
				for c := range raw {
					if err := artifacts[c].ReadRow(loaded, raw[c]); err != nil {
						return err
					}
					windows[c].put(loaded, raw[c])
				}
			}
			for c := range chroma {
				windows[c].blurred(chroma[c], y)
			}
		}
		// Row y has not been written yet, so this reads its original values.
		for c := range raw {
			if err := artifacts[c].ReadRow(y, raw[c]); err != nil {
				return err
			}
		}
		if lArtifact != nil {
			if err := lArtifact.ReadRow(y, lRow); err != nil {
				return err
			}
		}
		// The kernel may write its output over the chroma rows; without
		// smoothing those are the raw rows themselves.
		lrgbRow(chroma, chroma, raw, lRow, cfg)
		for c := range chroma {
			if err := artifacts[c].WriteRow(y, chroma[c]); err != nil {
				return err
			}
		}
	}
	return nil
}
