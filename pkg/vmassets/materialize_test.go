package vmassets

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestMaterialize(t *testing.T) {
	cacheDir := t.TempDir()
	k := []byte("fake-kernel-bytes")
	initrd := []byte("fake-initramfs-bytes")

	b1, err := Materialize(cacheDir, k, initrd)
	if err != nil {
		t.Fatalf("Materialize failed: %v", err)
	}

	gotK, err := os.ReadFile(b1.KernelPath)
	if err != nil || !bytes.Equal(gotK, k) {
		t.Fatalf("kernel mismatch: %q, err=%v", gotK, err)
	}
	gotI, err := os.ReadFile(b1.InitramfsPath)
	if err != nil || !bytes.Equal(gotI, initrd) {
		t.Fatalf("initramfs mismatch: %q, err=%v", gotI, err)
	}

	b2, err := Materialize(cacheDir, k, initrd)
	if err != nil {
		t.Fatalf("second Materialize failed: %v", err)
	}
	if b1.KernelPath != b2.KernelPath || b1.InitramfsPath != b2.InitramfsPath {
		t.Fatalf("expected deterministic cache paths: %+v vs %+v", b1, b2)
	}

	if _, err := Materialize(cacheDir, nil, initrd); err == nil {
		t.Fatal("expected error for empty kernel")
	}
}

func TestMaterializeDecompressesCompressedARM64Kernel(t *testing.T) {
	cacheDir := t.TempDir()
	rawImage := []byte("RAW-UNCOMPRESSED-ARM64-LINUX-IMAGE")
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(rawImage)
	_ = gw.Close()

	b, err := materializeForArch(cacheDir, "arm64", gzBuf.Bytes(), []byte("initrd"))
	if err != nil {
		t.Fatalf("materializeForArch failed: %v", err)
	}
	got, err := os.ReadFile(b.KernelPath)
	if err != nil {
		t.Fatalf("read materialized kernel: %v", err)
	}
	if !bytes.Equal(got, rawImage) {
		t.Fatalf("kernel = %q, want %q", got, rawImage)
	}

	// Second call reuses already-decompressed file.
	b2, err := materializeForArch(cacheDir, "arm64", gzBuf.Bytes(), []byte("initrd"))
	if err != nil {
		t.Fatalf("second materializeForArch failed: %v", err)
	}
	if b2.KernelPath != b.KernelPath {
		t.Fatalf("cache path changed: %s vs %s", b2.KernelPath, b.KernelPath)
	}
}

