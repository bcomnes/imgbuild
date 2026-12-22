package imgbuild

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CacheCategory identifies a managed subdirectory within the imgbuild cache root.
type CacheCategory string

const (
	// CacheCategoryImages stores downloaded base OS disk images and rootfs archives.
	CacheCategoryImages CacheCategory = "images"
	// CacheCategoryVM stores materialized and auto-built microVM kernel and initramfs bundles.
	CacheCategoryVM CacheCategory = "vm"
	// CacheCategoryQemu stores materialized static QEMU user-mode binaries.
	CacheCategoryQemu CacheCategory = "qemu"
	// CacheCategoryQemuSystem stores materialized and auto-built Alpine musl QEMU system runners.
	CacheCategoryQemuSystem CacheCategory = "qemu-system"
	// CacheCategoryAPK stores cached Alpine .apk packages and verified APKINDEX metadata.
	CacheCategoryAPK CacheCategory = "apk"
)

var canonicalCacheCategories = []CacheCategory{
	CacheCategoryImages,
	CacheCategoryVM,
	CacheCategoryQemu,
	CacheCategoryQemuSystem,
	CacheCategoryAPK,
}

// AllCacheCategories returns all managed cache categories in canonical display order.
func AllCacheCategories() []CacheCategory {
	out := make([]CacheCategory, len(canonicalCacheCategories))
	copy(out, canonicalCacheCategories)
	return out
}

// ParseCacheCategory parses a category name (case-insensitive). It accepts
// "apk-cache" as an alias for CacheCategoryAPK.
func ParseCacheCategory(raw string) (CacheCategory, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "images":
		return CacheCategoryImages, nil
	case "vm":
		return CacheCategoryVM, nil
	case "qemu":
		return CacheCategoryQemu, nil
	case "qemu-system":
		return CacheCategoryQemuSystem, nil
	case "apk", "apk-cache":
		return CacheCategoryAPK, nil
	default:
		return "", fmt.Errorf("unknown cache category %q (supported: images, vm, qemu, qemu-system, apk)", raw)
	}
}

// DirName returns the subdirectory name for c inside the cache root directory.
func (c CacheCategory) DirName() string {
	switch c {
	case CacheCategoryAPK:
		return "apk-cache"
	default:
		return string(c)
	}
}

// Description returns a short human-readable description of c.
func (c CacheCategory) Description() string {
	switch c {
	case CacheCategoryImages:
		return "Downloaded base OS disk images and rootfs archives"
	case CacheCategoryVM:
		return "Materialized and auto-built microVM kernel/initramfs bundles"
	case CacheCategoryQemu:
		return "Materialized static QEMU user-mode binaries"
	case CacheCategoryQemuSystem:
		return "Materialized and auto-built QEMU system runner bundles"
	case CacheCategoryAPK:
		return "Cached Alpine packages and verified APKINDEX metadata"
	default:
		return ""
	}
}

func categoryOrder(c CacheCategory) int {
	if idx := slices.Index(canonicalCacheCategories, c); idx >= 0 {
		return idx
	}
	return len(canonicalCacheCategories)
}

func resolveCacheCategories(raw []CacheCategory) ([]CacheCategory, error) {
	if len(raw) == 0 {
		return AllCacheCategories(), nil
	}
	seen := make(map[CacheCategory]bool, len(raw))
	out := make([]CacheCategory, 0, len(raw))
	for _, c := range raw {
		parsed, err := ParseCacheCategory(string(c))
		if err != nil {
			return nil, err
		}
		if !seen[parsed] {
			seen[parsed] = true
			out = append(out, parsed)
		}
	}
	slices.SortFunc(out, func(a, b CacheCategory) int {
		return cmp.Compare(categoryOrder(a), categoryOrder(b))
	})
	return out, nil
}

// CacheSortField selects the ordering used by ListCache.
type CacheSortField string

