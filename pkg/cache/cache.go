// Package cache inspects, lists, measures, and clears managed imgbuild cache
// directories without depending on a presentation format.
package cache

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

var (
	// ErrUnknownCategory is returned when an unrecognized cache category name is provided.
	ErrUnknownCategory = errors.New("unknown cache category")
	// ErrNotFound is returned when a requested cache entry cannot be found.
	ErrNotFound = errors.New("cache entry not found")
	// ErrAmbiguous is returned when a cache entry selector matches multiple entries.
	ErrAmbiguous = errors.New("ambiguous cache entry")
)

// AmbiguousEntryError reports that a target selector matched more than one cache entry.
type AmbiguousEntryError struct {
	// Target is the selector string that matched multiple entries.
	Target string
	// Matches lists the matching entries sorted by ID.
	Matches []Entry
}

// Error implements the error interface.
func (e *AmbiguousEntryError) Error() string {
	ids := make([]string, len(e.Matches))
	for i, m := range e.Matches {
		ids[i] = m.ID()
	}
	return fmt.Sprintf("cache entry %q is ambiguous; matches: %s", e.Target, strings.Join(ids, ", "))
}

// Unwrap returns ErrAmbiguous.
func (e *AmbiguousEntryError) Unwrap() error {
	return ErrAmbiguous
}

// Category identifies a managed subdirectory within the imgbuild cache root.
type Category string

const (
	// CategoryImages stores downloaded base OS disk images and rootfs archives.
	CategoryImages Category = "images"
	// CategoryVM stores materialized and auto-built microVM kernel and initramfs bundles.
	CategoryVM Category = "vm"
	// CategoryQemu stores materialized static QEMU user-mode binaries.
	CategoryQemu Category = "qemu"
	// CategoryQemuSystem stores materialized and auto-built Alpine musl QEMU system runners.
	CategoryQemuSystem Category = "qemu-system"
	// CategoryAPK stores cached Alpine .apk packages and verified APKINDEX metadata.
	CategoryAPK Category = "apk"
)

var canonicalCategories = []Category{
	CategoryImages,
	CategoryVM,
	CategoryQemu,
	CategoryQemuSystem,
	CategoryAPK,
}

// AllCategories returns all managed cache categories in canonical order.
func AllCategories() []Category {
	out := make([]Category, len(canonicalCategories))
	copy(out, canonicalCategories)
	return out
}

// ParseCategory parses a category name (case-insensitive). It accepts
// "apk-cache" as an alias for CategoryAPK.
func ParseCategory(raw string) (Category, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "images":
		return CategoryImages, nil
	case "vm":
		return CategoryVM, nil
	case "qemu":
		return CategoryQemu, nil
	case "qemu-system":
		return CategoryQemuSystem, nil
	case "apk", "apk-cache":
		return CategoryAPK, nil
	default:
		return "", fmt.Errorf("%w %q (supported: images, vm, qemu, qemu-system, apk)", ErrUnknownCategory, raw)
	}
}

// DirName returns the subdirectory name for c inside the cache root directory.
func (c Category) DirName() string {
	switch c {
	case CategoryAPK:
		return "apk-cache"
	default:
		return string(c)
	}
}

func categoryOrder(c Category) int {
	if idx := slices.Index(canonicalCategories, c); idx >= 0 {
		return idx
	}
	return len(canonicalCategories)
}

func resolveCategories(raw []Category) ([]Category, error) {
	if len(raw) == 0 {
		return AllCategories(), nil
	}
	seen := make(map[Category]bool, len(raw))
	out := make([]Category, 0, len(raw))
	for _, c := range raw {
		parsed, err := ParseCategory(string(c))
		if err != nil {
			return nil, err
		}
		if !seen[parsed] {
			seen[parsed] = true
			out = append(out, parsed)
		}
	}
	slices.SortFunc(out, func(a, b Category) int {
		return cmp.Compare(categoryOrder(a), categoryOrder(b))
	})
	return out, nil
}

func normalizeRootDir(rootDir string) (string, error) {
	trimmed := strings.TrimSpace(rootDir)
	if trimmed == "" {
		return "", errors.New("cache root directory must not be empty")
	}
	return filepath.Abs(trimmed)
}

// EntryKind classifies the filesystem type of a cache entry.
type EntryKind string

const (
	// KindFile represents a regular file.
	KindFile EntryKind = "file"
	// KindDir represents a directory.
	KindDir EntryKind = "dir"
	// KindSymlink represents a symbolic link.
	KindSymlink EntryKind = "symlink"
)

// APKIndexInfo holds parsed metadata from an APKINDEX.tar.gz.meta.json sidecar.
type APKIndexInfo struct {
	// ETag is the HTTP ETag header recorded during the last fetch or revalidation.
	ETag string `json:"etag,omitempty"`
	// LastModified is the HTTP Last-Modified header recorded during the last fetch or revalidation.
	LastModified string `json:"last_modified,omitempty"`
	// FetchedAt is the UTC timestamp when the index was last fetched or revalidated.
	FetchedAt time.Time `json:"fetched_at,omitzero"`
}

