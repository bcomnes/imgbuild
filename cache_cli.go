package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

type cacheCategorySliceFlag struct {
	values []imgbuild.CacheCategory
}

func (f *cacheCategorySliceFlag) String() string {
	parts := make([]string, len(f.values))
	for i, v := range f.values {
		parts[i] = string(v)
	}
	return strings.Join(parts, ",")
}

func (f *cacheCategorySliceFlag) Set(raw string) error {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		cat, err := imgbuild.ParseCacheCategory(part)
		if err != nil {
			return err
		}
		f.values = append(f.values, cat)
	}
	return nil
}

func printCacheUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: imgbuild cache [-cache-dir dir] <subcommand> [options]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  dir        Print the resolved cache directory path")
	fmt.Fprintln(w, "  info       Show cache overview or inspect a single entry")
	fmt.Fprintln(w, "  stats      Show cache usage statistics by category")
	fmt.Fprintln(w, "  list (ls)  List cached entries")
	fmt.Fprintln(w, "  clear      Remove cached entries, categories, or older items")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run 'imgbuild cache <subcommand> -help' for subcommand-specific flags.")
}

func runCacheCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cache", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cacheDir string
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.Usage = func() {
		printCacheUsage(stderr)
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	rest := fs.Args()
	if len(rest) == 0 {
		printCacheUsage(stderr)
		return 2
	}

	sub := rest[0]
	subArgs := rest[1:]
	switch sub {
	case "dir":
		return runCacheDirCommand(cacheDir, subArgs, stdout, stderr)
	case "info":
		return runCacheInfoCommand(cacheDir, subArgs, stdout, stderr)
	case "stats":
		return runCacheStatsCommand(cacheDir, subArgs, stdout, stderr)
	case "list", "ls":
		return runCacheListCommand(cacheDir, subArgs, stdout, stderr)
	case "clear":
		return runCacheClearCommand(cacheDir, subArgs, stdout, stderr)
	case "help", "-h", "-help", "--help":
		printCacheUsage(stdout)
		return 0
	default:
		errStyle := termstyle.Detect(stderr)
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("unknown cache subcommand %q", sub)))
		fmt.Fprintln(stderr)
		printCacheUsage(stderr)
		return 2
	}
}

func resolveSubCacheDir(parent, child string) string {
	if strings.TrimSpace(child) != "" {
		return child
	}
	return parent
}

func writeJSON(w io.Writer, stderr io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "error encoding JSON: %v\n", err)
		return 1
	}
	return 0
}

func formatCacheTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func runCacheDirCommand(parentCacheDir string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cache dir", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cacheDir string
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild cache dir [flags]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	errStyle := termstyle.Detect(stderr)
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, errStyle.Error("error: unexpected positional arguments"))
		fs.Usage()
		return 2
	}

	dir, err := imgbuild.ResolveCacheDir(resolveSubCacheDir(parentCacheDir, cacheDir))
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}
	fmt.Fprintln(stdout, dir)
	return 0
}

func runCacheInfoCommand(parentCacheDir string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cache info", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cacheDir string
	var printJSON, computeChecksum bool
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.BoolVar(&printJSON, "json", false, "Print cache info as JSON")
	fs.BoolVar(&computeChecksum, "checksum", false, "Compute SHA-256 digest when inspecting a file entry")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild cache info [flags] [entry]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	errStyle := termstyle.Detect(stderr)
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, errStyle.Error("error: expected at most one entry argument"))
		fs.Usage()
		return 2
	}

	effectiveCacheDir := resolveSubCacheDir(parentCacheDir, cacheDir)

	if fs.NArg() == 1 {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		entry, err := imgbuild.InspectCacheEntry(ctx, fs.Arg(0), imgbuild.CacheInspectOptions{
			CacheDir:        effectiveCacheDir,
			ComputeChecksum: computeChecksum,
		})
		if err != nil {
			fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
			return 1
		}
		if printJSON {
			return writeJSON(stdout, stderr, entry)
		}
		printCacheEntryInfo(stdout, entry)
		return 0
	}

	if computeChecksum {
		fmt.Fprintln(stderr, errStyle.Error("error: -checksum requires an entry argument"))
		fs.Usage()
		return 2
	}

	info, err := imgbuild.GetCacheInfo(imgbuild.CacheStatsOptions{
		CacheDir: effectiveCacheDir,
	})
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}
	if printJSON {
		return writeJSON(stdout, stderr, info)
	}

	fmt.Fprintf(stdout, "Cache dir:   %s\n", info.CacheDir)
	fmt.Fprintf(stdout, "Source:      %s\n", info.Source)
	if info.EnvVar != "" {
		fmt.Fprintf(stdout, "Env var:     IMGBUILD_CACHE_DIR=%s\n", info.EnvVar)
	}
	fmt.Fprintf(stdout, "Exists:      %t\n", info.Exists)
	fmt.Fprintf(stdout, "Entries:     %d\n", info.TotalEntries)
	fmt.Fprintf(stdout, "Files:       %d\n", info.TotalFiles)
	fmt.Fprintf(stdout, "Total size:  %s\n", imgbuild.FormatBytes(info.TotalBytes))
	if !info.OldestModTime.IsZero() {
		fmt.Fprintf(stdout, "Oldest:      %s\n", formatCacheTime(info.OldestModTime))
		fmt.Fprintf(stdout, "Newest:      %s\n", formatCacheTime(info.NewestModTime))
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Categories:")
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  CATEGORY\tENTRIES\tFILES\tSIZE\tDESCRIPTION")
	for _, c := range info.Categories {
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%s\t%s\n",
			c.Category,
			c.EntryCount,
			c.FileCount,
			imgbuild.FormatBytes(c.SizeBytes),
			c.Description,
		)
	}
	_ = tw.Flush()
	return 0
}

