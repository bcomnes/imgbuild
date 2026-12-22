package vmassets

import (
	"bytes"
	"compress/gzip"
	"os"
	"testing"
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
