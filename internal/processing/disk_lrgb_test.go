package processing

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofitsv3/internal/fitsio"
	"gofitsv3/internal/models"
)

// The fixture is taller than the smoothing window (2r+1 = 5 rows at sigma
// 0.5) so the disk pass has to slide its window.
const diskLRGBW, diskLRGBH = 5, 9

// writeDiskLRGBPlane writes a diskLRGBW x diskLRGBH artifact whose pixels are
// scale * a position-dependent ramp in (0,1], and returns the pixels.
func writeDiskLRGBPlane(t *testing.T, path string, scale float32, period int) []float32 {
	t.Helper()
	a, err := fitsio.CreateFloat32Artifact(path, diskLRGBW, diskLRGBH)
	if err != nil {
		t.Fatal(err)
	}
	px := make([]float32, diskLRGBW*diskLRGBH)
	for i := range px {
		px[i] = scale * float32(i%period+1) / float32(period)
	}
	for y := 0; y < diskLRGBH; y++ {
		if err := a.WriteRow(y, px[y*diskLRGBW:(y+1)*diskLRGBW]); err != nil {
			a.Close()
			t.Fatal(err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	return px
}

func diskLRGBChannel(path string) DiskChannel {
	ch := diskComposeTestChannel(path)
	ch.Image.HDU.Data.Width, ch.Image.HDU.Data.Height = diskLRGBW, diskLRGBH
	return ch
}

func readDiskLRGBPlane(t *testing.T, path string) []float32 {
	t.Helper()
	px, w, h, err := fitsio.MaterializeFloat32Artifact(path)
	if err != nil {
		t.Fatal(err)
	}
	if w != diskLRGBW || h != diskLRGBH {
		t.Fatalf("%s is %dx%d, want %dx%d", path, w, h, diskLRGBW, diskLRGBH)
	}
	return px
}

// diskLRGBFixture holds three varied channels, a luminance artifact and a
// colour overlay in a temp directory.
type diskLRGBFixture struct {
	dir      string
	channels [3]DiskChannel
	lumPath  string
	lum      []float32
	colour   DiskOverlay
	inputs   map[string]bool
}

func newDiskLRGBFixture(t *testing.T) diskLRGBFixture {
	t.Helper()
	dir := t.TempDir()
	f := diskLRGBFixture{dir: dir, lumPath: filepath.Join(dir, "lum.bin"), inputs: map[string]bool{}}
	for i, spec := range []struct {
		name   string
		scale  float32
		period int
	}{{"b.bin", .3, 7}, {"g.bin", .5, 5}, {"r.bin", .7, 3}} {
		p := filepath.Join(dir, spec.name)
		writeDiskLRGBPlane(t, p, spec.scale, spec.period)
		f.channels[i] = diskLRGBChannel(p)
	}
	f.lum = writeDiskLRGBPlane(t, f.lumPath, .9, 4)
	colourPath := filepath.Join(dir, "colour.bin")
	writeDiskLRGBPlane(t, colourPath, .4, 6)
	f.colour = DiskOverlay{Channel: diskLRGBChannel(colourPath), Settings: models.OrangeLayerState{BlinkID: "overlay-1", ColorR: 255, ColorG: 128, Opacity: .5, HighlightProtect: .5}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		f.inputs[e.Name()] = true
	}
	return f
}

func (f diskLRGBFixture) luminanceOverlay(opacity float64) DiskOverlay {
	return DiskOverlay{Channel: diskLRGBChannel(f.lumPath), Settings: models.OrangeLayerState{BlinkID: "overlay-l", ColorR: 255, Opacity: opacity, Role: models.OverlayRoleLuminance}}
}

// render runs ComposeDisk and returns the R, G, B planes.
func (f diskLRGBFixture) render(t *testing.T, name string, req DiskComposeRequest) [3][]float32 {
	t.Helper()
	req.Channels = f.channels
	req.Output = [3]string{filepath.Join(f.dir, name+"-r.bin"), filepath.Join(f.dir, name+"-g.bin"), filepath.Join(f.dir, name+"-b.bin")}
	req.PreviewMax = 1600
	if _, err := ComposeDisk(context.Background(), req); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return [3][]float32{readDiskLRGBPlane(t, req.Output[0]), readDiskLRGBPlane(t, req.Output[1]), readDiskLRGBPlane(t, req.Output[2])}
}

// scratchFiles lists the files in the fixture directory that are neither
// inputs nor published outputs.
func (f diskLRGBFixture) scratchFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	var extra []string
	for _, e := range entries {
		name := e.Name()
		if f.inputs[name] || strings.HasSuffix(name, "-r.bin") || strings.HasSuffix(name, "-g.bin") || strings.HasSuffix(name, "-b.bin") {
			continue
		}
		extra = append(extra, name)
	}
	return extra
}

func assertDiskLRGBPlanes(t *testing.T, label string, got [3][]float32, want []float32) {
	t.Helper()
	n := diskLRGBW * diskLRGBH
	for c := range got {
		for i, v := range got[c] {
			if d := math.Abs(float64(v - want[c*n+i])); d > 1e-6 {
				t.Fatalf("%s: plane %d pixel %d = %v, want %v (in-memory kernel)", label, c, i, v, want[c*n+i])
			}
		}
	}
}

func differs(a, b [3][]float32) bool {
	for c := range a {
		for i := range a[c] {
			if a[c][i] != b[c][i] {
				return true
			}
		}
	}
	return false
}

// TestComposeDiskLuminanceLayerMatchesInMemoryKernel checks that the disk
// render with a luminance layer equals ComposeLRGB applied to the planes of
// the same render without it, for artistic and weighted composition.
func TestComposeDiskLuminanceLayerMatchesInMemoryKernel(t *testing.T) {
	for _, mode := range []models.ComposeMode{models.ComposeModeArtistic, models.ComposeModeWeighted} {
		f := newDiskLRGBFixture(t)
		base := f.render(t, "base", DiskComposeRequest{CompositionMode: mode, Overlays: []DiskOverlay{f.colour}})
		got := f.render(t, "lum", DiskComposeRequest{CompositionMode: mode, Overlays: []DiskOverlay{f.colour, f.luminanceOverlay(.6)}})
		want, err := ComposeLRGB(context.Background(), base[0], base[1], base[2], f.lum, diskLRGBW, diskLRGBH, LRGBConfig{LuminanceWeight: .6, UseDedicatedLuminance: true})
		if err != nil {
			t.Fatal(err)
		}
		assertDiskLRGBPlanes(t, string(mode), got, want)
		if !differs(got, base) {
			t.Fatalf("%s: luminance layer did not change the composite", mode)
		}
		if extra := f.scratchFiles(t); len(extra) != 0 {
			t.Fatalf("%s: scratch files left behind: %v", mode, extra)
		}
	}
}

func TestComposeDiskSyntheticLRGBMatchesInMemoryKernel(t *testing.T) {
	settings := models.LRGBSettings{Enabled: true, LuminanceWeight: .7, SyntheticWeights: [3]float64{1, .5, 0}}
	for _, mode := range []models.ComposeMode{models.ComposeModeArtistic, models.ComposeModeWeighted} {
		f := newDiskLRGBFixture(t)
		base := f.render(t, "base", DiskComposeRequest{CompositionMode: mode})
		got := f.render(t, "lrgb", DiskComposeRequest{CompositionMode: mode, LRGB: settings})
		want, err := ComposeLRGB(context.Background(), base[0], base[1], base[2], nil, diskLRGBW, diskLRGBH, LRGBConfig{LuminanceWeight: .7, SyntheticWeights: [3]float64{1, .5, 0}})
		if err != nil {
			t.Fatal(err)
		}
		assertDiskLRGBPlanes(t, string(mode), got, want)
		if !differs(got, base) {
			t.Fatalf("%s: synthetic LRGB did not change the composite", mode)
		}
	}
}

// A luminance layer takes precedence over synthetic LRGB, as in normal
// Compose; at zero contribution it leaves the composite untouched.
func TestComposeDiskLuminanceLayerPrecedenceAndZeroContribution(t *testing.T) {
	f := newDiskLRGBFixture(t)
	synthetic := models.LRGBSettings{Enabled: true, LuminanceWeight: .7}
	base := f.render(t, "base", DiskComposeRequest{})
	layerOnly := f.render(t, "layer", DiskComposeRequest{Overlays: []DiskOverlay{f.luminanceOverlay(.6)}})
	both := f.render(t, "both", DiskComposeRequest{Overlays: []DiskOverlay{f.luminanceOverlay(.6)}, LRGB: synthetic})
	if differs(both, layerOnly) {
		t.Fatal("synthetic LRGB was applied although a luminance layer is present")
	}
	zero := f.render(t, "zero", DiskComposeRequest{Overlays: []DiskOverlay{f.luminanceOverlay(0)}, LRGB: synthetic})
	if differs(zero, base) {
		t.Fatal("a luminance layer at zero contribution changed the composite")
	}
	// The second luminance-role layer is ignored, not blended.
	second := f.luminanceOverlay(1)
	second.Channel = f.colour.Channel
	two := f.render(t, "two", DiskComposeRequest{Overlays: []DiskOverlay{f.luminanceOverlay(.6), second}})
	if differs(two, layerOnly) {
		t.Fatal("a second luminance-role layer changed the composite")
	}
}

func TestComposeDiskRejectsUnsupportedLRGB(t *testing.T) {
	f := newDiskLRGBFixture(t)
	out := [3]string{filepath.Join(f.dir, "x-r.bin"), filepath.Join(f.dir, "x-g.bin"), filepath.Join(f.dir, "x-b.bin")}
	cases := []struct {
		name     string
		settings models.LRGBSettings
		overlays []DiskOverlay
		want     string
	}{
		{"dedicated L", models.LRGBSettings{Enabled: true, LuminanceWeight: 1, DedicatedLPath: "l.fits"}, nil, "Dedicated L"},
	}
	for _, tc := range cases {
		for _, mode := range []models.ComposeMode{"", models.ComposeModeAuto, models.ComposeModeWeighted, models.ComposeModeArtistic} {
			_, err := ComposeDisk(context.Background(), DiskComposeRequest{Channels: f.channels, Overlays: tc.overlays, CompositionMode: mode, LRGB: tc.settings, Output: out})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s, mode %q: error = %v, want a rejection mentioning %q", tc.name, mode, err, tc.want)
			}
		}
	}
	if extra := f.scratchFiles(t); len(extra) != 0 {
		t.Fatalf("rejected renders left files behind: %v", extra)
	}
}

// A render that fails or is cancelled in the luminance stage must leave no
// scratch artifacts and publish nothing.
func TestComposeDiskLuminanceFailureLeavesNoScratchFiles(t *testing.T) {
	for _, mode := range []models.ComposeMode{models.ComposeModeArtistic, models.ComposeModeWeighted} {
		f := newDiskLRGBFixture(t)
		missing := f.luminanceOverlay(.6)
		missing.Channel.ArtifactPath = filepath.Join(f.dir, "missing.bin")
		out := [3]string{filepath.Join(f.dir, "fail-r.bin"), filepath.Join(f.dir, "fail-g.bin"), filepath.Join(f.dir, "fail-b.bin")}
		if _, err := ComposeDisk(context.Background(), DiskComposeRequest{Channels: f.channels, Overlays: []DiskOverlay{missing}, CompositionMode: mode, Output: out, PreviewMax: 1600}); err == nil {
			t.Fatalf("%s: render with a missing luminance artifact succeeded", mode)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := ComposeDisk(ctx, DiskComposeRequest{Channels: f.channels, Overlays: []DiskOverlay{f.luminanceOverlay(.6)}, CompositionMode: mode, Output: out, PreviewMax: 1600}); err == nil {
			t.Fatalf("%s: cancelled render succeeded", mode)
		}
		entries, err := os.ReadDir(f.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if !f.inputs[e.Name()] {
				t.Fatalf("%s: failed render left %s behind", mode, e.Name())
			}
		}
	}
}

func TestApplyDiskLRGBStopsOnCancelledContext(t *testing.T) {
	f := newDiskLRGBFixture(t)
	planes := [3]string{f.channels[2].ArtifactPath, f.channels[1].ArtifactPath, f.channels[0].ArtifactPath}
	before := readDiskLRGBPlane(t, planes[0])
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := applyDiskLRGB(ctx, planes, f.lumPath, LRGBConfig{LuminanceWeight: 1}, diskLRGBW, diskLRGBH); err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	after := readDiskLRGBPlane(t, planes[0])
	for i := range before {
		if before[i] != after[i] {
			t.Fatal("cancelled pass modified the plane")
		}
	}
}

// TestComposeDiskChromaSmoothingMatchesInMemoryKernel checks the rolling
// window against the whole-plane blur: the disk render with chrominance
// smoothing equals ComposeLRGB with the same smoothing on the unsmoothed
// planes, for a luminance layer and for synthetic luminance.
func TestComposeDiskChromaSmoothingMatchesInMemoryKernel(t *testing.T) {
	const sigma = 0.5
	if got := len(chromaBlurKernel(sigma)); got != 5 || got >= diskLRGBH {
		t.Fatalf("kernel has %d taps; the fixture needs a 5-row window shorter than the image", got)
	}
	for _, mode := range []models.ComposeMode{models.ComposeModeArtistic, models.ComposeModeWeighted} {
		f := newDiskLRGBFixture(t)
		base := f.render(t, "base", DiskComposeRequest{CompositionMode: mode})

		layerSettings := models.LRGBSettings{Enabled: true, ChrominanceSmoothing: sigma}
		got := f.render(t, "layer", DiskComposeRequest{CompositionMode: mode, Overlays: []DiskOverlay{f.luminanceOverlay(.6)}, LRGB: layerSettings})
		want, err := ComposeLRGB(context.Background(), base[0], base[1], base[2], f.lum, diskLRGBW, diskLRGBH, LRGBConfig{LuminanceWeight: .6, ChrominanceSmoothing: sigma, UseDedicatedLuminance: true})
		if err != nil {
			t.Fatal(err)
		}
		assertDiskLRGBPlanes(t, string(mode)+" layer", got, want)
		sharp := f.render(t, "sharp", DiskComposeRequest{CompositionMode: mode, Overlays: []DiskOverlay{f.luminanceOverlay(.6)}})
		if !differs(got, sharp) {
			t.Fatalf("%s: chrominance smoothing did not change the composite", mode)
		}

		synthetic := models.LRGBSettings{Enabled: true, LuminanceWeight: .7, ChrominanceSmoothing: sigma, SyntheticWeights: [3]float64{1, .5, 0}}
		got = f.render(t, "synthetic", DiskComposeRequest{CompositionMode: mode, LRGB: synthetic})
		want, err = ComposeLRGB(context.Background(), base[0], base[1], base[2], nil, diskLRGBW, diskLRGBH, LRGBConfig{LuminanceWeight: .7, ChrominanceSmoothing: sigma, SyntheticWeights: [3]float64{1, .5, 0}})
		if err != nil {
			t.Fatal(err)
		}
		assertDiskLRGBPlanes(t, string(mode)+" synthetic", got, want)
		if extra := f.scratchFiles(t); len(extra) != 0 {
			t.Fatalf("%s: scratch files left behind: %v", mode, extra)
		}
	}
}

// Smoothing set in the dialog applies only while LRGB Combination is enabled.
func TestComposeDiskLuminanceLayerIgnoresSmoothingWhenLRGBDisabled(t *testing.T) {
	f := newDiskLRGBFixture(t)
	sharp := f.render(t, "sharp", DiskComposeRequest{Overlays: []DiskOverlay{f.luminanceOverlay(.6)}})
	got := f.render(t, "disabled", DiskComposeRequest{Overlays: []DiskOverlay{f.luminanceOverlay(.6)}, LRGB: models.LRGBSettings{ChrominanceSmoothing: .5}})
	if differs(got, sharp) {
		t.Fatal("chrominance smoothing was applied with LRGB Combination disabled")
	}
}

// The smoothing window holds 2r+1 rows of the image width, whatever the
// image height.
func TestChromaBlurWindowIsBoundedByKernel(t *testing.T) {
	const w, h = 6, 1000
	k := chromaBlurKernel(1)
	cw := newChromaBlurWindow(k, w, h)
	if len(cw.rows) != len(k) || len(k) != 7 {
		t.Fatalf("window rows = %d, kernel taps = %d, want 7 and 7", len(cw.rows), len(k))
	}
	for _, row := range cw.rows {
		if len(row) != w {
			t.Fatalf("window row length = %d, want %d", len(row), w)
		}
	}
}

// TestChromaBlurWindowMatchesBlurChroma slides the window down a plane and
// compares every row with the whole-plane blur.
func TestChromaBlurWindowMatchesBlurChroma(t *testing.T) {
	const w, h = 6, 17
	src := lrgbTestPlane(w*h, 21)
	src[3] = 0.5 // lrgbTestPlane plants a NaN there; keep this comparison finite
	for _, sigma := range []float64{0.5, 1, 2.2} {
		want := blurChroma(src, w, h, sigma)
		k := chromaBlurKernel(sigma)
		cw := newChromaBlurWindow(k, w, h)
		got := make([]float32, w)
		loaded := -1
		for y := 0; y < h; y++ {
			for last := minInt(h-1, y+len(k)/2); loaded < last; {
				loaded++
				cw.put(loaded, src[loaded*w:(loaded+1)*w])
			}
			cw.blurred(got, y)
			if i, ok := sameFloat32Bits(got, want[y*w:(y+1)*w]); !ok {
				t.Fatalf("sigma %v row %d pixel %d: window %v, plane %v", sigma, y, i, got[i], want[y*w+i])
			}
		}
	}
}
