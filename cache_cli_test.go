package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bcomnes/imgbuild/pkg/cache"
)

func seedCLITestCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UTC()

	write := func(rel, data string, mt time.Time) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	write("images/0123456789abcdef-test.img.xz", "0123456789abcdef", now.Add(-10*24*time.Hour))
	write("images/.imgbuild-tmp-99", "tmp", now.Add(-1*time.Hour))
	write("vm/abcdef0123456789/vmlinuz", "kernel", now.Add(-2*time.Hour))
	write("qemu/2222333344445555/qemu-aarch64-static", "qemu", now.Add(-3*time.Hour))
	write("qemu-system/arm64-cccc3333dddd4444/partial", "x", now.Add(-4*time.Hour))
	write("apk-cache/v3.25/aarch64/main/APKINDEX.tar.gz", "idx", now.Add(-5*time.Hour))
	write("apk-cache/v3.25/aarch64/main/APKINDEX.tar.gz.meta.json", `{"etag":"\"e1\"","fetched_at":"2026-01-01T00:00:00Z"}`, now.Add(-5*time.Hour))
	write("unrelated.txt", "do not delete", now)
	return dir
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		input int64
		want  string
	}{
		{0, "0 B"},
		{1, "1 B"},
		{512, "512 B"},
		{1023, "1023 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{1024 * 1024, "1.0 MiB"},
		{1024 * 1024 * 1024, "1.0 GiB"},
		{3 * 1024 * 1024 * 1024 * 1024, "3.0 TiB"},
		{-1, "-1 B"},
		{-512, "-512 B"},
		{-1024, "-1.0 KiB"},
		{-1536, "-1.5 KiB"},
		{math.MinInt64, "-8.0 EiB"},
		{math.MaxInt64, "8.0 EiB"},
	}

	for _, tc := range tests {
		if got := formatBytes(tc.input); got != tc.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestParseCacheSortFieldAndDuration(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want cacheSortField
	}{
		{"", cacheSortCategory},
		{"category", cacheSortCategory},
		{"NAME", cacheSortName},
		{"size", cacheSortSize},
		{"modified", cacheSortModified},
	} {
		got, err := parseCacheSortField(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("parseCacheSortField(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := parseCacheSortField("oldest"); err == nil {
		t.Error("expected error for unknown sort field")
	}

	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"500ms", 500 * time.Millisecond},
		{"30s", 30 * time.Second},
		{"2h", 2 * time.Hour},
		{"1d", 24 * time.Hour},
		{"1.5d", 36 * time.Hour},
		{"2w", 14 * 24 * time.Hour},
		{"1w2d12h", 9*24*time.Hour + 12*time.Hour},
		{"+1h30m", 90 * time.Minute},
		{"100µs", 100 * time.Microsecond},
		{"100μs", 100 * time.Microsecond},
		{"100us", 100 * time.Microsecond},
		{"100ns", 100 * time.Nanosecond},
	} {
		got, err := parseCacheDuration(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("parseCacheDuration(%q) = (%v, %v), want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "   ", "0s", "-1h", "+", "10", "5y", "1.2.3d", "99999999w", "d"} {
		if got, err := parseCacheDuration(bad); err == nil {
			t.Errorf("parseCacheDuration(%q) = %v, expected error", bad, got)
		}
	}
}

func TestSortCacheEntries(t *testing.T) {
	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	makeEntries := func() []cache.Entry {
		return []cache.Entry{
			{Category: cache.CategoryVM, Name: "b", SizeBytes: 50, ModTime: base.Add(-1 * time.Hour)},
			{Category: cache.CategoryImages, Name: "c", SizeBytes: 100, ModTime: base.Add(-3 * time.Hour)},
			{Category: cache.CategoryAPK, Name: "a", SizeBytes: 10, ModTime: base},
		}
	}

	bySize := makeEntries()
	sortCacheEntries(bySize, cacheSortSize)
	if bySize[0].Name != "c" || bySize[2].Name != "a" {
		t.Fatalf("sort by size unexpected order: %+v", bySize)
	}

	byMod := makeEntries()
	sortCacheEntries(byMod, cacheSortModified)
	if byMod[0].Name != "a" || byMod[2].Name != "c" {
		t.Fatalf("sort by modified unexpected order: %+v", byMod)
	}

	byName := makeEntries()
	sortCacheEntries(byName, cacheSortName)
	if byName[0].Name != "a" || byName[2].Name != "c" {
		t.Fatalf("sort by name unexpected order: %+v", byName)
	}

	byCat := makeEntries()
	sortCacheEntries(byCat, cacheSortCategory)
	if byCat[0].Category != cache.CategoryImages || byCat[2].Category != cache.CategoryAPK {
		t.Fatalf("sort by category unexpected order: %+v", byCat)
	}
}

func TestResolveCacheDirWithSource(t *testing.T) {
	override := t.TempDir()
	got, src, _, err := resolveCacheDirWithSource(override)
	if err != nil {
		t.Fatalf("override error: %v", err)
	}
	if got != override || src != "flag" {
		t.Fatalf("got (%q, %q), want (%q, flag)", got, src, override)
	}

	envDir := t.TempDir()
	t.Setenv("IMGBUILD_CACHE_DIR", envDir)
	got, src, envVar, err := resolveCacheDirWithSource("")
	if err != nil {
		t.Fatalf("env error: %v", err)
	}
	if got != envDir || src != "env" || envVar != envDir {
		t.Fatalf("got (%q, %q, %q), want (%q, env, %q)", got, src, envVar, envDir, envDir)
	}

	t.Setenv("IMGBUILD_CACHE_DIR", "")
	got, src, envVar, err = resolveCacheDirWithSource("")
	if err != nil {
		t.Fatalf("default error: %v", err)
	}
	if src != "default" || envVar != "" || !strings.HasSuffix(got, "imgbuild") {
		t.Fatalf("got (%q, %q, %q), want default ending in imgbuild", got, src, envVar)
	}
}

func TestRunCacheCommandErrorsAndHelp(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantSub  string
	}{
		{name: "no subcommand", args: []string{"cache"}, wantCode: 2, wantSub: "Subcommands:"},
		{name: "help", args: []string{"cache", "help"}, wantCode: 0, wantSub: "Usage: imgbuild cache"},
		{name: "unknown subcommand", args: []string{"cache", "nope"}, wantCode: 2, wantSub: "unknown cache subcommand"},
		{name: "dir extra arg", args: []string{"cache", "dir", "extra"}, wantCode: 2, wantSub: "unexpected positional"},
		{name: "info checksum without entry", args: []string{"cache", "info", "-checksum"}, wantCode: 2, wantSub: "-checksum requires an entry"},
		{name: "info too many args", args: []string{"cache", "info", "a", "b"}, wantCode: 2, wantSub: "at most one entry"},
		{name: "stats invalid type", args: []string{"cache", "stats", "-type", "bogus"}, wantCode: 2, wantSub: "unknown cache category"},
		{name: "list invalid sort", args: []string{"cache", "list", "-sort", "bogus"}, wantCode: 2, wantSub: "unknown sort field"},
		{name: "clear invalid older-than", args: []string{"cache", "clear", "-older-than", "-5h"}, wantCode: 2, wantSub: "invalid -older-than"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tc.args, &out, &errOut)
			if code != tc.wantCode {
				t.Fatalf("exit=%d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, out.String(), errOut.String())
			}
			combined := out.String() + errOut.String()
			if !strings.Contains(combined, tc.wantSub) {
				t.Fatalf("output %q missing %q", combined, tc.wantSub)
			}
		})
	}
}

func TestRunCacheDirInfoStatsList(t *testing.T) {
	cacheDir := seedCLITestCache(t)

	t.Run("dir with parent flag", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if code := run([]string{"cache", "-cache-dir", cacheDir, "dir"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		if strings.TrimSpace(out.String()) != cacheDir {
			t.Fatalf("got %q, want %q", strings.TrimSpace(out.String()), cacheDir)
		}
	})

	t.Run("info overview text and json", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if code := run([]string{"cache", "info", "-cache-dir", cacheDir}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), "Cache dir:") || !strings.Contains(out.String(), "Categories:") {
			t.Fatalf("unexpected info output:\n%s", out.String())
		}

		out.Reset()
		if code := run([]string{"cache", "info", "-cache-dir", cacheDir, "-json"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		var info cacheInfoJSON
		if err := json.Unmarshal(out.Bytes(), &info); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, out.String())
		}
		if info.TotalEntries != 6 || info.Source != "flag" || info.Categories[0].Description == "" {
			t.Fatalf("unexpected info json: %+v", info)
		}
	})

	t.Run("info single entry with checksum", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if code := run([]string{"cache", "info", "-cache-dir", cacheDir, "-checksum", "images/0123456789abcdef-test.img.xz"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), "SHA-256:") || !strings.Contains(out.String(), "Filename:  test.img.xz") {
			t.Fatalf("unexpected entry info:\n%s", out.String())
		}
	})

	t.Run("stats with repeatable and comma-separated types", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if code := run([]string{"cache", "-cache-dir", cacheDir, "stats", "-type", "images,vm", "-type", "apk", "-json"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		var st cache.Stats
		if err := json.Unmarshal(out.Bytes(), &st); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if len(st.Categories) != 3 {
			t.Fatalf("got %d categories, want 3", len(st.Categories))
		}

		out.Reset()
		if code := run([]string{"cache", "-cache-dir", cacheDir, "stats"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), "SHARE") || !strings.Contains(out.String(), "TOTAL") {
			t.Fatalf("unexpected stats output:\n%s", out.String())
		}
	})

	t.Run("list and ls alias", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if code := run([]string{"cache", "ls", "-cache-dir", cacheDir, "-sort", "size"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), "[temp]") || !strings.Contains(out.String(), "[incomplete]") {
			t.Fatalf("expected [temp] and [incomplete] markers:\n%s", out.String())
		}

		out.Reset()
		if code := run([]string{"cache", "list", "-cache-dir", cacheDir, "-type", "images", "-json"}, &out, &errOut); code != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		var parsed cacheListJSON
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if parsed.Count != 2 || len(parsed.Entries) != 2 {
			t.Fatalf("unexpected list json: %+v", parsed)
		}
	})
}

