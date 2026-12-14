package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	fynetest "fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"gofitsv3/internal/histogram"
	"gofitsv3/internal/models"
	"gofitsv3/internal/processing"
)

func luminanceTestLayer(idx int) *overlayLayer {
	s := defaultOverlayLayerSettings(0)
	s.Role = models.OverlayRoleLuminance
	return &overlayLayer{idx: idx, settings: s}
}

func TestSplitComposeLuminanceLayer(t *testing.T) {
	colourA := &overlayLayer{idx: 3, settings: defaultOverlayLayerSettings(0)}
	colourB := &overlayLayer{idx: 6, settings: defaultOverlayLayerSettings(1)}
	lumA, lumB := luminanceTestLayer(4), luminanceTestLayer(5)

	colour, lum := splitComposeLuminanceLayer([]*overlayLayer{colourA, nil, lumA, lumB, colourB})
	if len(colour) != 2 || colour[0] != colourA || colour[1] != colourB {
		t.Fatalf("colour layers = %#v, want the two colour layers in order", colour)
	}
	if lum != lumA {
		t.Fatalf("luminance layer = %#v, want the first luminance-role layer", lum)
	}

	colour, lum = splitComposeLuminanceLayer([]*overlayLayer{colourA})
	if len(colour) != 1 || lum != nil {
		t.Fatalf("no luminance layer: colour = %d, luminance = %#v", len(colour), lum)
	}
}

func TestComposeOverlaySourcesExcludesLuminanceLayer(t *testing.T) {
	sources := []*models.LoadedImage{nil, nil, nil, {Path: "colour.fits"}, {Path: "l.fits"}}
	colour := &overlayLayer{idx: 3, settings: defaultOverlayLayerSettings(0)}

	weighted, artistic := composeOverlaySources(sources, sources, []*overlayLayer{colour, luminanceTestLayer(4)}, nil)
	if len(weighted) != 1 || weighted[0].Image != sources[3] {
		t.Fatalf("weighted overlays = %#v, want only the colour layer", weighted)
	}
	if len(artistic) != 1 || artistic[0].Image != sources[3] {
		t.Fatalf("artistic overlays = %#v, want only the colour layer", artistic)
	}
}

func TestComposeWeightSourcesExcludesLuminanceLayer(t *testing.T) {
	ws := &composeWorkspace{
		imgs:          []*models.LoadedImage{nil, {Path: "g.fits"}, nil, {Path: "l.fits"}},
		overlayLayers: []*overlayLayer{luminanceTestLayer(3)},
	}
	got := ws.composeWeightSources()
	if len(got) != 1 || got[0].ID != models.ComposeChannel2BlinkID {
		t.Fatalf("weight sources = %#v, want Channel 2 only", got)
	}
}

func TestNormalizeComposeOverlayStateKeepsRole(t *testing.T) {
	got := normalizeComposeOverlayState(models.OrangeLayerState{Role: models.OverlayRoleLuminance}, 0)
	if !got.IsLuminance() {
		t.Fatalf("normalized state = %#v, want luminance role kept", got)
	}
}

// luminanceRenderWorkspace is composeRenderTestWorkspace with a luminance
// layer in slot 4 and no Manual Offset. withColour keeps the colour layer in
// slot 3 open so the render has an artistic overlay.
func luminanceRenderWorkspace(t *testing.T, mode models.ComposeMode, withColour bool) *composeWorkspace {
	t.Helper()
	ws := composeRenderTestWorkspace(t)
	ws.controlSets[0].XOffsetEntry.SetValue(0)
	ws.compositionMode = mode
	if !withColour {
		ws.overlayLayers[0].win = nil
	}
	lum := composeRenderTestImage(16, 12, 1)
	for i := range lum.HDU.Data.Pixels {
		lum.HDU.Data.Pixels[i] = float32(i%5) / 5
	}
	ws.imgs = append(ws.imgs, lum)
	ws.renderCache = append(ws.renderCache, composeRenderCache{})
	ws.controlSets = append(ws.controlSets, &models.ChannelControl{XOffsetEntry: NewNumberEntry(1, 2), YOffsetEntry: NewNumberEntry(1, 2), RotOffsetEntry: NewNumberEntry(1, 2)})
	layer := luminanceTestLayer(4)
	layer.settings.Opacity = 0.6
	layer.win = fynetest.NewWindow(nil)
	ws.overlayLayers = append(ws.overlayLayers, layer)
	return ws
}

