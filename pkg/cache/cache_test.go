package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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

func seedTestCache(t *testing.T, cacheDir string, base time.Time) {
	t.Helper()

	// Unrelated file/dir outside managed categories must never be counted or cleared.
	writeFileWithTime(t, filepath.Join(cacheDir, "unrelated.txt"), []byte("keep me"), base)
	writeFileWithTime(t, filepath.Join(cacheDir, "other-dir", "keep.bin"), []byte("keep dir"), base)

	// images: normal cached image + leftover temp file.
	writeFileWithTime(t, filepath.Join(cacheDir, "images", "0123456789abcdef-archlinux.img.xz"), []byte("0123456789"), base.Add(-48*time.Hour))
	writeFileWithTime(t, filepath.Join(cacheDir, "images", ".imgbuild-tmp-12345"), []byte("tmp"), base.Add(-1*time.Hour))

	// vm: materialized + auto-built.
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

func TestAllCategoriesAndParseCategory(t *testing.T) {
	cats := AllCategories()
	if len(cats) != 5 {
		t.Fatalf("AllCategories len = %d, want 5", len(cats))
	}
	for _, tc := range []struct {
		in   string
		want Category
	}{
		{"images", CategoryImages},
		{" IMAGES ", CategoryImages},
		{"vm", CategoryVM},
		{"qemu", CategoryQemu},
		{"qemu-system", CategoryQemuSystem},
		{"apk", CategoryAPK},
		{"apk-cache", CategoryAPK},
	} {
		got, err := ParseCategory(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseCategory(%q) = (%q, %v), want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseCategory("bogus"); !errors.Is(err, ErrUnknownCategory) {
		t.Fatalf("expected ErrUnknownCategory, got %v", err)
	}
}

func TestEmptyRootDirRejected(t *testing.T) {
	if _, err := Stat("   "); err == nil {
		t.Error("Stat empty rootDir expected error")
	}
	if _, err := List(""); err == nil {
		t.Error("List empty rootDir expected error")
	}
	if _, err := Inspect(context.Background(), "", "x", InspectOptions{}); err == nil {
		t.Error("Inspect empty rootDir expected error")
	}
	if _, err := Clear("", ClearOptions{}); err == nil {
		t.Error("Clear empty rootDir expected error")
	}
}

func TestStatMissingAndEmpty(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	st, err := Stat(missing)
	if err != nil {
		t.Fatalf("Stat missing error: %v", err)
	}
	if st.Exists || st.TotalEntries != 0 || st.TotalBytes != 0 || len(st.Categories) != 5 {
		t.Fatalf("unexpected stats for missing cache: %+v", st)
	}

	entries, err := List(missing)
	if err != nil {
		t.Fatalf("List missing error: %v", err)
	}
	if entries == nil || len(entries) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", entries)
	}
}

func TestStatAndList(t *testing.T) {
	cacheDir := t.TempDir()
	base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	seedTestCache(t, cacheDir, base)

	st, err := Stat(cacheDir)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if !st.Exists {
		t.Fatal("expected Exists=true")
	}
	// images: 2, vm: 2, qemu: 1, qemu-system: 3, apk: 3 (APKINDEX folded + orphan meta + busybox) => 11
	if st.TotalEntries != 11 {
		t.Fatalf("TotalEntries = %d, want 11", st.TotalEntries)
	}
	if !st.OldestModTime.Equal(base.Add(-72 * time.Hour)) {
		t.Fatalf("OldestModTime = %v, want %v", st.OldestModTime, base.Add(-72*time.Hour))
	}

	// Category filter and deduplication.
	filtered, err := List(cacheDir, CategoryAPK, CategoryImages, CategoryImages)
	if err != nil {
		t.Fatalf("List filtered failed: %v", err)
	}
	if len(filtered) != 5 {
		t.Fatalf("filtered len = %d, want 5", len(filtered))
	}
	if filtered[0].Category != CategoryImages || filtered[len(filtered)-1].Category != CategoryAPK {
		t.Fatalf("List not in canonical category order: %+v", filtered)
	}

	all, err := List(cacheDir)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	byID := make(map[string]Entry, len(all))
	for _, e := range all {
		byID[e.ID()] = e
	}

	img := byID["images/0123456789abcdef-archlinux.img.xz"]
	if img.Key != "0123456789abcdef" || img.Filename != "archlinux.img.xz" || img.Temporary || img.Kind != KindFile {
		t.Fatalf("unexpected image entry: %+v", img)
	}
	if !byID["images/.imgbuild-tmp-12345"].Temporary {
		t.Fatal("expected leftover temp image to be marked Temporary")
	}
	if vm := byID["vm/auto-arm64-1111222233334444"]; vm.Arch != "arm64" || vm.Key != "1111222233334444" || vm.Kind != KindDir {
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

func TestInspect(t *testing.T) {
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
		e, err := Inspect(context.Background(), cacheDir, target, InspectOptions{ComputeChecksum: true})
		if err != nil {
			t.Fatalf("Inspect(%q) error: %v", target, err)
		}
		if e.SHA256 != wantDigest {
			t.Fatalf("SHA256 = %q, want %q", e.SHA256, wantDigest)
		}
	}

	// Directory entry populates sorted Files list.
	dirEntry, err := Inspect(context.Background(), cacheDir, "vm/abcdef0123456789", InspectOptions{})
	if err != nil {
		t.Fatalf("Inspect dir error: %v", err)
	}
	if !slices.Equal(dirEntry.Files, []string{"initramfs.cpio.gz", "vmlinuz"}) {
		t.Fatalf("Files = %v, want [initramfs.cpio.gz vmlinuz]", dirEntry.Files)
	}

	// Ambiguous prefix returns typed AmbiguousEntryError matching ErrAmbiguous.
	_, err = Inspect(context.Background(), cacheDir, "v3.25/aarch64/main/", InspectOptions{})
	var ambErr *AmbiguousEntryError
	if !errors.Is(err, ErrAmbiguous) || !errors.As(err, &ambErr) || len(ambErr.Matches) != 2 {
		t.Fatalf("expected AmbiguousEntryError with 2 matches, got %v", err)
	}

	// Not found wraps ErrNotFound.
	if _, err := Inspect(context.Background(), cacheDir, "does-not-exist", InspectOptions{}); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "does-not-exist") {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Empty target rejected.
	if _, err := Inspect(context.Background(), cacheDir, "   ", InspectOptions{}); err == nil {
		t.Fatal("expected error for empty target")
	}

	// Cancelled context when computing checksum.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Inspect(ctx, cacheDir, "0123456789abcdef", InspectOptions{ComputeChecksum: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestClear(t *testing.T) {
	t.Run("dry run preserves everything", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		seedTestCache(t, cacheDir, base)

		res, err := Clear(cacheDir, ClearOptions{DryRun: true})
		if err != nil {
			t.Fatalf("Clear dry run failed: %v", err)
		}
		if !res.DryRun || len(res.Entries) != 11 {
			t.Fatalf("unexpected dry run result: %+v", res)
		}
		st, _ := Stat(cacheDir)
		if st.TotalEntries != 11 {
			t.Fatalf("dry run removed entries: remaining=%d", st.TotalEntries)
		}
	})

	t.Run("full clear keeps unrelated files", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		seedTestCache(t, cacheDir, base)

		res, err := Clear(cacheDir, ClearOptions{})
		if err != nil {
			t.Fatalf("Clear failed: %v", err)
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
		for _, cat := range AllCategories() {
			if _, err := os.Stat(filepath.Join(cacheDir, cat.DirName())); !os.IsNotExist(err) {
				t.Fatalf("category dir %s still exists", cat.DirName())
			}
		}
	})

	t.Run("explicit entries fail fast before deletion and deduplicate", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		seedTestCache(t, cacheDir, base)

		if _, err := Clear(cacheDir, ClearOptions{
			Entries: []string{"0123456789abcdef", "missing-entry"},
		}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing target, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "images", "0123456789abcdef-archlinux.img.xz")); err != nil {
			t.Fatal("first entry should not have been removed when second target failed")
		}

		res, err := Clear(cacheDir, ClearOptions{
			Entries: []string{"0123456789abcdef", "images/0123456789abcdef-archlinux.img.xz"},
		})
		if err != nil {
			t.Fatalf("Clear deduplicated failed: %v", err)
		}
		if len(res.Entries) != 1 {
			t.Fatalf("expected 1 deduplicated entry, got %d", len(res.Entries))
		}
	})

	t.Run("before removes folded apk sidecar and prunes empty parents", func(t *testing.T) {
		cacheDir := t.TempDir()
		base := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		idxPath := filepath.Join(cacheDir, "apk-cache", "v3.25", "aarch64", "main", "APKINDEX.tar.gz")
		writeFileWithTime(t, idxPath, []byte("old-idx"), base.Add(-10*24*time.Hour))
		writeFileWithTime(t, idxPath+".meta.json", []byte(`{"etag":"old"}`), base.Add(-9*24*time.Hour))

		res, err := Clear(cacheDir, ClearOptions{
			Categories: []Category{CategoryAPK},
			Before:     base.Add(-7 * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("Clear before failed: %v", err)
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
		res, err := Clear(missing, ClearOptions{})
		if err != nil {
			t.Fatalf("Clear missing error: %v", err)
		}
		if res.Entries == nil || len(res.Entries) != 0 {
			t.Fatalf("expected empty non-nil entries, got %#v", res.Entries)
		}
	})
}