func TestMaterializeQemuSystem(t *testing.T) {
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	entries := []struct {
		name    string
		data    []byte
		mode    int64
		symlink string
	}{
		{name: "lib/libc.musl-x86_64.so.1", data: []byte("musl"), mode: 0o755},
		{name: "lib/ld-musl-x86_64.so.1", symlink: "libc.musl-x86_64.so.1"},
		{name: "usr/lib/libslirp.so.0", data: []byte("slirp"), mode: 0o755},
		{name: "usr/bin/qemu-system-x86_64", data: []byte("qemu"), mode: 0o755},
		{name: "usr/share/qemu/bios-256k.bin", data: []byte("bios"), mode: 0o644},
	}
	for _, e := range entries {
		hdr := tar.Header{Name: e.name}
		if e.symlink != "" {
			hdr.Typeflag = tar.TypeSymlink
			hdr.Mode = 0o777
			hdr.Linkname = e.symlink
		} else {
			hdr.Typeflag = tar.TypeReg
			hdr.Mode = e.mode
			hdr.Size = int64(len(e.data))
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = tw.Close()
	_ = zw.Close()

	cacheDir := t.TempDir()
	b1, err := MaterializeQemuSystem(cacheDir, "amd64", buf.Bytes())
	if err != nil {
		t.Fatalf("MaterializeQemuSystem failed: %v", err)
	}
	if !strings.HasSuffix(b1.LoaderPath, filepath.Join("lib", "ld-musl-x86_64.so.1")) {
		t.Fatalf("unexpected loader path: %s", b1.LoaderPath)
	}
	if !strings.HasSuffix(b1.QemuPath, filepath.Join("usr", "bin", "qemu-system-x86_64")) {
		t.Fatalf("unexpected qemu path: %s", b1.QemuPath)
	}
	if !strings.Contains(b1.LibraryPath, filepath.Join(b1.RootDir, "lib")) || !strings.Contains(b1.LibraryPath, filepath.Join(b1.RootDir, "usr", "lib")) {
		t.Fatalf("unexpected library path: %s", b1.LibraryPath)
	}
	if len(b1.DataDirs) != 1 {
		t.Fatalf("DataDirs = %v, want 1", b1.DataDirs)
	}

	b2, err := MaterializeQemuSystem(cacheDir, "amd64", buf.Bytes())
	if err != nil {
		t.Fatalf("second MaterializeQemuSystem failed: %v", err)
	}
	if b1.RootDir != b2.RootDir {
		t.Fatalf("cache dir changed: %s vs %s", b1.RootDir, b2.RootDir)
	}

	// Concurrent MaterializeQemuSystem calls sharing an empty cacheDir must all succeed.
	concurrentCache := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			b, err := MaterializeQemuSystem(concurrentCache, "amd64", buf.Bytes())
			if err != nil {
				errs <- err
				return
			}
			if _, statErr := os.Stat(b.QemuPath); statErr != nil {
				errs <- statErr
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent MaterializeQemuSystem failed: %v", err)
	}
}

func TestExtractTarZstRejectsEscapingSymlinks(t *testing.T) {
	makeArchive := func(t *testing.T, entries []tar.Header, bodies [][]byte) []byte {
		t.Helper()
		var buf bytes.Buffer
		zw, err := zstd.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		tw := tar.NewWriter(zw)
		for i, hdr := range entries {
			if err := tw.WriteHeader(&hdr); err != nil {
				t.Fatal(err)
			}
			if i < len(bodies) && len(bodies[i]) > 0 {
				if _, err := tw.Write(bodies[i]); err != nil {
					t.Fatal(err)
				}
			}
		}
		_ = tw.Close()
		_ = zw.Close()
		return buf.Bytes()
	}

	for _, tc := range []struct {
		name   string
		link   string
		target string
	}{
		{name: "absolute symlink target", link: "lib/bad.so", target: "/etc/passwd"},
		{name: "relative symlink escape", link: "lib/bad.so", target: "../../outside"},
		{name: "symlink pointing to root", link: "a/b", target: ".."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := makeArchive(t, []tar.Header{{
				Name:     tc.link,
				Typeflag: tar.TypeSymlink,
				Mode:     0o777,
				Linkname: tc.target,
			}}, nil)

			if err := extractTarZst(archive, t.TempDir()); err == nil {
				t.Fatalf("expected extractTarZst to reject %s (%s -> %s)", tc.name, tc.link, tc.target)
			}
		})
	}

	t.Run("chained symlink escape", func(t *testing.T) {
		parent := t.TempDir()
		dest := filepath.Join(parent, "dest")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		archive := makeArchive(t, []tar.Header{
			{Name: "a/b", Typeflag: tar.TypeSymlink, Mode: 0o777, Linkname: ".."},
			{Name: "a/b/c", Typeflag: tar.TypeSymlink, Mode: 0o777, Linkname: ".."},
			{Name: "a/b/c/evil", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4},
		}, [][]byte{nil, nil, []byte("evil")})

		if err := extractTarZst(archive, dest); err == nil {
			t.Fatal("expected extractTarZst to reject chained symlink escape")
		}
		if _, err := os.Stat(filepath.Join(parent, "evil")); !os.IsNotExist(err) {
			t.Fatal("chained symlink escape wrote outside destination directory")
		}
	})

	t.Run("regular file replaces prior symlink without overwriting target", func(t *testing.T) {
		dest := t.TempDir()
		archive := makeArchive(t, []tar.Header{
			{Name: "lib/real.so", Typeflag: tar.TypeReg, Mode: 0o644, Size: 8},
			{Name: "lib/link.so", Typeflag: tar.TypeSymlink, Mode: 0o777, Linkname: "real.so"},
			{Name: "lib/link.so", Typeflag: tar.TypeReg, Mode: 0o644, Size: 9},
		}, [][]byte{[]byte("original"), nil, []byte("overwrote")})

		if err := extractTarZst(archive, dest); err != nil {
			t.Fatalf("extractTarZst failed: %v", err)
		}
		realBytes, err := os.ReadFile(filepath.Join(dest, "lib", "real.so"))
		if err != nil {
			t.Fatal(err)
		}
		if string(realBytes) != "original" {
			t.Fatalf("symlink target was overwritten: got %q, want original", realBytes)
		}
		linkBytes, err := os.ReadFile(filepath.Join(dest, "lib", "link.so"))
		if err != nil {
			t.Fatal(err)
		}
		if string(linkBytes) != "overwrote" {
			t.Fatalf("replacement regular file = %q, want overwrote", linkBytes)
		}
	})
}