func renderComposeForTest(t *testing.T, ws *composeWorkspace) ([]byte, int, int, [3]histogram.Stats) {
	t.Helper()
	b, w, h, s, err := ws.composeRGB(context.Background(), ws.snapshotRenderInput(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return b, w, h, s
}

// TestComposeRGBLuminanceLayerArtistic covers the two byte branches: the
// composite with a luminance layer is the composite without it, with the
// layer's stretched plane injected as dedicated L at the layer's Opacity.
func TestComposeRGBLuminanceLayerArtistic(t *testing.T) {
	app := fynetest.NewApp()
	defer app.Quit()
	for _, withColour := range []bool{false, true} {
		ws := luminanceRenderWorkspace(t, models.ComposeModeArtistic, withColour)
		got, w, h, stats := renderComposeForTest(t, ws)

		ws.overlayLayers[1].win = nil // deactivate the luminance layer
		base, _, _, _ := renderComposeForTest(t, ws)
		l := processing.StretchedImageDataForReferenceGrid(ws.imgs[4], ws.imgs[1])
		want, err := processing.ApplyDedicatedLToRGBA(base, l.Pixels, l.Width, l.Height, w, h, processing.LRGBConfig{LuminanceWeight: 0.6})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("withColour=%v: composite differs from base with the layer injected as L", withColour)
		}
		if bytes.Equal(got, base) {
			t.Fatalf("withColour=%v: luminance layer did not change the composite", withColour)
		}
		if stats != processing.HistogramRGB(got) {
			t.Fatalf("withColour=%v: statistics do not describe the returned composite", withColour)
		}
	}
}

func TestComposeRGBLuminanceLayerWeighted(t *testing.T) {
	app := fynetest.NewApp()
	defer app.Quit()
	ws := luminanceRenderWorkspace(t, models.ComposeModeWeighted, false)
	got, w, h, _ := renderComposeForTest(t, ws)

	rgb, pw, ph, err := processing.ComposeWeightedRGBPlanes(context.Background(), ws.imgs[:3], nil, ws.mixWeights)
	if err != nil || pw != w || ph != h {
		t.Fatalf("weighted planes: %dx%d, %v", pw, ph, err)
	}
	l := processing.StretchedImageDataForReferenceGrid(ws.imgs[4], ws.imgs[1])
	planes, err := processing.ComposeLRGB(context.Background(), rgb[0], rgb[1], rgb[2], l.Pixels, w, h, processing.LRGBConfig{LuminanceWeight: 0.6, UseDedicatedLuminance: true})
	if err != nil {
		t.Fatal(err)
	}
	want, err := processing.Float32RGBToRGBA([3][]float32{planes[:w*h], planes[w*h : 2*w*h], planes[2*w*h:]}, w, h)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("weighted composite differs from ComposeLRGB on the weighted planes")
	}
	plain, err := processing.Float32RGBToRGBA(rgb, w, h)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, plain) {
		t.Fatal("luminance layer did not change the weighted composite")
	}
}

func TestComposeRGBLuminanceLayerFollowsManualOffset(t *testing.T) {
	app := fynetest.NewApp()
	defer app.Quit()
	ws := luminanceRenderWorkspace(t, models.ComposeModeArtistic, false)
	unshifted, w, h, _ := renderComposeForTest(t, ws)

	ws.controlSets[4].XOffsetEntry.SetValue(3)
	in := ws.snapshotRenderInput()
	got, _, _, _, err := ws.composeRGB(context.Background(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, unshifted) {
		t.Fatal("Manual Offset on the luminance layer did not change the composite")
	}
	shifted, err := ws.renderImage(context.Background(), in, 4)
	if err != nil {
		t.Fatal(err)
	}
	ws.overlayLayers[1].win = nil
	base, _, _, _ := renderComposeForTest(t, ws)
	l := processing.StretchedImageDataForReferenceGrid(shifted, ws.imgs[1])
	want, err := processing.ApplyDedicatedLToRGBA(base, l.Pixels, l.Width, l.Height, w, h, processing.LRGBConfig{LuminanceWeight: 0.6})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("composite does not use the offset luminance layer as L")
	}
}