// Entry describes a single managed item in the imgbuild cache.
type Entry struct {
	// Category is the managed cache category containing this entry.
	Category Category `json:"category"`
	// Name is the entry name relative to the category directory (slash-separated for apk).
	Name string `json:"name"`
	// Path is the absolute filesystem path to this entry.
	Path string `json:"path"`
	// Kind is the filesystem entry kind (file, dir, or symlink).
	Kind EntryKind `json:"kind"`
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
	// Files lists sorted relative file paths for directory entries returned by Inspect.
	Files []string `json:"files,omitempty"`
	// SHA256 holds the lowercase hex SHA-256 digest when computed by Inspect.
	SHA256 string `json:"sha256,omitempty"`
	// APKIndex holds parsed sidecar metadata when an apk-cache APKINDEX.tar.gz has a .meta.json sibling.
	APKIndex *APKIndexInfo `json:"apk_index,omitempty"`
}

// ID returns the canonical "<category>/<name>" identifier for e.
func (e Entry) ID() string {
	return string(e.Category) + "/" + e.Name
}

// CategoryStats summarizes usage for a single managed cache category.
type CategoryStats struct {
	// Category is the managed cache category.
	Category Category `json:"category"`
	// Path is the absolute path to the category subdirectory.
	Path string `json:"path"`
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

// Stats summarizes a cache root directory and per-category usage.
type Stats struct {
	// RootDir is the absolute cache root directory path.
	RootDir string `json:"cache_dir"`
	// Exists reports whether RootDir currently exists on disk.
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
	Categories []CategoryStats `json:"categories"`
}

// InspectOptions configures Inspect.
type InspectOptions struct {
	// ComputeChecksum computes the SHA-256 digest when inspecting a regular file entry.
	ComputeChecksum bool
}

// ClearOptions configures Clear.
type ClearOptions struct {
	// Categories restricts clearing to the specified categories (empty means all).
	Categories []Category
	// Entries restricts clearing to specific entry selectors (path, ID, name, or unique prefix).
	Entries []string
	// Before, when non-zero, restricts clearing to entries with ModTime strictly before Before.
	Before time.Time
	// DryRun reports matched entries without deleting anything.
	DryRun bool
}

// ClearResult reports entries removed (or matched during a dry run) by Clear.
type ClearResult struct {
	// RootDir is the absolute cache root directory path.
	RootDir string `json:"cache_dir"`
	// DryRun indicates whether deletions were skipped.
	DryRun bool `json:"dry_run"`
	// RemovedBytes is the total size in bytes of matched entries.
	RemovedBytes int64 `json:"removed_bytes"`
	// RemovedFiles is the total number of regular files in matched entries.
	RemovedFiles int `json:"removed_files"`
	// Entries lists the entries removed (or matched during a dry run).
	Entries []Entry `json:"entries"`
}

// Stat inspects rootDir and returns aggregate and per-category statistics for
// the requested categories (or all managed categories if none are specified).
// A missing rootDir returns Exists=false with zero counts and no error.
func Stat(rootDir string, categories ...Category) (*Stats, error) {
	absRoot, err := normalizeRootDir(rootDir)
	if err != nil {
		return nil, err
	}
	cats, err := resolveCategories(categories)
	if err != nil {
		return nil, err
	}

	_, statErr := os.Lstat(absRoot)
	stats := &Stats{
		RootDir:    absRoot,
		Exists:     statErr == nil,
		Categories: make([]CategoryStats, 0, len(cats)),
	}

	for _, cat := range cats {
		catDir := filepath.Join(absRoot, cat.DirName())
		_, catStatErr := os.Lstat(catDir)
		cs := CategoryStats{
			Category: cat,
			Path:     catDir,
			Exists:   catStatErr == nil,
		}
		if cs.Exists {
			entries, err := scanCategory(catDir, cat)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				cs.EntryCount++
				cs.FileCount += e.FileCount
				cs.SizeBytes += e.SizeBytes
				if !e.ModTime.IsZero() {
					if cs.OldestModTime.IsZero() || e.ModTime.Before(cs.OldestModTime) {
						cs.OldestModTime = e.ModTime
					}
					if cs.NewestModTime.IsZero() || e.ModTime.After(cs.NewestModTime) {
						cs.NewestModTime = e.ModTime
					}
				}
			}
		}

		stats.TotalEntries += cs.EntryCount
		stats.TotalFiles += cs.FileCount
		stats.TotalBytes += cs.SizeBytes
		if !cs.OldestModTime.IsZero() && (stats.OldestModTime.IsZero() || cs.OldestModTime.Before(stats.OldestModTime)) {
			stats.OldestModTime = cs.OldestModTime
		}
		if !cs.NewestModTime.IsZero() && (stats.NewestModTime.IsZero() || cs.NewestModTime.After(stats.NewestModTime)) {
			stats.NewestModTime = cs.NewestModTime
		}

		stats.Categories = append(stats.Categories, cs)
	}

	return stats, nil
}

