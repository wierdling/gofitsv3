package mosaic

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sort"

	"gofitsv3/internal/processing"
)

// AlignmentPlacement is where an input lands in reference pixels: its WCS
// mapping plus Offset, then Transform when HasTransform is set (the same
// order as plannedInput.mapPixelExact).
type AlignmentPlacement struct {
	OffsetX, OffsetY float64
	Transform        processing.AffineTransform
	HasTransform     bool
}

// PlacementOfInput is the input's current placement.
func PlacementOfInput(in Input) AlignmentPlacement {
	return AlignmentPlacement{OffsetX: in.OffsetX, OffsetY: in.OffsetY, Transform: in.ManualTransform, HasTransform: in.HasManualTransform}
}

// PlacementOfResult is the placement an applied alignment result gives.
func PlacementOfResult(r StarAlignmentResult) AlignmentPlacement {
	return AlignmentPlacement{OffsetX: r.OffsetX, OffsetY: r.OffsetY, Transform: r.ManualTransform, HasTransform: r.HasManualTransform}
}

// AlignmentPairImages are the two views of a frame and the image it was
// aligned to, resampled onto the same reference-pixel grid.
type AlignmentPairImages struct {
	// Target and Base cover the overlap of the two frames, Scale reference
	// pixels per image pixel; Box is the overlap in reference pixels
	// (minX, minY, maxX, maxY).
	Target, Base *image.Gray
	Scale        float64
	Box          [4]float64
	// TargetStamps and BaseStamps are full-resolution cut-outs centred on
	// StampCenters (reference pixels).
	TargetStamps, BaseStamps []*image.Gray
	StampCenters             [][2]float64
}

const (
	alignmentStampSize  = 48
	alignmentStampCount = 9
	// alignmentGridStep is the spacing, in output pixels, of the nodes where
	// the inverse mapping is solved exactly; it is interpolated between.
	alignmentGridStep = 16
	// alignmentMaxSubsamples caps the per-axis samples averaged into one
	// downsampled output pixel.
	alignmentMaxSubsamples = 4
)

// placedFrame is one input with its pixels and its mapping to reference
// pixels.
type placedFrame struct {
	pix  []float32
	w, h int
	fwd  func(x, y float64) (float64, float64)
	inv  processing.AffineTransform // affine approximation of fwd's inverse
}

func newPlacedFrame(in, ref Input, p AlignmentPlacement) (*placedFrame, error) {
	pix, w, h, err := inputSciencePixels(in)
	if err != nil {
		return nil, err
	}
	f, err := newPlacedGeometry(in, ref, p, w, h)
	if err != nil {
		return nil, err
	}
	f.pix = pix
	return f, nil
}

// newPlacedGeometry is a placedFrame without pixels, for footprint tests.
func newPlacedGeometry(in, ref Input, p AlignmentPlacement, w, h int) (*placedFrame, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("%s has no image size", InputLabel(in))
	}
	mapper, err := newInputMapper(in, ref)
	if err != nil {
		return nil, err
	}
	fwd := func(x, y float64) (float64, float64) {
		rx, ry := mapper.MapPixel(x, y)
		rx, ry = rx+p.OffsetX, ry+p.OffsetY
		if p.HasTransform {
			rx, ry = processing.ApplyAffineTransform(p.Transform, rx, ry)
		}
		return rx, ry
	}
	// Affine approximation from the frame's corners and centre, used as the
	// starting point of each inverse solve.
	cx, cy := float64(w)/2, float64(h)/2
	x0, y0 := fwd(cx, cy)
	x1, y1 := fwd(cx+float64(w)/4, cy)
	x2, y2 := fwd(cx, cy+float64(h)/4)
	a, b := (x1-x0)/(float64(w)/4), (x2-x0)/(float64(h)/4)
	d, e := (y1-y0)/(float64(w)/4), (y2-y0)/(float64(h)/4)
	det := a*e - b*d
	if !(math.Abs(det) > 1e-12) || math.IsNaN(x0) {
		return nil, fmt.Errorf("%s does not map onto the reference", InputLabel(in))
	}
	ia, ib, id, ie := e/det, -b/det, -d/det, a/det
	inv := processing.AffineTransform{A: ia, B: ib, D: id, E: ie, C: cx - ia*x0 - ib*y0, F: cy - id*x0 - ie*y0}
	return &placedFrame{w: w, h: h, fwd: fwd, inv: inv}, nil
}