// TestComposeRGBLuminanceLayerZeroOpacityOrClosed checks the cases where the
// layer must leave the composite untouched.
func TestComposeRGBLuminanceLayerZeroOpacityOrClosed(t *testing.T) {
	app := fynetest.NewApp()
	defer app.Quit()
	for _, mode := range []models.ComposeMode{models.ComposeModeArtistic, models.ComposeModeWeighted} {
		ws := luminanceRenderWorkspace(t, mode, false)
		ws.overlayLayers[1].settings.Opacity = 0
		zero, _, _, _ := renderComposeForTest(t, ws)
		ws.overlayLayers[1].win = nil
		closed, _, _, _ := renderComposeForTest(t, ws)
		ws.overlayLayers = ws.overlayLayers[:1]
		ws.imgs[4] = nil
		none, _, _, _ := renderComposeForTest(t, ws)
		if !bytes.Equal(zero, none) || !bytes.Equal(closed, none) {
			t.Fatalf("mode %q: zero-opacity or closed luminance layer changed the composite", mode)
		}
	}
}

// TestComposeLuminanceStepWithoutLayerAppliesSyntheticLRGB pins the helper to
// the synthetic LRGB calls when no luminance layer is active.
func TestComposeLuminanceStepWithoutLayerAppliesSyntheticLRGB(t *testing.T) {
	const w, h = 4, 3
	ref := composeRenderTestImage(w, h, .5)
	settings := models.LRGBSettings{Enabled: true, LuminanceWeight: 0.7, ChrominanceSmoothing: 0.5, SyntheticWeights: [3]float64{1, 0.5, 0}}
	cfg := processing.LRGBConfig{LuminanceWeight: 0.7, ChrominanceSmoothing: 0.5, SyntheticWeights: [3]float64{1, 0.5, 0}}
	rgba := make([]byte, w*h*4)
	for i := range rgba {
		rgba[i] = byte(i*7 + 20)
	}
	plane := func(v float32) []float32 { return composeRenderTestImage(w, h, v).HDU.Data.Pixels }
	rgb := [3][]float32{plane(.3), plane(.5), plane(.7)}
	sources := []*models.LoadedImage{nil, ref, nil}
	ctx := context.Background()
	flat := func(p [3][]float32) []float32 {
		return append(append(append([]float32(nil), p[0]...), p[1]...), p[2]...)
	}

	step := newComposeLuminanceStep(sources, sources, nil, settings)
	gotB, err := step.applyRGBA(ctx, rgba, w, h)
	if err != nil || !bytes.Equal(gotB, processing.ApplyLRGBToRGBA(rgba, w, h, cfg)) {
		t.Fatalf("synthetic RGBA differs from ApplyLRGBToRGBA (err %v)", err)
	}
	gotP, err := step.applyPlanes(ctx, rgb, w, h)
	wantP, _ := processing.ComposeLRGB(ctx, rgb[0], rgb[1], rgb[2], nil, w, h, cfg)
	if err != nil || !slices.Equal(flat(gotP), wantP) {
		t.Fatalf("synthetic planes differ from ComposeLRGB (err %v)", err)
	}

	// LRGB off: untouched.
	step = newComposeLuminanceStep(sources, sources, nil, models.LRGBSettings{})
	gotB, _ = step.applyRGBA(ctx, rgba, w, h)
	gotP, _ = step.applyPlanes(ctx, rgb, w, h)
	if &gotB[0] != &rgba[0] || &gotP[0][0] != &rgb[0][0] {
		t.Fatal("LRGB off must return the input buffers unchanged")
	}
}

func TestMigrateDedicatedLToLayer(t *testing.T) {
	colour := defaultOverlayLayerSettings(0)
	colour.BlinkID = "overlay-1"
	legacy := models.LRGBSettings{
		Enabled: true, LuminanceWeight: 0.8, ChrominanceSmoothing: 1.5, SyntheticWeights: [3]float64{1, 0, 0},
		DedicatedLPath:  "l.fits",
		DedicatedLState: models.ChannelState{Mode: "asinh", Black: 0.1, White: 0.9, OffsetX: 2},
	}

	layers, lrgb := migrateDedicatedLToLayer([]models.OrangeLayerState{colour}, legacy)
	if len(layers) != 2 || layers[0].BlinkID != "overlay-1" {
		t.Fatalf("layers = %#v, want the colour layer followed by the migrated layer", layers)
	}
	got := layers[1]
	if !got.IsLuminance() || !got.Open || got.Opacity != 0.8 || got.BlinkID != legacyLuminanceBlinkID {
		t.Fatalf("migrated layer = %#v, want an open luminance layer at the old weight", got)
	}
	if got.Channel.Path != "l.fits" || got.Channel.Mode != "asinh" || got.Channel.Black != 0.1 || got.Channel.White != 0.9 || got.Channel.OffsetX != 2 {
		t.Fatalf("migrated channel state = %#v, want the Dedicated L path and stretch state", got.Channel)
	}
	if lrgb.DedicatedLPath != "" || lrgb.DedicatedLState != (models.ChannelState{}) {
		t.Fatalf("legacy fields not cleared: %#v", lrgb)
	}
	if !lrgb.Enabled || lrgb.LuminanceWeight != 0.8 || lrgb.ChrominanceSmoothing != 1.5 || lrgb.SyntheticWeights != [3]float64{1, 0, 0} {
		t.Fatalf("other LRGB settings changed: %#v", lrgb)
	}
	// What is saved next no longer carries the legacy input.
	data, err := json.Marshal(models.ComposeProject{OverlayLayers: layers, LRGB: lrgb})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "dedicatedLPath") || !strings.Contains(string(data), `"role":"luminance"`) {
		t.Fatalf("saved project = %s, want the layer and no dedicatedLPath", data)
	}
	// The migrated state survives the normalization project load applies.
	if n := normalizeComposeOverlayState(got, 1); !n.IsLuminance() || n.Opacity != 0.8 || n.Channel.Path != "l.fits" {
		t.Fatalf("normalized migrated layer = %#v", n)
	}
}

