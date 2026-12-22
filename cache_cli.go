package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
	"github.com/bcomnes/imgbuild/pkg/cache"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

type cacheCategorySliceFlag struct {
	values []cache.Category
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
		cat, err := cache.ParseCategory(part)
		if err != nil {
			return err
		}
		f.values = append(f.values, cat)
	}
	return nil
}

type cacheSortField string

const (
	cacheSortCategory cacheSortField = "category"
	cacheSortName     cacheSortField = "name"
	cacheSortSize     cacheSortField = "size"
	cacheSortModified cacheSortField = "modified"
)

func parseCacheSortField(raw string) (cacheSortField, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "category":
		return cacheSortCategory, nil
	case "name":
		return cacheSortName, nil
	case "size":
		return cacheSortSize, nil
	case "modified":
		return cacheSortModified, nil
	default:
		return "", fmt.Errorf("unknown sort field %q (supported: category, name, size, modified)", raw)
	}
}

// parseCacheDuration parses a strictly positive duration string accepting all
// standard Go duration units (ns, us, µs, μs, ms, s, m, h) plus d (24h) and
// w (7*24h), including fractional and compound forms such as "1.5d" or "1w2d12h".
func parseCacheDuration(raw string) (time.Duration, error) {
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

func resolveCacheDirWithSource(override string) (dir, source, envVar string, err error) {
	dir, err = imgbuild.ResolveCacheDir(override)
	if err != nil {
		return "", "", "", err
	}
	envVar = strings.TrimSpace(os.Getenv("IMGBUILD_CACHE_DIR"))
	switch {
	case strings.TrimSpace(override) != "":
		source = "flag"
	case envVar != "":
		source = "env"
	default:
		source = "default"
	}
	return dir, source, envVar, nil
}

func resolveSubCacheDir(parent, child string) string {
	if strings.TrimSpace(child) != "" {
		return child
	}
	return parent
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
		rootDir, err := imgbuild.ResolveCacheDir(effectiveCacheDir)
		if err != nil {
			fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
			return 1
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		entry, err := cache.Inspect(ctx, rootDir, fs.Arg(0), cache.InspectOptions{
			ComputeChecksum: computeChecksum,
		})
		if err != nil {
			fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
			return 1
		}
		if printJSON {
			return writeJSON(stdout, stderr, entry)
		}
		renderCacheEntry(stdout, entry)
		return 0
	}

	if computeChecksum {
		fmt.Fprintln(stderr, errStyle.Error("error: -checksum requires an entry argument"))
		fs.Usage()
		return 2
	}

	rootDir, source, envVar, err := resolveCacheDirWithSource(effectiveCacheDir)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}

	stats, err := cache.Stat(rootDir)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}
	if printJSON {
		return writeJSON(stdout, stderr, buildCacheInfoJSON(stats, source, envVar))
	}
	renderCacheInfo(stdout, stats, source, envVar)
	return 0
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

	rootDir, err := imgbuild.ResolveCacheDir(resolveSubCacheDir(parentCacheDir, cacheDir))
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}

	stats, err := cache.Stat(rootDir, categories.values...)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}
	if printJSON {
		return writeJSON(stdout, stderr, stats)
	}
	renderCacheStats(stdout, stats)
	return 0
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

	sortField, err := parseCacheSortField(sortBy)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("error: %v", err)))
		fs.Usage()
		return 2
	}

	rootDir, err := imgbuild.ResolveCacheDir(resolveSubCacheDir(parentCacheDir, cacheDir))
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}

	entries, err := cache.List(rootDir, categories.values...)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}
	sortCacheEntries(entries, sortField)

	if printJSON {
		return writeJSON(stdout, stderr, buildCacheListJSON(rootDir, entries))
	}
	renderCacheList(stdout, rootDir, entries)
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

	var before time.Time
	if strings.TrimSpace(olderThanRaw) != "" {
		d, err := parseCacheDuration(olderThanRaw)
		if err != nil {
			fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("error: invalid -older-than %q: %v", olderThanRaw, err)))
			fs.Usage()
			return 2
		}
		before = time.Now().Add(-d)
	}

	rootDir, err := imgbuild.ResolveCacheDir(resolveSubCacheDir(parentCacheDir, cacheDir))
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache error: %v", err)))
		return 1
	}

	res, err := cache.Clear(rootDir, cache.ClearOptions{
		Categories: categories.values,
		Entries:    fs.Args(),
		Before:     before,
		DryRun:     dryRun,
	})
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("cache clear failed: %v", err)))
		return 1
	}
	if printJSON {
		return writeJSON(stdout, stderr, res)
	}
	renderCacheClear(stdout, outStyle, res)
	return 0
}