// AlignmentOverlapArea is the area, in square reference pixels, of the
// overlap of the bounding boxes of a (at placement ap) and b (at bp) on the
// pixel grid of ref; 0 when they do not overlap or cannot be mapped. It
// reads no pixels.
func AlignmentOverlapArea(ref, a Input, ap AlignmentPlacement, b Input, bp AlignmentPlacement) float64 {
	fa, err := newPlacedGeometry(a, ref, ap, a.HDU.Data.Width, a.HDU.Data.Height)
	if err != nil {
		return 0
	}
	fb, err := newPlacedGeometry(b, ref, bp, b.HDU.Data.Width, b.HDU.Data.Height)
	if err != nil {
		return 0
	}
	ax0, ay0, ax1, ay1 := fa.footprint()
	bx0, by0, bx1, by1 := fb.footprint()
	w, h := math.Min(ax1, bx1)-math.Max(ax0, bx0), math.Min(ay1, by1)-math.Max(ay0, by0)
	if !(w > 0 && h > 0) {
		return 0
	}
	return w * h
}

// inputSciencePixels returns the input's science plane, reading it from
// disk when the input is not resident.
func inputSciencePixels(in Input) ([]float32, int, int, error) {
	if d := in.HDU.Data; len(d.Pixels) > 0 && d.Width > 0 && d.Height > 0 {
		return d.Pixels, d.Width, d.Height, nil
	}
	sci, _, _, w, h, err := loadChipFromDisk(in, false)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(sci) < w*h || w <= 0 || h <= 0 {
		return nil, 0, 0, fmt.Errorf("%s: no science pixels", InputLabel(in))
	}
	return sci, w, h, nil
}

// toSource solves fwd(x, y) = (rx, ry) by Newton iteration from the affine
// guess; ok is false when the point is off the frame or does not converge.
func (f *placedFrame) toSource(rx, ry float64) (float64, float64, bool) {
	x, y := processing.ApplyAffineTransform(f.inv, rx, ry)
	for it := 0; it < 6; it++ {
		fx, fy := f.fwd(x, y)
		ex, ey := rx-fx, ry-fy
		if math.IsNaN(ex) || math.IsNaN(ey) {
			return 0, 0, false
		}
		if ex*ex+ey*ey < 1e-6 {
			break
		}
		ax, ay := f.fwd(x+1, y)
		bx, by := f.fwd(x, y+1)
		j11, j12, j21, j22 := ax-fx, bx-fx, ay-fy, by-fy
		det := j11*j22 - j12*j21
		if !(math.Abs(det) > 1e-12) {
			return 0, 0, false
		}
		x += (j22*ex - j12*ey) / det
		y += (-j21*ex + j11*ey) / det
	}
	return x, y, x >= -0.5 && y >= -0.5 && x <= float64(f.w)-0.5 && y <= float64(f.h)-0.5
}

// bilinear samples the frame at source pixel (x, y); NaN off the frame.
func (f *placedFrame) bilinear(x, y float64) float64 {
	x0, y0 := int(math.Floor(x)), int(math.Floor(y))
	if x0 < 0 || y0 < 0 || x0+1 >= f.w || y0+1 >= f.h {
		if xi, yi := int(math.Round(x)), int(math.Round(y)); xi >= 0 && yi >= 0 && xi < f.w && yi < f.h {
			return float64(f.pix[yi*f.w+xi])
		}
		return math.NaN()
	}
	fx, fy := x-float64(x0), y-float64(y0)
	i := y0*f.w + x0
	p00, p10, p01, p11 := float64(f.pix[i]), float64(f.pix[i+1]), float64(f.pix[i+f.w]), float64(f.pix[i+f.w+1])
	return (p00*(1-fx)+p10*fx)*(1-fy) + (p01*(1-fx)+p11*fx)*fy
}