const (
	// CacheSortCategory sorts by canonical category order, then entry name ascending.
	CacheSortCategory CacheSortField = "category"
	// CacheSortName sorts by entry name ascending, then category order.
	CacheSortName CacheSortField = "name"
	// CacheSortSize sorts by size descending, then category order and name.
	CacheSortSize CacheSortField = "size"
	// CacheSortModified sorts by modification time descending, then category order and name.
	CacheSortModified CacheSortField = "modified"
)

// ParseCacheSortField parses a sort field name (case-insensitive).
// An empty string defaults to CacheSortCategory.
func ParseCacheSortField(raw string) (CacheSortField, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "category":
		return CacheSortCategory, nil
	case "name":
		return CacheSortName, nil
	case "size":
		return CacheSortSize, nil
	case "modified":
		return CacheSortModified, nil
	default:
		return "", fmt.Errorf("unknown sort field %q (supported: category, name, size, modified)", raw)
	}
}

// ParseCacheDuration parses a strictly positive duration string accepting all
// standard Go duration units (ns, us, µs, μs, ms, s, m, h) plus d (24h) and
// w (7*24h), including fractional and compound forms such as "1.5d" or "1w2d12h".
func ParseCacheDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("duration must not be empty")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("duration %q must be positive", raw)
	}
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}

	var total float64
	i := 0
	for i < len(s) {
		numStart := i
		seenDot := false
		for i < len(s) {
			ch := s[i]
			if ch >= '0' && ch <= '9' {
				i++
				continue
			}
			if ch == '.' && !seenDot {
				seenDot = true
				i++
				continue
			}
			break
		}
		if i == numStart || s[numStart:i] == "." {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		val, err := strconv.ParseFloat(s[numStart:i], 64)
		if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}

		unitStart := i
		for i < len(s) {
			ch := s[i]
			if (ch >= '0' && ch <= '9') || ch == '.' {
				break
			}
			i++
		}
		unit := s[unitStart:i]
		if unit == "" {
			return 0, fmt.Errorf("missing unit in duration %q", raw)
		}

		var mult time.Duration
		switch unit {
		case "ns":
			mult = time.Nanosecond
		case "us", "µs", "μs":
			mult = time.Microsecond
		case "ms":
			mult = time.Millisecond
		case "s":
			mult = time.Second
		case "m":
			mult = time.Minute
		case "h":
			mult = time.Hour
		case "d":
			mult = 24 * time.Hour
		case "w":
			mult = 7 * 24 * time.Hour
		default:
			return 0, fmt.Errorf("unknown unit %q in duration %q", unit, raw)
		}

		part := val * float64(mult)
		if part > float64(math.MaxInt64) || total > float64(math.MaxInt64)-part {
			return 0, fmt.Errorf("duration %q overflows time.Duration", raw)
		}
		total += part
	}

	d := time.Duration(math.Round(total))
	if d <= 0 {
		return 0, fmt.Errorf("duration %q must be positive", raw)
	}
	return d, nil
}

// APKIndexCacheInfo holds parsed metadata from an APKINDEX.tar.gz.meta.json sidecar.
type APKIndexCacheInfo struct {
	// ETag is the HTTP ETag header recorded during the last fetch or revalidation.
	ETag string `json:"etag,omitempty"`
	// LastModified is the HTTP Last-Modified header recorded during the last fetch or revalidation.
	LastModified string `json:"last_modified,omitempty"`
	// FetchedAt is the UTC timestamp when the index was last fetched or revalidated.
	FetchedAt time.Time `json:"fetched_at,omitzero"`
}