func TestRunCacheClearAndCompletions(t *testing.T) {
	cacheDir := seedCLITestCache(t)

	var out, errOut bytes.Buffer
	if code := run([]string{"cache", "clear", "-cache-dir", cacheDir, "-dry-run", "-older-than", "7d"}, &out, &errOut); code != 0 {
		t.Fatalf("dry-run exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Would remove 1 entry(ies)") {
		t.Fatalf("unexpected dry-run output:\n%s", out.String())
	}

	out.Reset()
	if code := run([]string{"cache", "clear", "-cache-dir", cacheDir, "-older-than", "7d", "-json"}, &out, &errOut); code != 0 {
		t.Fatalf("clear older-than exit=%d stderr=%q", code, errOut.String())
	}
	var res cache.ClearResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(res.Entries) != 1 || res.DryRun {
		t.Fatalf("unexpected clear result: %+v", res)
	}

	out.Reset()
	if code := run([]string{"cache", "clear", "-cache-dir", cacheDir}, &out, &errOut); code != 0 {
		t.Fatalf("clear all exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Removed 5 entry(ies)") {
		t.Fatalf("unexpected clear all output:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "unrelated.txt")); err != nil {
		t.Fatalf("unrelated.txt must remain: %v", err)
	}

	out.Reset()
	if code := run([]string{"cache", "clear", "-cache-dir", cacheDir}, &out, &errOut); code != 0 {
		t.Fatalf("clear empty exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "No matching cache entries") {
		t.Fatalf("unexpected empty clear output:\n%s", out.String())
	}

	// Verify completions advertise cache subcommands.
	for _, shell := range []string{"bash", "zsh"} {
		out.Reset()
		errOut.Reset()
		if code := run([]string{"completion", shell}, &out, &errOut); code != 0 {
			t.Fatalf("completion %s exit=%d stderr=%q", shell, code, errOut.String())
		}
		if !strings.Contains(out.String(), "cache") || !strings.Contains(out.String(), "qemu-system") {
			t.Fatalf("%s completion missing cache entries", shell)
		}
	}
}
