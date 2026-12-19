package vmassets

import (
	"bytes"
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