func printCacheEntryInfo(w io.Writer, e *imgbuild.CacheEntry) {
	fmt.Fprintf(w, "ID:        %s\n", e.EntryID())
	fmt.Fprintf(w, "Category:  %s\n", e.Category)
	fmt.Fprintf(w, "Name:      %s\n", e.Name)
	fmt.Fprintf(w, "Path:      %s\n", e.Path)
	fmt.Fprintf(w, "Kind:      %s\n", e.Kind)
	fmt.Fprintf(w, "Size:      %s (%d bytes)\n", imgbuild.FormatBytes(e.SizeBytes), e.SizeBytes)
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

func runCacheStatsCommand(parentCacheDir string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cache stats", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cacheDir string
	var categories cacheCategorySliceFlag
	var printJSON bool
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.Var(&categories, "type", "Filter by cache category (repeatable or comma-separated: images, vm, qemu, qemu-system, apk)")
	fs.BoolVar(&printJSON, "json", false, "Print cache stats as JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild cache stats [flags]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	errStyle := termstyle.Detect(stderr)
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, errStyle.Error("error: unexpected positional arguments"))
		fs.Usage()
		return 2
	}

	info, err := imgbuild.GetCacheInfo(imgbuild.CacheStatsOptions{
		CacheDir:   resolveSubCacheDir(parentCacheDir, cacheDir),
		Categories: categories.values,
	})
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}
	if printJSON {
		return writeJSON(stdout, stderr, info)
	}

	fmt.Fprintf(stdout, "Cache dir: %s\n", info.CacheDir)
	if !info.Exists {
		fmt.Fprintln(stdout, "Cache directory does not exist yet.")
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CATEGORY\tENTRIES\tFILES\tSIZE\tSHARE")
	for _, c := range info.Categories {
		share := 0.0
		if info.TotalBytes > 0 {
			share = 100 * float64(c.SizeBytes) / float64(info.TotalBytes)
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%.1f%%\n",
			c.Category,
			c.EntryCount,
			c.FileCount,
			imgbuild.FormatBytes(c.SizeBytes),
			share,
		)
	}
	totalShare := "0.0%"
	if info.TotalBytes > 0 {
		totalShare = "100.0%"
	}
	fmt.Fprintf(tw, "TOTAL\t%d\t%d\t%s\t%s\n",
		info.TotalEntries,
		info.TotalFiles,
		imgbuild.FormatBytes(info.TotalBytes),
		totalShare,
	)
	_ = tw.Flush()
	if !info.OldestModTime.IsZero() {
		fmt.Fprintf(stdout, "Oldest: %s\n", formatCacheTime(info.OldestModTime))
		fmt.Fprintf(stdout, "Newest: %s\n", formatCacheTime(info.NewestModTime))
	}
	return 0
}

type cacheListJSONOutput struct {
	CacheDir   string                `json:"cache_dir"`
	Count      int                   `json:"count"`
	TotalBytes int64                 `json:"total_bytes"`
	Entries    []imgbuild.CacheEntry `json:"entries"`
}