// footprint is the frame's bounding box in reference pixels.
func (f *placedFrame) footprint() (minX, minY, maxX, maxY float64) {
	minX, minY, maxX, maxY = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	const n = 16
	for k := 0; k <= n; k++ {
		t := float64(k) / n
		for _, p := range [][2]float64{{t * float64(f.w), 0}, {t * float64(f.w), float64(f.h)}, {0, t * float64(f.h)}, {float64(f.w), t * float64(f.h)}} {
			x, y := f.fwd(p[0]-0.5, p[1]-0.5)
			if math.IsNaN(x) || math.IsNaN(y) {
				continue
			}
			minX, minY = math.Min(minX, x), math.Min(minY, y)
			maxX, maxY = math.Max(maxX, x), math.Max(maxY, y)
		}
	}
	return
}

// render resamples the frame onto a w x h grid whose pixel (u, v) covers
// reference pixels [ox+u*scale, ox+(u+1)*scale) x [oy+v*scale, ...),
// averaging up to alignmentMaxSubsamples^2 samples per pixel. Pixels off the
// frame are NaN.
func (f *placedFrame) render(ox, oy, scale float64, w, h int) []float64 {
	// Source coordinates at grid nodes, solved exactly.
	gw, gh := (w+alignmentGridStep-1)/alignmentGridStep+1, (h+alignmentGridStep-1)/alignmentGridStep+1
	nodeX, nodeY := make([]float64, gw*gh), make([]float64, gw*gh)
	for j := 0; j < gh; j++ {
		for i := 0; i < gw; i++ {
			rx, ry := ox+float64(i*alignmentGridStep)*scale, oy+float64(j*alignmentGridStep)*scale
			x, y, _ := f.toSource(rx, ry)
			if math.IsNaN(x) {
				x, y = processing.ApplyAffineTransform(f.inv, rx, ry)
			}
			nodeX[j*gw+i], nodeY[j*gw+i] = x, y
		}
	}
	sub := int(math.Min(math.Ceil(scale), alignmentMaxSubsamples))
	out := make([]float64, w*h)
	for v := 0; v < h; v++ {
		for u := 0; u < w; u++ {
			sum, n := 0.0, 0
			for sv := 0; sv < sub; sv++ {
				for su := 0; su < sub; su++ {
					// Output-grid position of the sample, in node units.
					gu := (float64(u) + (float64(su)+0.5)/float64(sub)) / alignmentGridStep
					gv := (float64(v) + (float64(sv)+0.5)/float64(sub)) / alignmentGridStep
					i, j := min(int(gu), gw-2), min(int(gv), gh-2)
					tu, tv := gu-float64(i), gv-float64(j)
					k := j*gw + i
					x := (nodeX[k]*(1-tu)+nodeX[k+1]*tu)*(1-tv) + (nodeX[k+gw]*(1-tu)+nodeX[k+gw+1]*tu)*tv
					y := (nodeY[k]*(1-tu)+nodeY[k+1]*tu)*(1-tv) + (nodeY[k+gw]*(1-tu)+nodeY[k+gw+1]*tu)*tv
					if val := f.bilinear(x, y); !math.IsNaN(val) && !math.IsInf(val, 0) {
						sum += val
						n++
					}
				}
			}
			if n == 0 {
				out[v*w+u] = math.NaN()
			} else {
				out[v*w+u] = sum / float64(n)
			}
		}
	}
	return out
}

