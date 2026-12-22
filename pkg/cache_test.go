package imgbuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeFileWithTime(t *testing.T, path string, data []byte, mt time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func TestResolveCacheDirInfo(t *testing.T) {
	override := t.TempDir()
	got, src, err := ResolveCacheDirInfo(override)
	if err != nil {
		t.Fatalf("override error: %v", err)
	}
	if got != override || src != CacheDirSourceFlag {
		t.Fatalf("got (%q, %q), want (%q, %q)", got, src, override, CacheDirSourceFlag)
	}

	envDir := t.TempDir()
	t.Setenv("IMGBUILD_CACHE_DIR", envDir)
	got, src, err = ResolveCacheDirInfo("")
	if err != nil {
		t.Fatalf("env error: %v", err)
	}
	if got != envDir || src != CacheDirSourceEnv {
		t.Fatalf("got (%q, %q), want (%q, %q)", got, src, envDir, CacheDirSourceEnv)
	}

	t.Setenv("IMGBUILD_CACHE_DIR", "")
	got, src, err = ResolveCacheDirInfo("")
	if err != nil {
		t.Fatalf("default error: %v", err)
	}
	if src != CacheDirSourceDefault || !strings.HasSuffix(got, filepath.Join("imgbuild")) {
		t.Fatalf("got (%q, %q), want default ending in imgbuild", got, src)
	}
}

func TestParseCacheCategoryAndSortAndDuration(t *testing.T) {
	cats := AllCacheCategories()
	if len(cats) != 5 {
		t.Fatalf("AllCacheCategories len = %d, want 5", len(cats))
	}
	for _, tc := range []struct {
		in   string
		want CacheCategory
	}{
		{"images", CacheCategoryImages},
		{" IMAGES ", CacheCategoryImages},
		{"vm", CacheCategoryVM},
		{"qemu", CacheCategoryQemu},
		{"qemu-system", CacheCategoryQemuSystem},
		{"apk", CacheCategoryAPK},
		{"apk-cache", CacheCategoryAPK},
	} {
		got, err := ParseCacheCategory(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseCacheCategory(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseCacheCategory("bogus"); err == nil {
		t.Error("expected error for unknown category")
	}

	for _, tc := range []struct {
		in   string
		want CacheSortField
	}{
		{"", CacheSortCategory},
		{"category", CacheSortCategory},
		{"NAME", CacheSortName},
		{"size", CacheSortSize},
		{"modified", CacheSortModified},
	} {
		got, err := ParseCacheSortField(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseCacheSortField(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseCacheSortField("oldest"); err == nil {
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
		got, err := ParseCacheDuration(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseCacheDuration(%q) = (%v, %v), want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "   ", "0s", "-1h", "+", "10", "5y", "1.2.3d", "99999999w", "d"} {
		if got, err := ParseCacheDuration(bad); err == nil {
			t.Errorf("ParseCacheDuration(%q) = %v, expected error", bad, got)
		}
	}
}

func seedTestCache(t *testing.T, cacheDir string, base time.Time) {
	t.Helper()

	// Unrelated file/dir outside managed categories must never be counted or cleared.
	writeFileWithTime(t, filepath.Join(cacheDir, "unrelated.txt"), []byte("keep me"), base)
	writeFileWithTime(t, filepath.Join(cacheDir, "other-dir", "keep.bin"), []byte("keep dir"), base)

	// images: normal cached image + leftover temp file.
	writeFileWithTime(t, filepath.Join(cacheDir, "images", "0123456789abcdef-archlinux.img.xz"), []byte("0123456789"), base.Add(-48*time.Hour))
	writeFileWithTime(t, filepath.Join(cacheDir, "images", ".imgbuild-tmp-12345"), []byte("tmp"), base.Add(-1*time.Hour))

	// vm: materialized + auto-built + temp dir.
	vmDir := filepath.Join(cacheDir, "vm", "abcdef0123456789")
	writeFileWithTime(t, filepath.Join(vmDir, "vmlinuz"), []byte("kernel-bytes"), base.Add(-24*time.Hour))
	writeFileWithTime(t, filepath.Join(vmDir, "initramfs.cpio.gz"), []byte("initrd"), base.Add(-24*time.Hour))
	autoVMDir := filepath.Join(cacheDir, "vm", "auto-arm64-1111222233334444")
	writeFileWithTime(t, filepath.Join(autoVMDir, "vmlinuz"), []byte("k"), base.Add(-12*time.Hour))
	writeFileWithTime(t, filepath.Join(autoVMDir, "initramfs.cpio.gz"), []byte("i"), base.Add(-12*time.Hour))
	if err := os.Chtimes(vmDir, base.Add(-24*time.Hour), base.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(autoVMDir, base.Add(-12*time.Hour), base.Add(-12*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// qemu: static user-mode binary.
	qemuDir := filepath.Join(cacheDir, "qemu", "2222333344445555")
	writeFileWithTime(t, filepath.Join(qemuDir, "qemu-aarch64-static"), []byte("qemu-bin-data-123456"), base.Add(-36*time.Hour))
	if err := os.Chtimes(qemuDir, base.Add(-36*time.Hour), base.Add(-36*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// qemu-system: ready bundle with symlink, incomplete bundle, and auto archive.
	qsReady := filepath.Join(cacheDir, "qemu-system", "amd64-aaaa1111bbbb2222")
	writeFileWithTime(t, filepath.Join(qsReady, ".ready"), []byte("ok\n"), base.Add(-6*time.Hour))
	writeFileWithTime(t, filepath.Join(qsReady, "usr", "bin", "qemu-system-x86_64"), []byte("qemu-sys"), base.Add(-6*time.Hour))
	if err := os.Symlink("/nonexistent/target", filepath.Join(qsReady, "usr", "bin", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(qsReady, base.Add(-6*time.Hour), base.Add(-6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	qsIncomplete := filepath.Join(cacheDir, "qemu-system", "arm64-cccc3333dddd4444")
	writeFileWithTime(t, filepath.Join(qsIncomplete, "partial"), []byte("x"), base.Add(-72*time.Hour))
	if err := os.Chtimes(qsIncomplete, base.Add(-72*time.Hour), base.Add(-72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	qsAuto := filepath.Join(cacheDir, "qemu-system", "auto-archive-amd64-eeee5555ffff6666")
	writeFileWithTime(t, filepath.Join(qsAuto, "qemu-system.tar.zst"), []byte("archive"), base.Add(-3*time.Hour))
	if err := os.Chtimes(qsAuto, base.Add(-3*time.Hour), base.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// apk-cache: APKINDEX + .meta.json (folded), an orphaned .meta.json, and a .apk package.
	idxPath := filepath.Join(cacheDir, "apk-cache", "v3.25", "aarch64", "main", "APKINDEX.tar.gz")
	writeFileWithTime(t, idxPath, []byte("index-gz"), base.Add(-10*time.Hour))
	writeFileWithTime(t, idxPath+".meta.json", []byte(`{"etag":"\"abc\"","last_modified":"Mon, 01 Jan 2026 00:00:00 GMT","fetched_at":"2026-01-01T00:00:00Z"}`), base.Add(-5*time.Hour))
	orphanMeta := filepath.Join(cacheDir, "apk-cache", "v3.25", "x86_64", "main", "APKINDEX.tar.gz.meta.json")
	writeFileWithTime(t, orphanMeta, []byte(`{"etag":"orphan"}`), base.Add(-2*time.Hour))
	pkgPath := filepath.Join(cacheDir, "apk-cache", "v3.25", "aarch64", "main", "busybox-1.36.1-r1.apk")
	writeFileWithTime(t, pkgPath, []byte("busybox-apk-bytes"), base.Add(-10*time.Hour))
}

func TestGetCacheInfoMissingAndEmpty(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	info, err := GetCacheInfo(CacheStatsOptions{CacheDir: missing})
	if err != nil {
		t.Fatalf("GetCacheInfo missing error: %v", err)
	}
	if info.Exists || info.TotalEntries != 0 || info.TotalBytes != 0 || len(info.Categories) != 5 {
		t.Fatalf("unexpected info for missing cache: %+v", info)
	}

	entries, err := ListCache(CacheListOptions{CacheDir: missing})
	if err != nil {
		t.Fatalf("ListCache missing error: %v", err)
	}
	if entries == nil || len(entries) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", entries)
	}
}

func TestGetCacheInfoAndListCache(t *testing.T) {
	cacheDir := t.TempDir()
	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	seedTestCache(t, cacheDir, base)

	info, err := GetCacheInfo(CacheStatsOptions{CacheDir: cacheDir})
	if err != nil {
		t.Fatalf("GetCacheInfo failed: %v", err)
	}
	if !info.Exists {
		t.Fatal("expected Exists=true")
	}
	// images: 2, vm: 2, qemu: 1, qemu-system: 3, apk: 3 (APKINDEX folded + orphan meta + busybox) => 11
	if info.TotalEntries != 11 {
		t.Fatalf("TotalEntries = %d, want 11", info.TotalEntries)
	}
	if info.Source != CacheDirSourceFlag {
		t.Fatalf("Source = %q, want flag", info.Source)
	}
	if !info.OldestModTime.Equal(base.Add(-72 * time.Hour)) {
		t.Fatalf("OldestModTime = %v, want %v", info.OldestModTime, base.Add(-72*time.Hour))
	}

	// Verify sorting modes.
	bySize, err := ListCache(CacheListOptions{CacheDir: cacheDir, Sort: CacheSortSize})
	if err != nil {
		t.Fatalf("ListCache size failed: %v", err)
	}
	if bySize[0].SizeBytes < bySize[len(bySize)-1].SizeBytes {
		t.Fatalf("ListCache size not descending: %+v", bySize)
	}

	byMod, err := ListCache(CacheListOptions{CacheDir: cacheDir, Sort: CacheSortModified})
	if err != nil {
		t.Fatalf("ListCache modified failed: %v", err)
	}
	if byMod[0].ModTime.Before(byMod[len(byMod)-1].ModTime) {
		t.Fatalf("ListCache modified not descending: %+v", byMod)
	}

	byName, err := ListCache(CacheListOptions{CacheDir: cacheDir, Sort: CacheSortName})
	if err != nil {
		t.Fatalf("ListCache name failed: %v", err)
	}
	if byName[0].Name > byName[len(byName)-1].Name {
		t.Fatalf("ListCache name not ascending: %+v", byName)
	}

	// Verify metadata parsing across categories.
	byID := make(map[string]CacheEntry, len(byName))
	for _, e := range byName {
		byID[e.EntryID()] = e
	}

	img := byID["images/0123456789abcdef-archlinux.img.xz"]
	if img.Key != "0123456789abcdef" || img.Filename != "archlinux.img.xz" || img.Temporary {
		t.Fatalf("unexpected image entry: %+v", img)
	}
	if !byID["images/.imgbuild-tmp-12345"].Temporary {
		t.Fatal("expected leftover temp image to be marked Temporary")
	}
	if vm := byID["vm/auto-arm64-1111222233334444"]; vm.Arch != "arm64" || vm.Key != "1111222233334444" {
		t.Fatalf("unexpected auto vm entry: %+v", vm)
	}
	if q := byID["qemu/2222333344445555"]; q.Arch != "arm64" || q.Filename != "qemu-aarch64-static" {
		t.Fatalf("unexpected qemu entry: %+v", q)
	}
	qsReady := byID["qemu-system/amd64-aaaa1111bbbb2222"]
	if qsReady.Ready == nil || !*qsReady.Ready || qsReady.Arch != "amd64" || qsReady.FileCount != 2 {
		t.Fatalf("unexpected ready qemu-system entry: %+v", qsReady)
	}
	qsInc := byID["qemu-system/arm64-cccc3333dddd4444"]
	if qsInc.Ready == nil || *qsInc.Ready {
		t.Fatalf("unexpected incomplete qemu-system entry: %+v", qsInc)
	}
	idxEntry := byID["apk/v3.25/aarch64/main/APKINDEX.tar.gz"]
	if idxEntry.APKIndex == nil || idxEntry.APKIndex.ETag != `"abc"` || idxEntry.FileCount != 2 || idxEntry.Arch != "aarch64" {
		t.Fatalf("unexpected folded APKINDEX entry: %+v", idxEntry)
	}
	if _, ok := byID["apk/v3.25/x86_64/main/APKINDEX.tar.gz.meta.json"]; !ok {
		t.Fatal("expected orphaned .meta.json to remain listed")
	}
}

func TestInspectCacheEntry(t *testing.T) {
	cacheDir := t.TempDir()
	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	seedTestCache(t, cacheDir, base)

	imgContent := []byte("0123456789")
	sum := sha256.Sum256(imgContent)
	wantDigest := hex.EncodeToString(sum[:])

	imgPath := filepath.Join(cacheDir, "images", "0123456789abcdef-archlinux.img.xz")
	for _, target := range []string{
		imgPath,
		"images/0123456789abcdef-archlinux.img.xz",
		"0123456789abcdef-archlinux.img.xz",
		"0123456789abcdef",
	} {
		e, err := InspectCacheEntry(context.Background(), target, CacheInspectOptions{
			CacheDir:        cacheDir,
			ComputeChecksum: true,
		})
		if err != nil {
			t.Fatalf("InspectCacheEntry(%q) error: %v", target, err)
		}
		if e.SHA256 != wantDigest {
			t.Fatalf("SHA256 = %q, want %q", e.SHA256, wantDigest)
		}
	}

	// Directory entry populates sorted Files list.
	dirEntry, err := InspectCacheEntry(context.Background(), "vm/abcdef0123456789", CacheInspectOptions{CacheDir: cacheDir})
	if err != nil {
		t.Fatalf("InspectCacheEntry dir error: %v", err)
	}
	if !slices.Equal(dirEntry.Files, []string{"initramfs.cpio.gz", "vmlinuz"}) {
		t.Fatalf("Files = %v, want [initramfs.cpio.gz vmlinuz]", dirEntry.Files)
	}

	// Ambiguous prefix.
	if _, err := InspectCacheEntry(context.Background(), "v3.25/aarch64/main/", CacheInspectOptions{CacheDir: cacheDir}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous error, got %v", err)
	}

	// Not found.
	if _, err := InspectCacheEntry(context.Background(), "does-not-exist", CacheInspectOptions{CacheDir: cacheDir}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found error, got %v", err)
	}

	// Cancelled context when computing checksum.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := InspectCacheEntry(ctx, "0123456789abcdef", CacheInspectOptions{CacheDir: cacheDir, ComputeChecksum: true}); err == nil {
		t.Fatal("expected cancellation error")
	}
}

func TestClearCache(t *testing.T) {
	t.Run("negative duration rejected", func(t *testing.T) {
		if _, err := ClearCache(CacheClearOptions{CacheDir: t.TempDir(), OlderThan: -time.Hour}); err == nil {
			t.Fatal("expected error for negative OlderThan")
		}
	})

	t.Run("dry run preserves everything", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		seedTestCache(t, cacheDir, base)

		res, err := ClearCache(CacheClearOptions{CacheDir: cacheDir, DryRun: true})
		if err != nil {
			t.Fatalf("ClearCache dry run failed: %v", err)
		}
		if !res.DryRun || len(res.Entries) != 11 {
			t.Fatalf("unexpected dry run result: %+v", res)
		}
		info, _ := GetCacheInfo(CacheStatsOptions{CacheDir: cacheDir})
		if info.TotalEntries != 11 {
			t.Fatalf("dry run removed entries: remaining=%d", info.TotalEntries)
		}
	})

	t.Run("full clear keeps unrelated files", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		seedTestCache(t, cacheDir, base)

		res, err := ClearCache(CacheClearOptions{CacheDir: cacheDir})
		if err != nil {
			t.Fatalf("ClearCache failed: %v", err)
		}
		if len(res.Entries) != 11 {
			t.Fatalf("removed %d entries, want 11", len(res.Entries))
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "unrelated.txt")); err != nil {
			t.Fatalf("unrelated file was deleted: %v", err)
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "other-dir", "keep.bin")); err != nil {
			t.Fatalf("unrelated dir was deleted: %v", err)
		}
		for _, cat := range AllCacheCategories() {
			if _, err := os.Stat(filepath.Join(cacheDir, cat.DirName())); !os.IsNotExist(err) {
				t.Fatalf("category dir %s still exists", cat.DirName())
			}
		}
	})

	t.Run("explicit entries fail fast before deletion and deduplicate", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		seedTestCache(t, cacheDir, base)

		if _, err := ClearCache(CacheClearOptions{
			CacheDir: cacheDir,
			Entries:  []string{"0123456789abcdef", "missing-entry"},
		}); err == nil {
			t.Fatal("expected error for missing target")
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "images", "0123456789abcdef-archlinux.img.xz")); err != nil {
			t.Fatal("first entry should not have been removed when second target failed")
		}

		res, err := ClearCache(CacheClearOptions{
			CacheDir: cacheDir,
			Entries:  []string{"0123456789abcdef", "images/0123456789abcdef-archlinux.img.xz"},
		})
		if err != nil {
			t.Fatalf("ClearCache deduplicated failed: %v", err)
		}
		if len(res.Entries) != 1 {
			t.Fatalf("expected 1 deduplicated entry, got %d", len(res.Entries))
		}
	})

	t.Run("older than removes folded apk sidecar and prunes empty parents", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		idxPath := filepath.Join(cacheDir, "apk-cache", "v3.25", "aarch64", "main", "APKINDEX.tar.gz")
		writeFileWithTime(t, idxPath, []byte("old-idx"), base.Add(-10*24*time.Hour))
		writeFileWithTime(t, idxPath+".meta.json", []byte(`{"etag":"old"}`), base.Add(-9*24*time.Hour))

		res, err := ClearCache(CacheClearOptions{
			CacheDir:   cacheDir,
			Categories: []CacheCategory{CacheCategoryAPK},
			OlderThan:  7 * 24 * time.Hour,
			Now:        base,
		})
		if err != nil {
			t.Fatalf("ClearCache older-than failed: %v", err)
		}
		if len(res.Entries) != 1 || res.RemovedFiles != 2 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if _, err := os.Stat(idxPath); !os.IsNotExist(err) {
			t.Fatal("APKINDEX should be removed")
		}
		if _, err := os.Stat(idxPath + ".meta.json"); !os.IsNotExist(err) {
			t.Fatal("folded .meta.json should be removed")
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "apk-cache")); !os.IsNotExist(err) {
			t.Fatal("empty apk-cache dir should be pruned")
		}
		if _, err := os.Stat(cacheDir); err != nil {
			t.Fatal("cache root directory must never be removed")
		}
	})

	t.Run("missing cache dir succeeds with empty result", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		res, err := ClearCache(CacheClearOptions{CacheDir: missing})
		if err != nil {
			t.Fatalf("ClearCache missing error: %v", err)
		}
		if res.Entries == nil || len(res.Entries) != 0 {
			t.Fatalf("expected empty non-nil entries, got %#v", res.Entries)
		}
	})
}
