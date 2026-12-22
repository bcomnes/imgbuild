package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/bcomnes/imgbuild/pkg/cache"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

type cacheCategoryStatsJSON struct {
	cache.CategoryStats
	Description string `json:"description"`
}

type cacheInfoJSON struct {
	RootDir       string                   `json:"cache_dir"`
	Source        string                   `json:"source"`
	EnvVar        string                   `json:"env_var,omitempty"`
	Exists        bool                     `json:"exists"`
	TotalEntries  int                      `json:"total_entries"`
	TotalFiles    int                      `json:"total_files"`
	TotalBytes    int64                    `json:"total_bytes"`
	OldestModTime time.Time                `json:"oldest_mod_time,omitzero"`
	NewestModTime time.Time                `json:"newest_mod_time,omitzero"`
	Categories    []cacheCategoryStatsJSON `json:"categories"`
}

type cacheListJSON struct {
	CacheDir   string        `json:"cache_dir"`
	Count      int           `json:"count"`
	TotalBytes int64         `json:"total_bytes"`
	Entries    []cache.Entry `json:"entries"`
}

func buildCacheInfoJSON(stats *cache.Stats, source, envVar string) cacheInfoJSON {
	cats := make([]cacheCategoryStatsJSON, len(stats.Categories))
	for i, c := range stats.Categories {
		cats[i] = cacheCategoryStatsJSON{
			CategoryStats: c,
			Description:   cacheCategoryDescription(c.Category),
		}
	}
	return cacheInfoJSON{
		RootDir:       stats.RootDir,
		Source:        source,
		EnvVar:        envVar,
		Exists:        stats.Exists,
		TotalEntries:  stats.TotalEntries,
		TotalFiles:    stats.TotalFiles,
		TotalBytes:    stats.TotalBytes,
		OldestModTime: stats.OldestModTime,
		NewestModTime: stats.NewestModTime,
		Categories:    cats,
	}
}

func buildCacheListJSON(rootDir string, entries []cache.Entry) cacheListJSON {
	var totalBytes int64
	for _, e := range entries {
		totalBytes += e.SizeBytes
	}
	return cacheListJSON{
		CacheDir:   rootDir,
		Count:      len(entries),
		TotalBytes: totalBytes,
		Entries:    entries,
	}
}

func cacheCategoryDescription(c cache.Category) string {
	switch c {
	case cache.CategoryImages:
		return "Downloaded base OS disk images and rootfs archives"
	case cache.CategoryVM:
		return "Materialized and auto-built microVM kernel/initramfs bundles"
	case cache.CategoryQemu:
		return "Materialized static QEMU user-mode binaries"
	case cache.CategoryQemuSystem:
		return "Materialized and auto-built QEMU system runner bundles"
	case cache.CategoryAPK:
		return "Cached Alpine packages and verified APKINDEX metadata"
	default:
		return ""
	}
}

func sortCacheEntries(entries []cache.Entry, field cacheSortField) {
	canonical := cache.AllCategories()
	order := func(c cache.Category) int {
		if idx := slices.Index(canonical, c); idx >= 0 {
			return idx
		}
		return len(canonical)
	}

	slices.SortFunc(entries, func(a, b cache.Entry) int {
		switch field {
		case cacheSortName:
			if c := cmp.Compare(a.Name, b.Name); c != 0 {
				return c
			}
			return cmp.Compare(order(a.Category), order(b.Category))
		case cacheSortSize:
			if c := cmp.Compare(b.SizeBytes, a.SizeBytes); c != 0 {
				return c
			}
		case cacheSortModified:
			if !a.ModTime.Equal(b.ModTime) {
				if a.ModTime.After(b.ModTime) {
					return -1
				}
				return 1
			}
		}
		if c := cmp.Compare(order(a.Category), order(b.Category)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
}

func formatBytes(n int64) string {
	if n == 0 {
		return "0 B"
	}
	neg := n < 0
	var mag uint64
	if neg {
		// Avoid signed overflow when n == math.MinInt64.
		mag = uint64(-(n + 1)) + 1
	} else {
		mag = uint64(n)
	}
	if mag < 1024 {
		if neg {
			return fmt.Sprintf("-%d B", mag)
		}
		return fmt.Sprintf("%d B", mag)
	}
	units := [...]string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	val := float64(mag)
	i := 0
	for val >= 1024 && i < len(units)-1 {
		val /= 1024
		i++
	}
	if neg {
		return fmt.Sprintf("-%.1f %s", val, units[i])
	}
	return fmt.Sprintf("%.1f %s", val, units[i])
}

func formatCacheTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func writeJSON(w, stderr io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "error encoding JSON: %v\n", err)
		return 1
	}
	return 0
}

func renderCacheInfo(w io.Writer, stats *cache.Stats, source, envVar string) {
	fmt.Fprintf(w, "Cache dir:   %s\n", stats.RootDir)
	fmt.Fprintf(w, "Source:      %s\n", source)
	if envVar != "" {
		fmt.Fprintf(w, "Env var:     IMGBUILD_CACHE_DIR=%s\n", envVar)
	}
	fmt.Fprintf(w, "Exists:      %t\n", stats.Exists)
	fmt.Fprintf(w, "Entries:     %d\n", stats.TotalEntries)
	fmt.Fprintf(w, "Files:       %d\n", stats.TotalFiles)
	fmt.Fprintf(w, "Total size:  %s\n", formatBytes(stats.TotalBytes))
	if !stats.OldestModTime.IsZero() {
		fmt.Fprintf(w, "Oldest:      %s\n", formatCacheTime(stats.OldestModTime))
		fmt.Fprintf(w, "Newest:      %s\n", formatCacheTime(stats.NewestModTime))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Categories:")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  CATEGORY\tENTRIES\tFILES\tSIZE\tDESCRIPTION")
	for _, c := range stats.Categories {
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%s\t%s\n",
			c.Category,
			c.EntryCount,
			c.FileCount,
			formatBytes(c.SizeBytes),
			cacheCategoryDescription(c.Category),
		)
	}
	_ = tw.Flush()
}

