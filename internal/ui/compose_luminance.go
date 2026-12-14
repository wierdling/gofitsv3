package ui

import (
	"context"
	"errors"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/widget"

	"gofitsv3/internal/models"
	"gofitsv3/internal/processing"
)

// composeLuminanceStep is the LRGB stage of one in-memory render. With a
// luminance layer it injects that layer; otherwise it applies the synthetic
// recipe from the LRGB settings.
type composeLuminanceStep struct {
	// layer is the luminance layer's rendered source (fitted alignment and
	// Manual Offset applied), nil when no luminance layer is active.
	layer *models.LoadedImage
	// weight is the layer's L contribution (its Opacity), in [0,1].
	weight float64
	// ref is Channel 2, which defines the composite grid.
	ref      *models.LoadedImage
	settings models.LRGBSettings
}

// newComposeLuminanceStep resolves the luminance input of a render. rendered
// holds the aligned and offset sources, composeSources the (optionally
// PSF-matched) sources whose Channel 2 defines the output grid.
func newComposeLuminanceStep(rendered, composeSources []*models.LoadedImage, layers []*overlayLayer, settings models.LRGBSettings) composeLuminanceStep {
	step := composeLuminanceStep{settings: settings}
	if len(composeSources) > 1 {
		step.ref = composeSources[1]
	}
	if _, lum := splitComposeLuminanceLayer(layers); lum != nil && lum.idx >= 0 && lum.idx < len(rendered) && rendered[lum.idx] != nil {
		step.layer = rendered[lum.idx]
		step.weight = min(max(lum.settings.Opacity, 0), 1)
	}
	return step
}

// usesLayer reports whether a luminance layer changes the composite.
func (s composeLuminanceStep) usesLayer() bool {
	return s.layer != nil && s.weight > 0
}

// layerConfig is the LRGB recipe of a luminance layer: the layer's Opacity is
// the L contribution; chrominance smoothing comes from the LRGB settings when
// LRGB Combination is enabled.
func (s composeLuminanceStep) layerConfig() processing.LRGBConfig {
	cfg := processing.LRGBConfig{LuminanceWeight: s.weight, UseDedicatedLuminance: true}
	if s.settings.Enabled {
		cfg.ChrominanceSmoothing = s.settings.ChrominanceSmoothing
	}
	return cfg
}

// layerLuminance returns the luminance layer stretched with its own settings
// on the Channel 2 grid.
func (s composeLuminanceStep) layerLuminance(ctx context.Context, w, h int) ([]float32, error) {
	ld := processing.StretchedImageDataForReferenceGrid(s.layer, s.ref)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ld.Width != w || ld.Height != h || len(ld.Pixels) < w*h {
		return nil, errors.New("luminance layer does not match the composite grid")
	}
	return ld.Pixels, nil
}

// applyPlanes applies the LRGB stage to float R, G, B planes (weighted
// composition).
func (s composeLuminanceStep) applyPlanes(ctx context.Context, rgb [3][]float32, w, h int) ([3][]float32, error) {
	var l []float32
	var cfg processing.LRGBConfig
	switch {
	case s.layer != nil:
		if !s.usesLayer() {
			return rgb, nil
		}
		var err error
		if l, err = s.layerLuminance(ctx, w, h); err != nil {
			return rgb, err
		}
		cfg = s.layerConfig()
	case s.settings.Enabled:
		cfg = processing.LRGBConfig{
			LuminanceWeight: s.settings.LuminanceWeight, ChrominanceSmoothing: s.settings.ChrominanceSmoothing,
			SyntheticWeights: s.settings.SyntheticWeights,
		}
	default:
		return rgb, nil
	}
	planes, err := processing.ComposeLRGB(ctx, rgb[0], rgb[1], rgb[2], l, w, h, cfg)
	if err != nil {
		return rgb, err
	}
	return [3][]float32{planes[:w*h], planes[w*h : 2*w*h], planes[2*w*h:]}, nil
}

// applyRGBA applies the LRGB stage to a rendered RGBA composite (artistic
// composition).
func (s composeLuminanceStep) applyRGBA(ctx context.Context, b []byte, w, h int) ([]byte, error) {
	switch {
	case s.layer != nil:
		if !s.usesLayer() || b == nil {
			return b, nil
		}
		l, err := s.layerLuminance(ctx, w, h)
		if err != nil {
			return nil, err
		}
		return processing.ApplyDedicatedLToRGBA(b, l, w, h, w, h, s.layerConfig())
	case s.settings.Enabled:
		b = processing.ApplyLRGBToRGBA(b, w, h, processing.LRGBConfig{LuminanceWeight: s.settings.LuminanceWeight, ChrominanceSmoothing: s.settings.ChrominanceSmoothing, SyntheticWeights: s.settings.SyntheticWeights})
	}
	return b, nil
}