func TestMigrateDedicatedLToLayerEdgeCases(t *testing.T) {
	// Dedicated L was not applied while LRGB Combination was disabled.
	layers, _ := migrateDedicatedLToLayer(nil, models.LRGBSettings{LuminanceWeight: 0.8, DedicatedLPath: "l.fits"})
	if len(layers) != 1 || layers[0].Opacity != 0 || !layers[0].IsLuminance() {
		t.Fatalf("disabled LRGB: layers = %#v, want one luminance layer at 0 contribution", layers)
	}
	if n := normalizeComposeOverlayState(layers[0], 0); !n.IsLuminance() || n.Opacity != 0 {
		t.Fatalf("disabled LRGB: normalization changed the layer: %#v", n)
	}
	// Out-of-range weights are clamped.
	layers, _ = migrateDedicatedLToLayer(nil, models.LRGBSettings{Enabled: true, LuminanceWeight: 3, DedicatedLPath: "l.fits"})
	if layers[0].Opacity != 1 {
		t.Fatalf("opacity = %v, want 1", layers[0].Opacity)
	}
	// No Dedicated L: nothing added.
	in := []models.OrangeLayerState{defaultOverlayLayerSettings(0)}
	layers, lrgb := migrateDedicatedLToLayer(in, models.LRGBSettings{Enabled: true, LuminanceWeight: 0.5})
	if len(layers) != 1 || !lrgb.Enabled || lrgb.LuminanceWeight != 0.5 {
		t.Fatalf("no Dedicated L: layers = %d, lrgb = %#v", len(layers), lrgb)
	}
	// An existing luminance layer wins; the legacy input is dropped.
	existing := defaultOverlayLayerSettings(0)
	existing.Role = models.OverlayRoleLuminance
	layers, lrgb = migrateDedicatedLToLayer([]models.OrangeLayerState{existing}, models.LRGBSettings{Enabled: true, LuminanceWeight: 0.5, DedicatedLPath: "l.fits"})
	if len(layers) != 1 || lrgb.DedicatedLPath != "" {
		t.Fatalf("existing luminance layer: layers = %d, path = %q", len(layers), lrgb.DedicatedLPath)
	}
}

func TestSetLayerRoleRefreshesOnChangeOnly(t *testing.T) {
	layer := &overlayLayer{idx: 3, name: "Layer 1", settings: defaultOverlayLayerSettings(0)}
	ws := &composeWorkspace{overlayLayers: []*overlayLayer{layer}}
	refreshes := 0
	refresh := func() { refreshes++ }

	if err := ws.setLayerRole(layer, models.OverlayRoleLuminance, refresh); err != nil {
		t.Fatal(err)
	}
	if !layer.settings.IsLuminance() || refreshes != 1 {
		t.Fatalf("after set: luminance=%v refreshes=%d, want true and 1", layer.settings.IsLuminance(), refreshes)
	}
	if got := layer.windowTitle(); got != "Layer 1 Image (Luminance)" {
		t.Fatalf("window title = %q, want the luminance role named", got)
	}
	if err := ws.setLayerRole(layer, models.OverlayRoleLuminance, refresh); err != nil || refreshes != 1 {
		t.Fatalf("unchanged role: err=%v refreshes=%d, want nil and 1", err, refreshes)
	}
	if err := ws.setLayerRole(layer, "", refresh); err != nil {
		t.Fatal(err)
	}
	if layer.settings.IsLuminance() || refreshes != 2 || layer.windowTitle() != "Layer 1 Image" {
		t.Fatalf("after reset: luminance=%v refreshes=%d title=%q", layer.settings.IsLuminance(), refreshes, layer.windowTitle())
	}
}