func renderCacheEntry(w io.Writer, e *cache.Entry) {
	fmt.Fprintf(w, "ID:        %s\n", e.ID())
	fmt.Fprintf(w, "Category:  %s\n", e.Category)
	fmt.Fprintf(w, "Name:      %s\n", e.Name)
	fmt.Fprintf(w, "Path:      %s\n", e.Path)
	fmt.Fprintf(w, "Kind:      %s\n", e.Kind)
	fmt.Fprintf(w, "Size:      %s (%d bytes)\n", formatBytes(e.SizeBytes), e.SizeBytes)
	fmt.Fprintf(w, "Files:     %d\n", e.FileCount)
	fmt.Fprintf(w, "Modified:  %s\n", formatCacheTime(e.ModTime))
	if e.Key != "" {
		fmt.Fprintf(w, "Key:       %s\n", e.Key)
	}
	if e.Filename != "" {
		fmt.Fprintf(w, "Filename:  %s\n", e.Filename)
	}
	if e.Arch != "" {
		fmt.Fprintf(w, "Arch:      %s\n", e.Arch)
	}
	if e.Ready != nil {
		fmt.Fprintf(w, "Ready:     %t\n", *e.Ready)
	}
	if e.Temporary {
		fmt.Fprintf(w, "Temporary: true\n")
	}
	if e.SHA256 != "" {
		fmt.Fprintf(w, "SHA-256:   %s\n", e.SHA256)
	}
	if e.APKIndex != nil {
		fmt.Fprintf(w, "Fetched:   %s\n", formatCacheTime(e.APKIndex.FetchedAt))
		if e.APKIndex.ETag != "" {
			fmt.Fprintf(w, "ETag:      %s\n", e.APKIndex.ETag)
		}
		if e.APKIndex.LastModified != "" {
			fmt.Fprintf(w, "Upstream:  %s\n", e.APKIndex.LastModified)
		}
	}
	if len(e.Files) > 0 {
		fmt.Fprintln(w, "Contents:")
		const maxDisplay = 20
		limit := min(len(e.Files), maxDisplay)
		for _, f := range e.Files[:limit] {
			fmt.Fprintf(w, "  %s\n", f)
		}
		if len(e.Files) > maxDisplay {
			fmt.Fprintf(w, "  ... (%d more files; use -json for full list)\n", len(e.Files)-maxDisplay)
		}
	}
}

func renderCacheStats(w io.Writer, stats *cache.Stats) {
	fmt.Fprintf(w, "Cache dir: %s\n", stats.RootDir)
	if !stats.Exists {
		fmt.Fprintln(w, "Cache directory does not exist yet.")
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CATEGORY\tENTRIES\tFILES\tSIZE\tSHARE")
	for _, c := range stats.Categories {
		share := 0.0
		if stats.TotalBytes > 0 {
			share = 100 * float64(c.SizeBytes) / float64(stats.TotalBytes)
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%.1f%%\n",
			c.Category,
			c.EntryCount,
			c.FileCount,
			formatBytes(c.SizeBytes),
			share,
		)
	}
	totalShare := "0.0%"
	if stats.TotalBytes > 0 {
		totalShare = "100.0%"
	}
	fmt.Fprintf(tw, "TOTAL\t%d\t%d\t%s\t%s\n",
		stats.TotalEntries,
		stats.TotalFiles,
		formatBytes(stats.TotalBytes),
		totalShare,
	)
	_ = tw.Flush()
	if !stats.OldestModTime.IsZero() {
		fmt.Fprintf(w, "Oldest: %s\n", formatCacheTime(stats.OldestModTime))
		fmt.Fprintf(w, "Newest: %s\n", formatCacheTime(stats.NewestModTime))
	}
}

func renderCacheList(w io.Writer, rootDir string, entries []cache.Entry) {
	if len(entries) == 0 {
		fmt.Fprintf(w, "No cached entries found in %s\n", rootDir)
		return
	}

	var totalBytes int64
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CATEGORY\tNAME\tSIZE\tMODIFIED")
	for _, e := range entries {
		totalBytes += e.SizeBytes
		name := e.Name
		if e.Temporary {
			name += " [temp]"
		} else if e.Ready != nil && !*e.Ready {
			name += " [incomplete]"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n",
			e.Category,
			name,
			formatBytes(e.SizeBytes),
			formatCacheTime(e.ModTime),
		)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "Total: %d entry(ies), %s\n", len(entries), formatBytes(totalBytes))
}

func renderCacheClear(w io.Writer, outStyle termstyle.Styler, res *cache.ClearResult) {
	if len(res.Entries) == 0 {
		fmt.Fprintf(w, "No matching cache entries to remove in %s\n", res.RootDir)
		return
	}
	if res.DryRun {
		fmt.Fprintf(w, "Would remove %d entry(ies) (%s) from %s:\n", len(res.Entries), formatBytes(res.RemovedBytes), res.RootDir)
		for _, e := range res.Entries {
			fmt.Fprintf(w, "  %s (%s)\n", e.ID(), formatBytes(e.SizeBytes))
		}
		return
	}
	fmt.Fprintln(w, outStyle.Success(fmt.Sprintf("Removed %d entry(ies) (%s) from %s", len(res.Entries), formatBytes(res.RemovedBytes), res.RootDir)))
}