// List returns managed cache entries in rootDir for the requested categories
// (or all managed categories if none are specified), ordered canonically by
// category and then entry name ascending. It always returns a non-nil slice.
func List(rootDir string, categories ...Category) ([]Entry, error) {
	absRoot, err := normalizeRootDir(rootDir)
	if err != nil {
		return nil, err
	}
	cats, err := resolveCategories(categories)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0)
	for _, cat := range cats {
		catDir := filepath.Join(absRoot, cat.DirName())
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

	sortCanonical(entries)
	return entries, nil
}

// Inspect resolves target to a single managed cache entry in rootDir and
// returns its detailed metadata. Directory entries include sorted relative file
// paths. When opts.ComputeChecksum is true and the entry is a regular file, its
// SHA-256 digest is computed using ctx.
func Inspect(ctx context.Context, rootDir, target string, opts InspectOptions) (*Entry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("cache entry target must not be empty")
	}

	entries, err := List(rootDir)
	if err != nil {
		return nil, err
	}

	entry, err := matchEntry(target, entries)
	if err != nil {
		return nil, err
	}

	if entry.Kind == KindDir {
		files, err := collectRelativeFiles(entry.Path)
		if err != nil {
			return nil, err
		}
		entry.Files = files
	}

	if opts.ComputeChecksum && entry.Kind == KindFile {
		digest, err := hashFileSHA256(ctx, entry.Path)
		if err != nil {
			return nil, err
		}
		entry.SHA256 = digest
	}

	return &entry, nil
}

// Clear removes managed cache entries under rootDir matching opts without
// touching unrelated files outside the managed cache subdirectories.
//
// When neither Entries nor Before is set, Clear removes each selected category
// subdirectory directly (or lists all entries in them when DryRun is true).
// When Entries is specified, all targets are resolved before any deletion occurs.
func Clear(rootDir string, opts ClearOptions) (*ClearResult, error) {
	absRoot, err := normalizeRootDir(rootDir)
	if err != nil {
		return nil, err
	}
	cats, err := resolveCategories(opts.Categories)
	if err != nil {
		return nil, err
	}

	result := &ClearResult{
		RootDir: absRoot,
		DryRun:  opts.DryRun,
		Entries: make([]Entry, 0),
	}

	pool, err := List(absRoot, cats...)
	if err != nil {
		return nil, err
	}

	if len(opts.Entries) == 0 && opts.Before.IsZero() {
		for _, e := range pool {
			result.RemovedBytes += e.SizeBytes
			result.RemovedFiles += e.FileCount
			result.Entries = append(result.Entries, e)
		}
		if !opts.DryRun {
			for _, cat := range cats {
				catDir := filepath.Join(absRoot, cat.DirName())
				if err := os.RemoveAll(catDir); err != nil {
					return nil, fmt.Errorf("remove %s: %w", catDir, err)
				}
			}
		}
		return result, nil
	}

	var matched []Entry
	if len(opts.Entries) > 0 {
		seenPaths := make(map[string]bool, len(opts.Entries))
		for _, rawTarget := range opts.Entries {
			target := strings.TrimSpace(rawTarget)
			if target == "" {
				return nil, errors.New("cache entry target must not be empty")
			}
			e, err := matchEntry(target, pool)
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

	if !opts.Before.IsZero() {
		filtered := make([]Entry, 0, len(matched))
		for _, e := range matched {
			if !e.ModTime.IsZero() && e.ModTime.Before(opts.Before) {
				filtered = append(filtered, e)
			}
		}
		matched = filtered
	}

	sortCanonical(matched)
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
			if e.Category == CategoryAPK && e.APKIndex != nil {
				metaPath := e.Path + ".meta.json"
				if err := os.Remove(metaPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return nil, fmt.Errorf("remove %s: %w", metaPath, err)
				}
			}
			catDir := filepath.Join(absRoot, e.Category.DirName())
			pruneEmptyParents(filepath.Dir(e.Path), catDir)
		}
	}

	return result, nil
}

func sortCanonical(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		if c := cmp.Compare(categoryOrder(a.Category), categoryOrder(b.Category)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
}

func matchEntry(target string, entries []Entry) (Entry, error) {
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

	// 2. Exact ID match ("<category>/<name>").
	for _, e := range entries {
		if e.ID() == target {
			return e, nil
		}
	}

	// 3. Exact Name match.
	var nameMatches []Entry
	for _, e := range entries {
		if e.Name == target {
			nameMatches = append(nameMatches, e)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		sortCanonical(nameMatches)
		return Entry{}, &AmbiguousEntryError{Target: target, Matches: nameMatches}
	}

	// 4. Unique prefix match on ID or Name.
	var prefixMatches []Entry
	for _, e := range entries {
		if strings.HasPrefix(e.ID(), target) || strings.HasPrefix(e.Name, target) {
			prefixMatches = append(prefixMatches, e)
		}
	}
	if len(prefixMatches) == 1 {
		return prefixMatches[0], nil
	}
	if len(prefixMatches) > 1 {
		sortCanonical(prefixMatches)
		return Entry{}, &AmbiguousEntryError{Target: target, Matches: prefixMatches}
	}

	return Entry{}, fmt.Errorf("%w: %q", ErrNotFound, target)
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

func hashFileSHA256(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, fsutil.ContextReader(ctx, f)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