// CacheEntry describes a single managed item in the imgbuild cache.
type CacheEntry struct {
	// Category is the managed cache category containing this entry.
	Category CacheCategory `json:"category"`
	// Name is the entry name relative to the category directory (slash-separated for apk).
	Name string `json:"name"`
	// Path is the absolute filesystem path to this entry.
	Path string `json:"path"`
	// Kind is "file", "dir", or "symlink".
	Kind string `json:"kind"`
	// SizeBytes is the total size in bytes of regular files contained in this entry.
	SizeBytes int64 `json:"size_bytes"`
	// FileCount is the number of regular files contained in this entry (including folded sidecars).
	FileCount int `json:"file_count"`
	// ModTime is the most recent modification timestamp across this entry's contents.
	ModTime time.Time `json:"mod_time"`
	// Temporary reports whether this entry looks like a leftover temporary file or directory.
	Temporary bool `json:"temporary,omitempty"`
	// Key is the 16-hex-character content or URL hash parsed from the entry name, when present.
	Key string `json:"key,omitempty"`
	// Filename is the base filename parsed from the entry name or contained binary, when present.
	Filename string `json:"filename,omitempty"`
	// Arch is the target or host architecture inferred from the entry, when present.
	Arch string `json:"arch,omitempty"`
	// Ready indicates whether a materialized qemu-system runner contains a .ready marker.
	Ready *bool `json:"ready,omitempty"`
	// Files lists sorted relative file paths for directory entries returned by InspectCacheEntry.
	Files []string `json:"files,omitempty"`
	// SHA256 holds the lowercase hex SHA-256 digest when computed by InspectCacheEntry.
	SHA256 string `json:"sha256,omitempty"`
	// APKIndex holds parsed sidecar metadata when an apk-cache APKINDEX.tar.gz has a .meta.json sibling.
	APKIndex *APKIndexCacheInfo `json:"apk_index,omitempty"`
}

// EntryID returns the canonical "<category>/<name>" identifier for e.
func (e CacheEntry) EntryID() string {
	return string(e.Category) + "/" + e.Name
}

// CacheCategoryStats summarizes usage for a single managed cache category.
type CacheCategoryStats struct {
	// Category is the managed cache category.
	Category CacheCategory `json:"category"`
	// Path is the absolute path to the category subdirectory.
	Path string `json:"path"`
	// Description is a short human-readable summary of what the category stores.
	Description string `json:"description"`
	// Exists reports whether the category subdirectory exists on disk.
	Exists bool `json:"exists"`
	// EntryCount is the number of managed entries in this category.
	EntryCount int `json:"entry_count"`
	// FileCount is the total number of regular files in this category.
	FileCount int `json:"file_count"`
	// SizeBytes is the total size in bytes of regular files in this category.
	SizeBytes int64 `json:"size_bytes"`
	// OldestModTime is the oldest entry modification time in this category, if any.
	OldestModTime time.Time `json:"oldest_mod_time,omitzero"`
	// NewestModTime is the newest entry modification time in this category, if any.
	NewestModTime time.Time `json:"newest_mod_time,omitzero"`
}

// CacheInfo summarizes the resolved cache directory and per-category statistics.
type CacheInfo struct {
	// CacheDir is the resolved absolute cache root directory.
	CacheDir string `json:"cache_dir"`
	// Source describes how CacheDir was resolved (flag, env, or default).
	Source CacheDirSource `json:"source"`
	// EnvVar holds the current value of IMGBUILD_CACHE_DIR, if set.
	EnvVar string `json:"env_var,omitempty"`
	// Exists reports whether CacheDir currently exists on disk.
	Exists bool `json:"exists"`
	// TotalEntries is the total number of entries across Categories.
	TotalEntries int `json:"total_entries"`
	// TotalFiles is the total number of regular files across Categories.
	TotalFiles int `json:"total_files"`
	// TotalBytes is the total size in bytes across Categories.
	TotalBytes int64 `json:"total_bytes"`
	// OldestModTime is the oldest entry modification time across Categories, if any.
	OldestModTime time.Time `json:"oldest_mod_time,omitzero"`
	// NewestModTime is the newest entry modification time across Categories, if any.
	NewestModTime time.Time `json:"newest_mod_time,omitzero"`
	// Categories holds statistics for each requested cache category.
	Categories []CacheCategoryStats `json:"categories"`
}

// CacheStatsOptions configures GetCacheInfo.
type CacheStatsOptions struct {
	// CacheDir overrides the default cache root directory.
	CacheDir string
	// Categories restricts stats to the specified categories (empty means all).
	Categories []CacheCategory
}