func TestSetLayerRoleRefusesSecondLuminanceLayer(t *testing.T) {
	first := luminanceTestLayer(3)
	first.name = "Layer 1"
	second := &overlayLayer{idx: 4, name: "Layer 2", settings: defaultOverlayLayerSettings(1)}
	ws := &composeWorkspace{overlayLayers: []*overlayLayer{first, second}}
	refreshes := 0

	err := ws.setLayerRole(second, models.OverlayRoleLuminance, func() { refreshes++ })
	if err == nil || !strings.Contains(err.Error(), "Layer 1") {
		t.Fatalf("err = %v, want a refusal naming Layer 1", err)
	}
	if second.settings.IsLuminance() || refreshes != 0 {
		t.Fatalf("refused change still applied: luminance=%v refreshes=%d", second.settings.IsLuminance(), refreshes)
	}
	if err := ws.layerRoleBlocked(nil, models.OverlayRoleLuminance); err == nil {
		t.Fatal("adding a second luminance layer was allowed")
	}
	if err := ws.layerRoleBlocked(nil, ""); err != nil {
		t.Fatalf("adding a colour layer refused: %v", err)
	}
	// The existing luminance layer may keep its role, and frees it for others.
	if err := ws.layerRoleBlocked(first, models.OverlayRoleLuminance); err != nil {
		t.Fatalf("existing luminance layer refused its own role: %v", err)
	}
	if err := ws.setLayerRole(first, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := ws.setLayerRole(second, models.OverlayRoleLuminance, nil); err != nil {
		t.Fatalf("role not available after the first layer gave it up: %v", err)
	}
}

func TestSetLayerRoleAllowsLuminanceInLargeMode(t *testing.T) {
	layer := &overlayLayer{idx: 3, name: "Layer 1", settings: defaultOverlayLayerSettings(0)}
	ws := &composeWorkspace{largeMode: true, overlayLayers: []*overlayLayer{layer}}
	if err := ws.setLayerRole(layer, models.OverlayRoleLuminance, nil); err != nil || !layer.settings.IsLuminance() {
		t.Fatalf("large mode: err=%v luminance=%v, want the role set", err, layer.settings.IsLuminance())
	}
}

func TestOverlayRoleLabelsRoundTrip(t *testing.T) {
	for _, role := range []string{"", models.OverlayRoleLuminance} {
		if got := overlayRoleFromLabel(overlayRoleLabel(role)); got != role {
			t.Fatalf("role %q round trips to %q", role, got)
		}
	}
	if overlayOpacityLabel(models.OverlayRoleLuminance) != "L contribution" || overlayOpacityLabel("") != "Opacity" {
		t.Fatal("opacity control labels do not follow the role")
	}
}

func TestLayerRoleViewFollowsRole(t *testing.T) {
	app := fynetest.NewApp()
	defer app.Quit()
	layer := &overlayLayer{idx: 3, name: "Layer 1", settings: defaultOverlayLayerSettings(0), win: fynetest.NewWindow(nil)}
	defer layer.win.Close()
	view := layerRoleView{
		heading:      canvas.NewText("", color.White),
		opacityLabel: widget.NewLabel(""),
		tint:         container.NewVBox(),
		protect:      container.NewVBox(),
	}

	view.show(layer)
	if !view.tint.Visible() || !view.protect.Visible() || view.opacityLabel.Text != "Opacity" || view.heading.Text != "Overlay" || layer.win.Title() != "Layer 1 Image" {
		t.Fatalf("colour layer: tint=%v protect=%v label=%q heading=%q title=%q", view.tint.Visible(), view.protect.Visible(), view.opacityLabel.Text, view.heading.Text, layer.win.Title())
	}
	layer.settings.Role = models.OverlayRoleLuminance
	view.show(layer)
	if view.tint.Visible() || view.protect.Visible() || view.opacityLabel.Text != "L contribution" || view.heading.Text != "Luminance" || layer.win.Title() != "Layer 1 Image (Luminance)" {
		t.Fatalf("luminance layer: tint=%v protect=%v label=%q heading=%q title=%q", view.tint.Visible(), view.protect.Visible(), view.opacityLabel.Text, view.heading.Text, layer.win.Title())
	}
	layer.settings.Role = ""
	view.show(layer)
	if !view.tint.Visible() || !view.protect.Visible() {
		t.Fatal("switching back to Colour did not restore the tint controls")
	}
}
