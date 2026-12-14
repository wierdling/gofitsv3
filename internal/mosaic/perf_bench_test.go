package mosaic

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofitsv3/internal/debuglog"
)

// Benchmarks for docs/drizzle-performance-plan.md. Real-file benchmarks skip
// when TestImages/Roman is absent.

func romanBenchPath(b *testing.B, detector string) string {
	b.Helper()
	path := filepath.Join("..", "..", "TestImages", "Roman", "r0102808009001001001_0001_"+detector+"_f146_cal.asdf")
	if _, err := os.Stat(path); err != nil {
		b.Skipf("real Roman fixture unavailable: %v", err)
	}
	return path
}

// BenchmarkLoadASDFPlanesRoman measures one full frame load (open, header
// parse, DQ, SCI and ERR decode) of a 4088x4088 Roman detector.
func BenchmarkLoadASDFPlanesRoman(b *testing.B) {
	path := romanBenchPath(b, "wfi07")
	for _, needErr := range []bool{true, false} {
		b.Run(fmt.Sprintf("err=%t", needErr), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, _, _, err := loadASDFPlanes(path, true, needErr); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	// A repeat load inside a build: header, GWCS and checksums already done.
	b.Run("err=false/cached", func(b *testing.B) {
		defer retainASDFPixelCache()()
		if _, _, _, err := loadASDFPlanes(path, true, false); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, _, _, err := loadASDFPlanes(path, true, false); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkDrizzleKernelNativeGWCS measures the per-frame drizzle kernel on one
// real Roman detector mapped through its native GWCS (pixels preloaded, so
// file decode is excluded).
func BenchmarkDrizzleKernelNativeGWCS(b *testing.B) {
	path := romanBenchPath(b, "wfi07")
	inputs, err := LoadInputsMetadataFromPath(path)
	if err != nil {
		b.Fatal(err)
	}
	sci, _, _, _, _, err := loadChipFromDisk(inputs[0], false)
	if err != nil {
		b.Fatal(err)
	}
	const scale = 1.0
	planned, _, minX, minY, maxX, maxY, err := planInputs(inputs, scale)
	if err != nil {
		b.Fatal(err)
	}
	width := int(math.Ceil((maxX - minX + 1) * scale))
	height := int(math.Ceil((maxY - minY + 1) * scale))
	gridded := planned[0].withPixelMapGrid()
	if gridded.grid == nil {
		b.Fatal("no pixel map grid for the Roman fixture")
	}
	for _, mapping := range []struct {
		name string
		p    plannedInput
	}{{"exact", planned[0]}, {"grid", gridded}} {
		for _, kernel := range []struct {
			name string
			k    DrizzleKernel
		}{{"turbo", KernelTurbo}, {"square", KernelSquare}} {
			b.Run(mapping.name+"/"+kernel.name, func(b *testing.B) {
				sums := make([]float32, width*height)
				weights := make([]float32, width*height)
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					drizzlePlannedInput(mapping.p, sums, weights, width, height, minX, minY, scale,
						inputDropSize(mapping.p, scale, 1), kernel.k, WeightUniform, nil, sci, 0, 0, nil)
				}
			})
		}
	}
}

// BenchmarkBuildPixelMapGridRoman measures building and verifying one frame's
// pixel-map grid.
func BenchmarkBuildPixelMapGridRoman(b *testing.B) {
	path := romanBenchPath(b, "wfi07")
	inputs, err := LoadInputsMetadataFromPath(path)
	if err != nil {
		b.Fatal(err)
	}
	planned, _, _, _, _, _, err := planInputs(inputs, 1)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if buildPixelMapGrid(&planned[0]) == nil {
			b.Fatal("no grid")
		}
	}
}

// BenchmarkBuildMedianModelSparse measures the streamed CR median model on 48
// frames that each cover about 3% of a 4096x2048 canvas.
func BenchmarkBuildMedianModelSparse(b *testing.B) {
	const width, height, frames, boxW, boxH = 4096, 2048, 48, 512, 512
	dir := b.TempDir()
	products := make([]sepProduct, frames)
	for f := 0; f < frames; f++ {
		box := outputBox{X0: (f * 397) % (width - boxW), Y0: (f * 211) % (height - boxH), W: boxW, H: boxH}
		img := make([]float32, boxW*boxH)
		for i := range img {
			img[i] = float32((i*7+f*3)%13) - 6
		}
		path := filepath.Join(dir, fmt.Sprintf("sep_%03d.f32", f))
		if err := writeFloat32File(path, img); err != nil {
			b.Fatal(err)
		}
		products[f] = sepProduct{Path: path, Box: box}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := buildMedianModelFromFiles(products, width, height, frames, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBuildRomanFocalPlane measures a whole build of the 18-detector
// Roman F146 exposure with cosmic-ray rejection on, at half scale, and reports
// the stage timings logged by Build.
func BenchmarkBuildRomanFocalPlane(b *testing.B) {
	matches, _ := filepath.Glob(filepath.Join("..", "..", "TestImages", "Roman", "r0102808009001001001_0001_wfi*_f146_cal.asdf"))
	if len(matches) < 18 {
		b.Skipf("need the 18-detector Roman set, found %d files", len(matches))
	}
	var inputs []Input
	for _, path := range matches {
		loaded, err := LoadInputsMetadataFromPath(path)
		if err != nil {
			b.Fatal(err)
		}
		inputs = append(inputs, loaded...)
	}
	debuglog.SetHandler(func(msg string) {
		if strings.Contains(msg, "timing[") || strings.Contains(msg, "output canvas") {
			b.Log(msg)
		}
	})
	defer debuglog.SetHandler(nil)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result, err := Build(inputs, Options{
			Scale: 0.5, PixFrac: 1, CRMethod: CRMethodDrizzle,
			SepKernel: KernelTurbo, FinalKernel: KernelSquare, WeightingMode: WeightExposure,
		})
		if err != nil {
			b.Fatal(err)
		}
		if result.Width*result.Height < 1_000_000 {
			b.Fatalf("result %dx%d is too small", result.Width, result.Height)
		}
	}
}
