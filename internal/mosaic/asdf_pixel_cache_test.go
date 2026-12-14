package mosaic

import (
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func copyASDFFixture(t *testing.T) string {
	t.Helper()
	src := filepath.Join("..", "..", "TestImages", "asdf", "jw09548001001_02101_00001_mirimage_cal.asdf")
	in, err := os.Open(src)
	if err != nil {
		t.Skipf("JWST ASDF fixture unavailable: %v", err)
	}
	defer in.Close()
	dst := filepath.Join(t.TempDir(), "copy_cal.asdf")
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

// While a build holds the cache, a file is parsed once however many times its
// planes are loaded; a file changed on disk is parsed again; and nothing is
// kept after the last holder releases the cache.
func TestASDFPixelCacheParsesOncePerBuild(t *testing.T) {
	path := copyASDFFixture(t)
	misses := func() int64 { return atomic.LoadInt64(&asdfPixelCacheMisses) }
	load := func() []float32 {
		t.Helper()
		sci, errPix, excluded, err := loadASDFPlanes(path, true, true)
		if err != nil {
			t.Fatalf("loadASDFPlanes: %v", err)
		}
		if len(sci) == 0 || len(errPix) != len(sci) || len(excluded) != len(sci) {
			t.Fatalf("plane lengths sci=%d err=%d mask=%d", len(sci), len(errPix), len(excluded))
		}
		return sci
	}

	start := misses()
	uncached := load()
	load()
	if got := misses() - start; got != 2 {
		t.Fatalf("without the cache: %d opens for 2 loads, want 2", got)
	}

	release := retainASDFPixelCache()
	inner := retainASDFPixelCache() // a nested holder, as with concurrent builds
	start = misses()
	for i := 0; i < 3; i++ {
		if idx, ok := equalFloat32(uncached, load(), 0); !ok {
			t.Fatalf("cached load %d differs from uncached at %d", i, idx)
		}
	}
	if got := misses() - start; got != 1 {
		t.Fatalf("with the cache: %d opens for 3 loads, want 1", got)
	}

	// A new modification time means the file may have changed.
	later := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	load()
	load()
	if got := misses() - start; got != 2 {
		t.Fatalf("after the file changed: %d opens in total, want 2", got)
	}

	inner()
	inner() // releasing twice is harmless
	asdfPixelCache.mu.Lock()
	kept := len(asdfPixelCache.entries)
	asdfPixelCache.mu.Unlock()
	if kept != 1 {
		t.Fatalf("%d entries while one holder remains, want 1", kept)
	}
	release()
	asdfPixelCache.mu.Lock()
	users, entries := asdfPixelCache.users, asdfPixelCache.entries
	asdfPixelCache.mu.Unlock()
	if users != 0 || entries != nil {
		t.Fatalf("after release: users=%d entries=%d, want an empty cache", users, len(entries))
	}
	start = misses()
	load()
	if got := misses() - start; got != 1 {
		t.Fatalf("after release: %d opens for 1 load, want 1", got)
	}
}