// RenderAlignmentPair resamples target (at placement tp) and base (at bp)
// onto the reference pixel grid of ref over the frames' overlap, the longer
// side at most maxSide pixels, and cuts full-resolution stamps around up to
// nine of stars (reference pixels) spread over the overlap. Each image gets
// its own percentile stretch, since the base may be in other units.
func RenderAlignmentPair(ref, target Input, tp AlignmentPlacement, base Input, bp AlignmentPlacement, stars [][2]float64, maxSide int) (*AlignmentPairImages, error) {
	if maxSide <= 0 {
		maxSide = 1000
	}
	tf, err := newPlacedFrame(target, ref, tp)
	if err != nil {
		return nil, err
	}
	bf, err := newPlacedFrame(base, ref, bp)
	if err != nil {
		return nil, err
	}
	tx0, ty0, tx1, ty1 := tf.footprint()
	bx0, by0, bx1, by1 := bf.footprint()
	minX, minY := math.Max(tx0, bx0), math.Max(ty0, by0)
	maxX, maxY := math.Min(tx1, bx1), math.Min(ty1, by1)
	if !(maxX-minX >= 8 && maxY-minY >= 8) {
		return nil, errors.New("the frame does not overlap the image it was aligned to")
	}
	scale := math.Max(1, math.Ceil(math.Max(maxX-minX, maxY-minY)/float64(maxSide)))
	w, h := int(math.Ceil((maxX-minX)/scale)), int(math.Ceil((maxY-minY)/scale))
	out := &AlignmentPairImages{Scale: scale, Box: [4]float64{minX, minY, maxX, maxY}}
	tPlane, bPlane := tf.render(minX, minY, scale, w, h), bf.render(minX, minY, scale, w, h)
	// Show only pixels both frames cover, so the blink compares like areas.
	for i := range tPlane {
		if math.IsNaN(tPlane[i]) || math.IsNaN(bPlane[i]) {
			tPlane[i], bPlane[i] = math.NaN(), math.NaN()
		}
	}
	out.Target, out.Base = stretchedGray(tPlane, w, h), stretchedGray(bPlane, w, h)

	const half = alignmentStampSize / 2
	for _, c := range pickSpreadStars(stars, minX+half, minY+half, maxX-half, maxY-half, alignmentStampCount) {
		ox, oy := c[0]-half, c[1]-half
		ts := tf.render(ox, oy, 1, alignmentStampSize, alignmentStampSize)
		bs := bf.render(ox, oy, 1, alignmentStampSize, alignmentStampSize)
		out.TargetStamps = append(out.TargetStamps, stretchedGray(ts, alignmentStampSize, alignmentStampSize))
		out.BaseStamps = append(out.BaseStamps, stretchedGray(bs, alignmentStampSize, alignmentStampSize))
		out.StampCenters = append(out.StampCenters, c)
	}
	return out, nil
}

// pickSpreadStars picks up to n stars inside the box, one per cell of a
// 3x3 grid (the star nearest the cell centre), then fills from the rest.
func pickSpreadStars(stars [][2]float64, minX, minY, maxX, maxY float64, n int) [][2]float64 {
	if maxX <= minX || maxY <= minY {
		return nil
	}
	var inside [][2]float64
	for _, s := range stars {
		if s[0] >= minX && s[0] <= maxX && s[1] >= minY && s[1] <= maxY {
			inside = append(inside, s)
		}
	}
	used := make([]bool, len(inside))
	var out [][2]float64
	for cj := 0; cj < 3; cj++ {
		for ci := 0; ci < 3; ci++ {
			cx := minX + (float64(ci)+0.5)*(maxX-minX)/3
			cy := minY + (float64(cj)+0.5)*(maxY-minY)/3
			best, bestD := -1, math.Inf(1)
			for k, s := range inside {
				if used[k] || int(3*(s[0]-minX)/(maxX-minX+1e-9)) != ci || int(3*(s[1]-minY)/(maxY-minY+1e-9)) != cj {
					continue
				}
				if d := math.Hypot(s[0]-cx, s[1]-cy); d < bestD {
					best, bestD = k, d
				}
			}
			if best >= 0 {
				used[best] = true
				out = append(out, inside[best])
			}
		}
	}
	for k, s := range inside {
		if len(out) >= n {
			break
		}
		if !used[k] {
			out = append(out, s)
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// stretchedGray maps a plane to 8-bit grey with an asinh stretch between its
// 0.5 and 99.8 percentiles; NaN pixels are black.
func stretchedGray(plane []float64, w, h int) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, w, h))
	finite := make([]float64, 0, len(plane))
	for _, v := range plane {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			finite = append(finite, v)
		}
	}
	if len(finite) == 0 {
		return img
	}
	sort.Float64s(finite)
	lo := finite[int(0.005*float64(len(finite)-1))]
	hi := finite[int(0.998*float64(len(finite)-1))]
	if !(hi > lo) {
		hi = lo + 1
	}
	const soften = 10.0
	norm := math.Asinh(soften)
	for i, v := range plane {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		t := math.Min(1, math.Max(0, (v-lo)/(hi-lo)))
		img.Pix[(i/w)*img.Stride+i%w] = uint8(math.Round(255 * math.Asinh(soften*t) / norm))
	}
	return img
}