func runCacheListCommand(parentCacheDir string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cache list", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cacheDir string
	var categories cacheCategorySliceFlag
	var sortBy string
	var printJSON bool
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.Var(&categories, "type", "Filter by cache category (repeatable or comma-separated: images, vm, qemu, qemu-system, apk)")
	fs.StringVar(&sortBy, "sort", "category", "Sort order: category, name, size, modified")
	fs.BoolVar(&printJSON, "json", false, "Print entries as JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild cache list [flags]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	errStyle := termstyle.Detect(stderr)
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, errStyle.Error("error: unexpected positional arguments"))
		fs.Usage()
		return 2
	}

	sortField, err := imgbuild.ParseCacheSortField(sortBy)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("error: %v", err)))
		fs.Usage()
		return 2
	}

	effectiveCacheDir := resolveSubCacheDir(parentCacheDir, cacheDir)
	resolvedDir, err := imgbuild.ResolveCacheDir(effectiveCacheDir)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}

	entries, err := imgbuild.ListCache(imgbuild.CacheListOptions{
		CacheDir:   effectiveCacheDir,
		Categories: categories.values,
		Sort:       sortField,
	})
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}

	var totalBytes int64
	for _, e := range entries {
		totalBytes += e.SizeBytes
	}

	if printJSON {
		return writeJSON(stdout, stderr, cacheListJSONOutput{
			CacheDir:   resolvedDir,
			Count:      len(entries),
			TotalBytes: totalBytes,
			Entries:    entries,
		})
	}

	if len(entries) == 0 {
		fmt.Fprintf(stdout, "No cached entries found in %s\n", resolvedDir)
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CATEGORY\tNAME\tSIZE\tMODIFIED")
	for _, e := range entries {
		name := e.Name
		if e.Temporary {
			name += " [temp]"
		} else if e.Ready != nil && !*e.Ready {
			name += " [incomplete]"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n",
			e.Category,
			name,
			imgbuild.FormatBytes(e.SizeBytes),
			formatCacheTime(e.ModTime),
		)
	}
	_ = tw.Flush()
	fmt.Fprintf(stdout, "Total: %d entry(ies), %s\n", len(entries), imgbuild.FormatBytes(totalBytes))
	return 0
}

func runCacheClearCommand(parentCacheDir string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cache clear", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cacheDir string
	var categories cacheCategorySliceFlag
	var olderThanRaw string
	var dryRun, printJSON bool
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.Var(&categories, "type", "Filter by cache category (repeatable or comma-separated: images, vm, qemu, qemu-system, apk)")
	fs.StringVar(&olderThanRaw, "older-than", "", "Only remove entries older than duration (e.g. 24h, 7d, 4w)")
	fs.BoolVar(&dryRun, "dry-run", false, "Show what would be removed without deleting anything")
	fs.BoolVar(&printJSON, "json", false, "Print result as JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild cache clear [flags] [entry...]")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	errStyle := termstyle.Detect(stderr)
	outStyle := termstyle.Detect(stdout)

	var olderThan time.Duration
	if strings.TrimSpace(olderThanRaw) != "" {
		d, err := imgbuild.ParseCacheDuration(olderThanRaw)
		if err != nil {
			fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("error: invalid -older-than %q: %v", olderThanRaw, err)))
			fs.Usage()
			return 2
		}
		olderThan = d
	}

	res, err := imgbuild.ClearCache(imgbuild.CacheClearOptions{
		CacheDir:   resolveSubCacheDir(parentCacheDir, cacheDir),
		Categories: categories.values,
		Entries:    fs.Args(),
		OlderThan:  olderThan,
		DryRun:     dryRun,
	})
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache clear failed: %v", err)))
		return 1
	}
	if printJSON {
		return writeJSON(stdout, stderr, res)
	}

	if len(res.Entries) == 0 {
		fmt.Fprintf(stdout, "No matching cache entries to remove in %s\n", res.CacheDir)
		return 0
	}

	if res.DryRun {
		fmt.Fprintf(stdout, "Would remove %d entry(ies) (%s) from %s:\n", len(res.Entries), imgbuild.FormatBytes(res.RemovedBytes), res.CacheDir)
		for _, e := range res.Entries {
			fmt.Fprintf(stdout, "  %s (%s)\n", e.EntryID(), imgbuild.FormatBytes(e.SizeBytes))
		}
		return 0
	}

	fmt.Fprintln(stdout, outStyle.Success(fmt.Sprintf("Removed %d entry(ies) (%s) from %s", len(res.Entries), imgbuild.FormatBytes(res.RemovedBytes), res.CacheDir)))
	return 0
}