// CacheListOptions configures ListCache.
type CacheListOptions struct {
	// CacheDir overrides the default cache root directory.
	CacheDir string
	// Categories restricts listing to the specified categories (empty means all).
	Categories []CacheCategory
	// Sort selects the entry ordering (defaults to CacheSortCategory).
	Sort CacheSortField
}

// CacheInspectOptions configures InspectCacheEntry.
type CacheInspectOptions struct {
	// CacheDir overrides the default cache root directory.
	CacheDir string
	// ComputeChecksum computes the SHA-256 digest when inspecting a regular file entry.
	ComputeChecksum bool
}

// CacheClearOptions configures ClearCache.
type CacheClearOptions struct {
	// CacheDir overrides the default cache root directory.
	CacheDir string
	// Categories restricts clearing to the specified categories (empty means all).
	Categories []CacheCategory
	// Entries restricts clearing to specific entry targets (path, entry ID, name, or unique prefix).
	Entries []string
	// OlderThan restricts clearing to entries whose modification time is strictly older than now-OlderThan.
	OlderThan time.Duration
	// DryRun reports what would be removed without deleting anything.
	DryRun bool
	// Now optionally overrides the current time used with OlderThan.
	Now time.Time
}

// CacheClearResult reports the entries removed (or matched during a dry run) by ClearCache.
type CacheClearResult struct {
	// CacheDir is the resolved absolute cache root directory.
	CacheDir string `json:"cache_dir"`
	// DryRun indicates whether deletions were skipped.
	DryRun bool `json:"dry_run"`
	// RemovedBytes is the total size in bytes of matched entries.
	RemovedBytes int64 `json:"removed_bytes"`
	// RemovedFiles is the total number of regular files in matched entries.
	RemovedFiles int `json:"removed_files"`
	// Entries lists the entries removed (or matched during a dry run).
	Entries []CacheEntry `json:"entries"`
}

// GetCacheInfo inspects the resolved cache directory and returns aggregate and
// per-category statistics. A missing cache directory returns Exists=false with
// zero counts and no error.
func GetCacheInfo(opts CacheStatsOptions) (*CacheInfo, error) {
	cacheDir, source, err := ResolveCacheDirInfo(opts.CacheDir)
	if err != nil {
		return nil, err
	}
	cats, err := resolveCacheCategories(opts.Categories)
	if err != nil {
		return nil, err
	}

	_, statErr := os.Lstat(cacheDir)
	info := &CacheInfo{
		CacheDir:   cacheDir,
		Source:     source,
		EnvVar:     strings.TrimSpace(os.Getenv("IMGBUILD_CACHE_DIR")),
		Exists:     statErr == nil,
		Categories: make([]CacheCategoryStats, 0, len(cats)),
	}

	for _, cat := range cats {
		catDir := filepath.Join(cacheDir, cat.DirName())
		_, catStatErr := os.Lstat(catDir)
		stats := CacheCategoryStats{
			Category:    cat,
			Path:        catDir,
			Description: cat.Description(),
			Exists:      catStatErr == nil,
		}
		if stats.Exists {
			entries, err := scanCategory(catDir, cat)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				stats.EntryCount++
				stats.FileCount += e.FileCount
				stats.SizeBytes += e.SizeBytes
				if !e.ModTime.IsZero() {
					if stats.OldestModTime.IsZero() || e.ModTime.Before(stats.OldestModTime) {
						stats.OldestModTime = e.ModTime
					}
					if stats.NewestModTime.IsZero() || e.ModTime.After(stats.NewestModTime) {
						stats.NewestModTime = e.ModTime
					}
				}
			}
		}

		info.TotalEntries += stats.EntryCount
		info.TotalFiles += stats.FileCount
		info.TotalBytes += stats.SizeBytes
		if !stats.OldestModTime.IsZero() {
			if info.OldestModTime.IsZero() || stats.OldestModTime.Before(info.OldestModTime) {
				info.OldestModTime = stats.OldestModTime
			}
		}
		if !stats.NewestModTime.IsZero() {
			if info.NewestModTime.IsZero() || stats.NewestModTime.After(info.NewestModTime) {
				info.NewestModTime = stats.NewestModTime
			}
		}

		info.Categories = append(info.Categories, stats)
	}

	return info, nil
}