// Role names shown in the layer window.
const (
	overlayRoleColourLabel    = "Colour"
	overlayRoleLuminanceLabel = "Luminance"
)

func overlayRoleLabel(role string) string {
	if role == models.OverlayRoleLuminance {
		return overlayRoleLuminanceLabel
	}
	return overlayRoleColourLabel
}

func overlayRoleFromLabel(label string) string {
	if label == overlayRoleLuminanceLabel {
		return models.OverlayRoleLuminance
	}
	return ""
}

// overlayOpacityLabel names the layer's Opacity control: for a luminance
// layer it is the L contribution of the LRGB combination.
func overlayOpacityLabel(role string) string {
	if role == models.OverlayRoleLuminance {
		return "L contribution"
	}
	return "Opacity"
}

// windowTitle is the layer window's title; it names the luminance role.
func (l *overlayLayer) windowTitle() string {
	if l.settings.IsLuminance() {
		return l.name + " Image (Luminance)"
	}
	return l.name + " Image"
}

// layerRoleBlocked reports why layer l (nil for a layer about to be added)
// cannot take role, or nil when it can. Only one layer may be the luminance
// layer.
func (ws *composeWorkspace) layerRoleBlocked(l *overlayLayer, role string) error {
	if role != models.OverlayRoleLuminance {
		return nil
	}
	for _, other := range ws.overlayLayers {
		if other != nil && other != l && other.settings.IsLuminance() {
			return fmt.Errorf("%s is already the luminance layer. Set it to %s or close it first.", other.name, overlayRoleColourLabel)
		}
	}
	return nil
}

// setLayerRole changes a layer's role and calls refresh when the role
// changed. It returns an error, leaving the layer untouched, when the role is
// not allowed.
func (ws *composeWorkspace) setLayerRole(l *overlayLayer, role string, refresh func()) error {
	if role != models.OverlayRoleLuminance {
		role = ""
	}
	if l == nil || l.settings.Role == role {
		return nil
	}
	if err := ws.layerRoleBlocked(l, role); err != nil {
		return err
	}
	l.settings.Role = role
	if refresh != nil {
		refresh()
	}
	return nil
}

// layerRoleView holds the layer-window controls whose text or visibility
// depends on the layer's role.
type layerRoleView struct {
	heading      *canvas.Text
	opacityLabel *widget.Label
	// tint and protect are the colour and Highlight Protect controls, which
	// do not apply to a luminance layer.
	tint, protect fyne.CanvasObject
}

// show updates the controls and the window title for the layer's role.
func (v layerRoleView) show(l *overlayLayer) {
	lum := l.settings.IsLuminance()
	v.heading.Text = "Overlay"
	if lum {
		v.heading.Text = overlayRoleLuminanceLabel
	}
	v.heading.Refresh()
	v.opacityLabel.SetText(overlayOpacityLabel(l.settings.Role))
	if lum {
		v.tint.Hide()
		v.protect.Hide()
	} else {
		v.tint.Show()
		v.protect.Show()
	}
	if l.win != nil {
		l.win.SetTitle(l.windowTitle())
	}
}

// legacyLuminanceBlinkID identifies the luminance layer created from a
// project's former Dedicated L input.
const legacyLuminanceBlinkID = "overlay-dedicated-l"

// migrateDedicatedLToLayer converts the Dedicated L input of an older project
// into a luminance layer and clears the legacy fields. The layer keeps the
// saved stretch state; its L contribution is the old luminance weight, or 0
// when LRGB Combination was disabled (Dedicated L was not applied then). A
// project that already has a luminance layer keeps it and drops the legacy
// input.
func migrateDedicatedLToLayer(layers []models.OrangeLayerState, lrgb models.LRGBSettings) ([]models.OrangeLayerState, models.LRGBSettings) {
	path := lrgb.DedicatedLPath
	state := lrgb.DedicatedLState
	lrgb.DedicatedLPath = ""
	lrgb.DedicatedLState = models.ChannelState{}
	if path == "" {
		return layers, lrgb
	}
	for _, l := range layers {
		if l.IsLuminance() {
			return layers, lrgb
		}
	}
	layer := defaultOverlayLayerSettings(len(layers))
	layer.Role = models.OverlayRoleLuminance
	layer.BlinkID = legacyLuminanceBlinkID
	layer.Open = true
	layer.Channel = state
	layer.Channel.Path = path
	layer.Opacity = 0
	if lrgb.Enabled {
		layer.Opacity = min(max(lrgb.LuminanceWeight, 0), 1)
	}
	return append(layers, layer), lrgb
}
