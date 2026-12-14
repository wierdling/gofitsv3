package mosaic

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gofitsv3/internal/astroio"
	"gofitsv3/internal/debuglog"
	"gofitsv3/internal/fitsio"
)

var pipelineFLCPattern = regexp.MustCompile(`(?i)\d{2}_flc\.fits$`)

type FilterFile struct {
	Path string
	// Filter is the filter name this file was grouped under (the map key),
	// duplicated here so a flattened file list is self-describing.
	Filter     string
	ProposalID string
	// Instrument is the observing instrument name (INSTRUME header, e.g.
	// "WFC3", "ACS", "NIRCAM"), or "Unknown" when absent. Used to facet
	// multi-instrument batches.
	Instrument string
	// ExposureTime is the formatted exposure duration (e.g. "1230s") read from
	// the primary header, or "Unknown" when absent.
	ExposureTime string
	// DateObs is the observation calendar date ("YYYY-MM-DD") parsed from the
	// DATE-OBS header, or "" when absent. Used for range filtering.
	DateObs string
	// Product identifies the source family: flc, flt, cal, or gemini-science.
	// Gemini calibration frames are intentionally never returned by discovery.
	Product string
}

func IsPipelineProductFLC(path string) bool {
	return pipelineFLCPattern.MatchString(filepath.Base(path))
}

// DiscoverFITSFiles returns every FITS file directly in dir, sorted by path.
// Subdirectories are deliberately not traversed, so generated working/ combine
// products are never selected as source exposures on a later directory load.
func DiscoverFITSFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(strings.ToLower(entry.Name()), "_starmap.fits") {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".fits", ".fit", ".fts", ".asdf":
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, fmt.Errorf("no FITS files found in %s", dir)
	}
	return paths, nil
}

func DiscoverFilters(dir string) (map[string][]string, error) {
	filesByFilter, err := DiscoverFilterFiles(dir)
	if err != nil {
		return nil, err
	}

	groups := make(map[string][]string, len(filesByFilter))
	for filter, files := range filesByFilter {
		for _, file := range files {
			groups[filter] = append(groups[filter], file.Path)
		}
	}
	return groups, nil
}

func DiscoverFilterFiles(dir string) (map[string][]FilterFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	// Collect candidate paths first (a cheap filename-only filter), then read
	// their primary headers concurrently: each read is an independent file open
	// and is dominated by I/O latency, so a worker pool turns the scan from a
	// serial sum of per-file latencies into a parallel one.
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if !LooksLikeCalibratedInput(path) || IsPipelineProductFLC(path) {
			continue
		}
		paths = append(paths, path)
	}

	start := time.Now()
	debuglog.Log(fmt.Sprintf("DiscoverFilterFiles: scanning %d candidate header(s) in %s", len(paths), dir))
	found, skipped := scanFilterHeaders(paths)
	debuglog.Log(fmt.Sprintf("DiscoverFilterFiles: scanned %d header(s), %d readable, %d skipped in %s",
		len(paths), len(found), len(skipped), time.Since(start).Round(time.Millisecond)))
	for _, s := range skipped {
		debuglog.Log(fmt.Sprintf("DiscoverFilterFiles: skipped %s: %v", s.Path, s.Err))
	}

	groups := make(map[string][]FilterFile)
	for _, f := range found {
		groups[f.Filter] = append(groups[f.Filter], f)
	}
	for filter := range groups {
		sort.Slice(groups[filter], func(i, j int) bool {
			return groups[filter][i].Path < groups[filter][j].Path
		})
	}
	if len(groups) == 0 {
		if len(skipped) > 0 {
			sort.Slice(skipped, func(i, j int) bool { return skipped[i].Path < skipped[j].Path })
			return nil, fmt.Errorf("no matching calibrated _flc/_flt/_cal files with filter headers found in %s: %d candidate file(s) could not be read; first: %s: %w",
				dir, len(skipped), filepath.Base(skipped[0].Path), skipped[0].Err)
		}
		return nil, fmt.Errorf("no matching calibrated _flc/_flt/_cal FITS files with filter headers found in %s", dir)
	}
	return groups, nil
}

// asdfFilterHeader reads the metadata cards of an ASDF file as a header for
// filter grouping. No pixel block is read.
func asdfFilterHeader(path string) (fitsio.Header, error) {
	src, err := astroio.Open(context.Background(), path)
	if err != nil {
		return fitsio.Header{}, err
	}
	meta, err := src.Metadata(context.Background())
	if err != nil {
		return fitsio.Header{}, err
	}
	return fitsio.Header{Cards: meta.Cards}, nil
}

// skippedFilterFile records a candidate whose header could not be read, so the
// scan can report why a file is missing from the filter batch.
type skippedFilterFile struct {
	Path string
	Err  error
}