// ListCache returns managed cache entries matching opts, sorted according to opts.Sort.
// It always returns a non-nil slice.
func ListCache(opts CacheListOptions) ([]CacheEntry, error) {
	cacheDir, _, err := ResolveCacheDirInfo(opts.CacheDir)
	if err != nil {
		return nil, err
	}
	cats, err := resolveCacheCategories(opts.Categories)
	if err != nil {
		return nil, err
	}
	sortField, err := ParseCacheSortField(string(opts.Sort))
	if err != nil {
		return nil, err
	}

	entries := make([]CacheEntry, 0)
	for _, cat := range cats {
		catDir := filepath.Join(cacheDir, cat.DirName())
		if _, err := os.Lstat(catDir); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		found, err := scanCategory(catDir, cat)
		if err != nil {
			return nil, err
		}
		entries = append(entries, found...)
	}

	sortCacheEntries(entries, sortField)
	return entries, nil
}

// InspectCacheEntry resolves target to a single managed cache entry and returns
// its detailed metadata. Directory entries include a sorted list of relative file
// paths. When opts.ComputeChecksum is true and the entry is a regular file, its
// SHA-256 digest is computed using ctx.
func InspectCacheEntry(ctx context.Context, target string, opts CacheInspectOptions) (*CacheEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("cache entry target must not be empty")
	}

	entries, err := ListCache(CacheListOptions{
		CacheDir: opts.CacheDir,
		Sort:     CacheSortCategory,
	})
	if err != nil {
		return nil, err
	}

	entry, err := matchCacheEntry(target, entries)
	if err != nil {
		return nil, err
	}

	if entry.Kind == "dir" {
		files, err := collectRelativeFiles(entry.Path)
		if err != nil {
			return nil, err
		}
		entry.Files = files
	}

	if opts.ComputeChecksum && entry.Kind == "file" {
		digest, err := HashFileContext(ctx, entry.Path, "sha256")
		if err != nil {
			return nil, err
		}
		entry.SHA256 = digest
	}

	return &entry, nil
}

