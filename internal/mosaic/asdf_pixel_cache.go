package mosaic

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"gofitsv3/internal/astroio"
)

// asdfPixelEntry is what repeated pixel loads of one ASDF file need: a source
// without the parsed YAML tree, and the metadata cards and plane list.
type asdfPixelEntry struct {
	src     astroio.Source
	meta    astroio.Metadata
	size    int64
	modTime time.Time
}

// asdfPixelCache keeps one asdfPixelEntry per ASDF file while at least one
// build holds it (see retainASDFPixelCache). A build loads every frame in
// several passes; without the cache each load re-parses the file's YAML header
// (megabytes for Roman), recompiles its GWCS and re-hashes every block.
// Entries are small: no YAML tree, no pixels.
var asdfPixelCache struct {
	mu      sync.Mutex
	users   int
	entries map[string]asdfPixelEntry
}

// asdfPixelCacheMisses counts full ASDF opens made by openASDFForPixels.
var asdfPixelCacheMisses int64

// retainASDFPixelCache turns the cache on until the returned function is
// called. The cache is emptied when its last holder releases it.
func retainASDFPixelCache() (release func()) {
	c := &asdfPixelCache
	c.mu.Lock()
	c.users++
	if c.entries == nil {
		c.entries = map[string]asdfPixelEntry{}
	}
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			c.users--
			if c.users == 0 {
				c.entries = nil
			}
			c.mu.Unlock()
		})
	}
}

// openASDFForPixels returns a source for reading the planes of an ASDF file
// and the file's metadata. While the cache is held, a file is opened and
// parsed once and reused until its size or modification time changes.
func openASDFForPixels(ctx context.Context, path string) (astroio.Source, astroio.Metadata, error) {
	c := &asdfPixelCache
	var size int64
	var modTime time.Time
	c.mu.Lock()
	active := c.users > 0
	c.mu.Unlock()
	if active {
		info, err := os.Stat(path)
		if err != nil {
			return nil, astroio.Metadata{}, err
		}
		size, modTime = info.Size(), info.ModTime()
		c.mu.Lock()
		entry, ok := c.entries[path]
		c.mu.Unlock()
		if ok && entry.size == size && entry.modTime.Equal(modTime) {
			return entry.src, entry.meta, nil
		}
	}

	atomic.AddInt64(&asdfPixelCacheMisses, 1)
	src, err := astroio.Open(ctx, path)
	if err != nil {
		return nil, astroio.Metadata{}, err
	}
	meta, err := src.Metadata(ctx)
	if err != nil {
		return nil, astroio.Metadata{}, err
	}
	if !active {
		return src, meta, nil
	}
	pixels, ok := astroio.ASDFPixelSource(src)
	if !ok {
		return src, meta, nil
	}
	// Pixel loads read only the cards and the plane list.
	meta.NativeGWCS = nil
	c.mu.Lock()
	if c.users > 0 {
		c.entries[path] = asdfPixelEntry{src: pixels, meta: meta, size: size, modTime: modTime}
	}
	c.mu.Unlock()
	return pixels, meta, nil
}