// scanFilterHeaders reads the primary header of each path concurrently and
// returns a FilterFile for every readable one plus the unreadable candidates
// with their errors. Order is not preserved; callers sort.
func scanFilterHeaders(paths []string) ([]FilterFile, []skippedFilterFile) {
	workers := runtime.NumCPU()
	if workers > len(paths) {
		workers = len(paths)
	}
	if workers < 1 {
		return nil, nil
	}

	results := make([]FilterFile, len(paths))
	ok := make([]bool, len(paths))
	errs := make([]error, len(paths))
	var next int64 = -1
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(atomic.AddInt64(&next, 1))
				if i >= len(paths) {
					return
				}
				var header fitsio.Header
				var err error
				if strings.EqualFold(filepath.Ext(paths[i]), ".asdf") {
					// Grouping needs only the metadata cards, not Mosaic
					// admission, so files whose GWCS is Examine-only still
					// appear and report their limitation at load time.
					header, err = asdfFilterHeader(paths[i])
				} else {
					header, err = fitsio.LoadPrimaryHeader(paths[i])
				}
				if err != nil {
					errs[i] = err
					continue
				}
				filter := fitsio.FilterString(header)
				if filter == "" {
					filter = "Unknown"
				}
				if IsGeminiCalibrationHeader(header) {
					continue
				}
				proposalID := fitsio.HeaderString(header, "PROPOSID", "PROPOSAL", "PROPOSALID", "PROGRAM")
				if proposalID == "" {
					proposalID = "Unknown"
				}
				instrument := fitsio.HeaderString(header, "INSTRUME", "INSTRUMENT")
				if instrument == "" {
					instrument = "Unknown"
				}
				results[i] = FilterFile{
					Path:         paths[i],
					Filter:       filter,
					ProposalID:   proposalID,
					Instrument:   instrument,
					ExposureTime: formatExposure(loadExposureTime(header)),
					DateObs:      parseDateObs(fitsio.HeaderString(header, "DATE-OBS", "DATEOBS")),
					Product:      ProductType(paths[i]),
				}
				ok[i] = true
			}
		}()
	}
	wg.Wait()

	found := make([]FilterFile, 0, len(paths))
	var skipped []skippedFilterFile
	for i := range results {
		if ok[i] {
			found = append(found, results[i])
		} else if errs[i] != nil {
			skipped = append(skipped, skippedFilterFile{Path: paths[i], Err: errs[i]})
		}
	}
	return found, skipped
}

func FilterOptions(groups map[string][]string) []string {
	options := make([]string, 0, len(groups))
	for filter, paths := range groups {
		options = append(options, fmt.Sprintf("%s (%d files)", filter, len(paths)))
	}
	sort.Strings(options)
	return options
}

func PathsForFilterOption(groups map[string][]string, option string) []string {
	filter := option
	if idx := strings.LastIndex(option, " ("); idx >= 0 {
		filter = option[:idx]
	}
	return append([]string(nil), groups[filter]...)
}

// AllFilterFiles flattens the per-filter map into a single slice, sorted by
// path. Each FilterFile already carries its Filter name, so the result is a
// self-describing list suitable for order-independent faceted filtering.
func AllFilterFiles(groups map[string][]FilterFile) []FilterFile {
	files := make([]FilterFile, 0)
	for _, group := range groups {
		files = append(files, group...)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

// FileCriteria is an order-independent set of facet constraints. Empty/zero
// fields impose no constraint, so any subset of facets can be applied in any
// combination.
type FileCriteria struct {
	Filter      string // exact filter name, "" = any
	ProposalID  string // exact proposal ID, "" = any
	Instrument  string // exact instrument name, "" = any
	Exposure    string // exact exposure label (e.g. "1230s"), "" = any
	DateMin     string // inclusive "YYYY-MM-DD" lower bound, "" = no lower bound
	DateMax     string // inclusive "YYYY-MM-DD" upper bound, "" = no upper bound
	ProductType string // "flc"/"flt", "" = any
}

// MatchFiles returns the paths of files satisfying every non-empty facet in c.
// Files with an unknown (empty) DateObs always pass the date range so they are
// never silently dropped for lacking a header keyword.
func MatchFiles(files []FilterFile, c FileCriteria) []string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		if c.Filter != "" && f.Filter != c.Filter {
			continue
		}
		if c.ProposalID != "" && f.ProposalID != c.ProposalID {
			continue
		}
		if c.Instrument != "" && f.Instrument != c.Instrument {
			continue
		}
		if c.Exposure != "" && f.ExposureTime != c.Exposure {
			continue
		}
		if f.DateObs != "" {
			if c.DateMin != "" && f.DateObs < c.DateMin {
				continue
			}
			if c.DateMax != "" && f.DateObs > c.DateMax {
				continue
			}
		}
		if c.ProductType != "" && ProductType(f.Path) != c.ProductType {
			continue
		}
		paths = append(paths, f.Path)
	}
	return paths
}