// ClearCache removes managed cache entries matching opts without touching
// unrelated files outside the managed cache subdirectories.
//
// When neither Entries nor OlderThan is set, ClearCache removes each selected
// category subdirectory directly (or lists all entries in them when DryRun is true).
// When Entries is specified, all targets are resolved before any deletion occurs.
func ClearCache(opts CacheClearOptions) (*CacheClearResult, error) {
	if opts.OlderThan < 0 {
		return nil, errors.New("older-than duration must not be negative")
	}
	cacheDir, _, err := ResolveCacheDirInfo(opts.CacheDir)
	if err != nil {
		return nil, err
	}
	cats, err := resolveCacheCategories(opts.Categories)
	if err != nil {
		return nil, err
	}

	result := &CacheClearResult{
		CacheDir: cacheDir,
		DryRun:   opts.DryRun,
		Entries:  make([]CacheEntry, 0),
	}

	if len(opts.Entries) == 0 && opts.OlderThan == 0 {
		entries, err := ListCache(CacheListOptions{
			CacheDir:   cacheDir,
			Categories: cats,
			Sort:       CacheSortCategory,
		})
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			result.RemovedBytes += e.SizeBytes
			result.RemovedFiles += e.FileCount
			result.Entries = append(result.Entries, e)
		}
		if !opts.DryRun {
			for _, cat := range cats {
				catDir := filepath.Join(cacheDir, cat.DirName())
				if err := os.RemoveAll(catDir); err != nil {
					return nil, fmt.Errorf("remove %s: %w", catDir, err)
				}
			}
		}
		return result, nil
	}

	pool, err := ListCache(CacheListOptions{
		CacheDir:   cacheDir,
		Categories: cats,
		Sort:       CacheSortCategory,
	})
	if err != nil {
		return nil, err
	}

	var matched []CacheEntry
	if len(opts.Entries) > 0 {
		seenPaths := make(map[string]bool, len(opts.Entries))
		for _, rawTarget := range opts.Entries {
			target := strings.TrimSpace(rawTarget)
			if target == "" {
				return nil, errors.New("cache entry target must not be empty")
			}
			e, err := matchCacheEntry(target, pool)
			if err != nil {
				return nil, err
			}
			if !seenPaths[e.Path] {
				seenPaths[e.Path] = true
				matched = append(matched, e)
			}
		}
	} else {
		matched = pool
	}

	if opts.OlderThan > 0 {
		now := opts.Now
		if now.IsZero() {
			now = time.Now()
		}
		cutoff := now.Add(-opts.OlderThan)
		filtered := make([]CacheEntry, 0, len(matched))
		for _, e := range matched {
			if !e.ModTime.IsZero() && e.ModTime.Before(cutoff) {
				filtered = append(filtered, e)
			}
		}
		matched = filtered
	}

	sortCacheEntries(matched, CacheSortCategory)
	for _, e := range matched {
		result.RemovedBytes += e.SizeBytes
		result.RemovedFiles += e.FileCount
		result.Entries = append(result.Entries, e)
	}

	if !opts.DryRun {
		for _, e := range matched {
			if err := os.RemoveAll(e.Path); err != nil {
				return nil, fmt.Errorf("remove %s: %w", e.Path, err)
			}
			if e.Category == CacheCategoryAPK && e.APKIndex != nil {
				metaPath := e.Path + ".meta.json"
				if err := os.Remove(metaPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return nil, fmt.Errorf("remove %s: %w", metaPath, err)
				}
			}
			catDir := filepath.Join(cacheDir, e.Category.DirName())
			pruneEmptyParents(filepath.Dir(e.Path), catDir)
		}
	}

	return result, nil
}