// FilterFacetOptions, ProposalFacetOptions, and ExposureFacetOptions each build
// a dropdown option list for one independent facet: an "Any (<total>)" entry
// followed by every distinct value with its file count. Use FacetValue to
// recover the bare value (or "" for "Any") from a selected option.
func FilterFacetOptions(files []FilterFile) []string {
	return facetOptions(files, func(f FilterFile) string { return f.Filter }, func(a, b string) bool { return a < b })
}

func ProposalFacetOptions(files []FilterFile) []string {
	return facetOptions(files, func(f FilterFile) string { return f.ProposalID }, func(a, b string) bool { return a < b })
}

func InstrumentFacetOptions(files []FilterFile) []string {
	return facetOptions(files, func(f FilterFile) string { return f.Instrument }, func(a, b string) bool { return a < b })
}

func ExposureFacetOptions(files []FilterFile) []string {
	return facetOptions(files, func(f FilterFile) string { return f.ExposureTime }, exposureLess)
}

// DateValues returns the sorted distinct known observation dates ("YYYY-MM-DD"),
// for populating the min/max date range selects. Files without a DATE-OBS are
// omitted.
func DateValues(files []FilterFile) []string {
	seen := make(map[string]struct{})
	dates := make([]string, 0)
	for _, f := range files {
		if f.DateObs == "" {
			continue
		}
		if _, ok := seen[f.DateObs]; ok {
			continue
		}
		seen[f.DateObs] = struct{}{}
		dates = append(dates, f.DateObs)
	}
	sort.Strings(dates)
	return dates
}

// FacetValue recovers the bare facet value from a selected option produced by
// the *FacetOptions helpers, returning "" for the "Any ..." aggregate entry.
func FacetValue(option string) string {
	v := filterFromOption(option)
	if v == "Any" {
		return ""
	}
	return v
}

func facetOptions(files []FilterFile, value func(FilterFile) string, less func(a, b string) bool) []string {
	counts := make(map[string]int)
	for _, f := range files {
		v := strings.TrimSpace(value(f))
		if v == "" {
			v = "Unknown"
		}
		counts[v]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return less(keys[i], keys[j]) })
	options := make([]string, 0, len(keys)+1)
	options = append(options, fmt.Sprintf("Any (%d files)", len(files)))
	for _, k := range keys {
		options = append(options, fmt.Sprintf("%s (%d files)", k, counts[k]))
	}
	return options
}

// parseDateObs normalises a DATE-OBS header value to a "YYYY-MM-DD" calendar
// date, stripping any time component ("2009-07-25T14:03:11" -> "2009-07-25").
// Returns "" when the value is missing or not date-shaped.
func parseDateObs(raw string) string {
	date := strings.TrimSpace(raw)
	if i := strings.IndexAny(date, "Tt "); i >= 0 {
		date = date[:i]
	}
	if len(date) != 10 || date[4] != '-' || date[7] != '-' {
		return ""
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return ""
	}
	return date
}

// formatExposure renders an exposure duration in seconds as a compact label
// (e.g. "1230s"), or "Unknown" when the value is missing or invalid.
func formatExposure(sec float64) string {
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return "Unknown"
	}
	return strconv.FormatFloat(sec, 'f', -1, 64) + "s"
}

// exposureLess orders exposure labels numerically, placing "Unknown" (and any
// non-numeric label) after all numeric exposures.
func exposureLess(a, b string) bool {
	av, aok := parseExposureSeconds(a)
	bv, bok := parseExposureSeconds(b)
	if aok && bok {
		return av < bv
	}
	if aok != bok {
		return aok
	}
	return a < b
}

func parseExposureSeconds(label string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(label), "s"), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func filterFromOption(option string) string {
	if idx := strings.LastIndex(option, " ("); idx >= 0 {
		return option[:idx]
	}
	return option
}

// ProductType reports the calibrated product type of an input path: "flc"
// (HST CTE-corrected), "flt" (HST), or "cal" (JWST Stage-2), or "" when the
// filename matches none.
func ProductType(path string) string {
	base := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(base, "_flc"):
		return "flc"
	case strings.Contains(base, "_flt"):
		return "flt"
	case strings.Contains(base, "_cal"):
		return "cal"
	case LooksLikeGemini(path):
		return "gemini"
	default:
		return ""
	}
}

// AvailableProductTypes reports which calibrated product types (_flc, _flt,
// JWST _cal) are present across all discovered files.
func AvailableProductTypes(filesByFilter map[string][]FilterFile) (hasFLC, hasFLT, hasCal bool) {
	for _, files := range filesByFilter {
		for _, file := range files {
			switch ProductType(file.Path) {
			case "flc":
				hasFLC = true
			case "flt":
				hasFLT = true
			case "cal":
				hasCal = true
			}
			if hasFLC && hasFLT && hasCal {
				return
			}
		}
	}
	return
}