func pruneEmptyParents(startDir, stopAt string) {
	dir := filepath.Clean(startDir)
	stop := filepath.Clean(stopAt)
	for {
		if dir == "." || dir == string(filepath.Separator) {
			return
		}
		rel, err := filepath.Rel(stop, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		if dir == stop {
			return
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
}

func matchCacheEntry(target string, entries []CacheEntry) (CacheEntry, error) {
	cleaned := filepath.Clean(target)
	var absTarget string
	if filepath.IsAbs(cleaned) {
		absTarget = cleaned
	} else if a, err := filepath.Abs(cleaned); err == nil {
		absTarget = a
	}

	// 1. Exact path match.
	for _, e := range entries {
		if e.Path == cleaned || (absTarget != "" && e.Path == absTarget) {
			return e, nil
		}
	}

	// 2. Exact EntryID match ("<category>/<name>").
	for _, e := range entries {
		if e.EntryID() == target {
			return e, nil
		}
	}

	// 3. Exact Name match.
	var nameMatches []CacheEntry
	for _, e := range entries {
		if e.Name == target {
			nameMatches = append(nameMatches, e)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		return CacheEntry{}, formatAmbiguousEntryError(target, nameMatches)
	}

	// 4. Unique prefix match on EntryID or Name.
	var prefixMatches []CacheEntry
	for _, e := range entries {
		if strings.HasPrefix(e.EntryID(), target) || strings.HasPrefix(e.Name, target) {
			prefixMatches = append(prefixMatches, e)
		}
	}
	if len(prefixMatches) == 1 {
		return prefixMatches[0], nil
	}
	if len(prefixMatches) > 1 {
		return CacheEntry{}, formatAmbiguousEntryError(target, prefixMatches)
	}

	return CacheEntry{}, fmt.Errorf("cache entry %q not found", target)
}

func formatAmbiguousEntryError(target string, matches []CacheEntry) error {
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.EntryID()
	}
	slices.Sort(ids)
	return fmt.Errorf("cache entry %q is ambiguous; matches: %s", target, strings.Join(ids, ", "))
}

func sortCacheEntries(entries []CacheEntry, field CacheSortField) {
	slices.SortFunc(entries, func(a, b CacheEntry) int {
		switch field {
		case CacheSortName:
			if c := cmp.Compare(a.Name, b.Name); c != 0 {
				return c
			}
			return cmp.Compare(categoryOrder(a.Category), categoryOrder(b.Category))
		case CacheSortSize:
			if c := cmp.Compare(b.SizeBytes, a.SizeBytes); c != 0 {
				return c
			}
		case CacheSortModified:
			if !a.ModTime.Equal(b.ModTime) {
				if a.ModTime.After(b.ModTime) {
					return -1
				}
				return 1
			}
		}
		if c := cmp.Compare(categoryOrder(a.Category), categoryOrder(b.Category)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
}

func scanCategory(catDir string, cat CacheCategory) ([]CacheEntry, error) {
	dirInfo, err := os.Lstat(catDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, nil
	}

	if cat == CacheCategoryAPK {
		return scanAPKCategory(catDir)
	}

	dirEntries, err := os.ReadDir(catDir)
	if err != nil {
		return nil, err
	}

	entries := make([]CacheEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		fullPath := filepath.Join(catDir, name)
		e, err := buildTopLevelEntry(cat, name, fullPath)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func buildTopLevelEntry(cat CacheCategory, name, fullPath string) (CacheEntry, error) {
	info, err := os.Lstat(fullPath)
	if err != nil {
		return CacheEntry{}, err
	}

	e := CacheEntry{
		Category: cat,
		Name:     name,
		Path:     fullPath,
		ModTime:  info.ModTime().UTC(),
	}

	switch {
	case info.Mode()&os.ModeSymlink != 0:
		e.Kind = "symlink"
	case info.IsDir():
		e.Kind = "dir"
		size, count, latest, err := walkDirStats(fullPath)
		if err != nil {
			return CacheEntry{}, err
		}
		e.SizeBytes = size
		e.FileCount = count
		if latest.After(e.ModTime) {
			e.ModTime = latest
		}
	default:
		e.Kind = "file"
		e.SizeBytes = info.Size()
		e.FileCount = 1
	}

	annotateEntryMetadata(&e)
	return e, nil
}

func annotateEntryMetadata(e *CacheEntry) {
	name := e.Name
	switch e.Category {
	case CacheCategoryImages:
		if strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if key, rest, ok := splitHex16Prefix(name, "-"); ok && rest != "" {
			e.Key = key
			e.Filename = rest
		} else {
			e.Filename = name
		}
	case CacheCategoryVM:
		if strings.HasPrefix(name, ".vm-auto-") || strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if strings.HasPrefix(name, "auto-") {
			if arch, key, ok := splitArchHex16(strings.TrimPrefix(name, "auto-")); ok {
				e.Arch = arch
				e.Key = key
			}
		} else if isHex16(name) {
			e.Key = name
		}
	case CacheCategoryQemu:
		if strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if isHex16(name) {
			e.Key = name
		}
		if e.Kind == "dir" {
			if children, err := os.ReadDir(e.Path); err == nil {
				for _, ch := range children {
					switch ch.Name() {
					case "qemu-aarch64-static":
						e.Filename = ch.Name()
						e.Arch = "arm64"
					case "qemu-arm-static":
						e.Filename = ch.Name()
						e.Arch = "arm"
					case "qemu-x86_64-static":
						e.Filename = ch.Name()
						e.Arch = "amd64"
					}
				}
			}
		}
	case CacheCategoryQemuSystem:
		if strings.HasPrefix(name, ".unpack-") || strings.HasPrefix(name, ".qemu-sys-auto-") || strings.HasPrefix(name, ".imgbuild-tmp-") {
			e.Temporary = true
			return
		}
		if strings.HasPrefix(name, "auto-archive-") {
			if arch, key, ok := splitArchHex16(strings.TrimPrefix(name, "auto-archive-")); ok {
				e.Arch = arch
				e.Key = key
			}
		} else if arch, key, ok := splitArchHex16(name); ok {
			e.Arch = arch
			e.Key = key
			if e.Kind == "dir" {
				_, err := os.Lstat(filepath.Join(e.Path, ".ready"))
				ready := err == nil
				e.Ready = &ready
			}
		}
	}
}

func scanAPKCategory(catDir string) ([]CacheEntry, error) {
	type rawFile struct {
		rel     string
		path    string
		kind    string
		size    int64
		modTime time.Time
	}

	var files []rawFile
	byRel := make(map[string]int)

	err := filepath.WalkDir(catDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == catDir || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(catDir, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		rf := rawFile{
			rel:     slashRel,
			path:    p,
			modTime: info.ModTime().UTC(),
		}
		if info.Mode()&os.ModeSymlink != 0 {
			rf.kind = "symlink"
		} else {
			rf.kind = "file"
			rf.size = info.Size()
		}
		byRel[slashRel] = len(files)
		files = append(files, rf)
		return nil
	})
	if err != nil {
		return nil, err
	}

	folded := make(map[string]bool)
	for _, rf := range files {
		if strings.HasSuffix(rf.rel, "/APKINDEX.tar.gz.meta.json") || rf.rel == "APKINDEX.tar.gz.meta.json" {
			sibling := strings.TrimSuffix(rf.rel, ".meta.json")
			if _, hasSibling := byRel[sibling]; hasSibling {
				folded[rf.rel] = true
			}
		}
	}

	entries := make([]CacheEntry, 0, len(files)-len(folded))
	for _, rf := range files {
		if folded[rf.rel] {
			continue
		}
		e := CacheEntry{
			Category: CacheCategoryAPK,
			Name:     rf.rel,
			Path:     rf.path,
			Kind:     rf.kind,
			ModTime:  rf.modTime,
			Filename: filepath.Base(rf.rel),
		}
		if rf.kind == "file" {
			e.SizeBytes = rf.size
			e.FileCount = 1
		}
		if strings.HasPrefix(e.Filename, ".imgbuild-tmp-") {
			e.Temporary = true
		}

		// Standard apk-cache layout: <version>/<alpineArch>/<repo>/<file>.
		if parts := strings.Split(rf.rel, "/"); len(parts) == 4 {
			e.Arch = parts[1]
		}

		metaRel := rf.rel + ".meta.json"
		if metaIdx, ok := byRel[metaRel]; ok && folded[metaRel] {
			meta := files[metaIdx]
			if meta.kind == "file" {
				e.SizeBytes += meta.size
				e.FileCount++
			}
			if meta.modTime.After(e.ModTime) {
				e.ModTime = meta.modTime
			}
			info := &APKIndexCacheInfo{}
			if data, err := os.ReadFile(meta.path); err == nil {
				_ = json.Unmarshal(data, info)
			}
			e.APKIndex = info
		}

		entries = append(entries, e)
	}

	return entries, nil
}

func walkDirStats(root string) (sizeBytes int64, fileCount int, latest time.Time, err error) {
	err = filepath.WalkDir(root, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		mt := info.ModTime().UTC()
		if mt.After(latest) {
			latest = mt
		}
		if d.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		sizeBytes += info.Size()
		fileCount++
		return nil
	})
	return sizeBytes, fileCount, latest, err
}

func collectRelativeFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == root || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

func isHex16(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

func splitHex16Prefix(s, sep string) (key, rest string, ok bool) {
	if len(s) <= 16+len(sep) || !strings.HasPrefix(s[16:], sep) {
		return "", "", false
	}
	prefix := s[:16]
	if !isHex16(prefix) {
		return "", "", false
	}
	return prefix, s[16+len(sep):], true
}

func splitArchHex16(s string) (arch, key string, ok bool) {
	idx := strings.LastIndexByte(s, '-')
	if idx <= 0 {
		return "", "", false
	}
	candidateKey := s[idx+1:]
	if !isHex16(candidateKey) {
		return "", "", false
	}
	return s[:idx], candidateKey, true
}
