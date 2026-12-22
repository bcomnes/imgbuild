package vmbundle

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateOverridePaths(t *testing.T) {
	dir := t.TempDir()
	k := filepath.Join(dir, "vmlinuz")
	i := filepath.Join(dir, "initramfs.cpio.gz")
	if err := os.WriteFile(k, []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(i, []byte("i"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ValidateOverridePaths("", ""); err != nil {
		t.Fatalf("empty paths should be valid: %v", err)
	}
	if err := ValidateOverridePaths(k, ""); err == nil {
		t.Fatal("expected error when only kernel is specified")
	}
	if err := ValidateOverridePaths("", i); err == nil {
		t.Fatal("expected error when only initramfs is specified")
	}
	if err := ValidateOverridePaths(filepath.Join(dir, "missing"), i); err == nil {
		t.Fatal("expected error when kernel file is missing")
	}
	if err := ValidateOverridePaths(dir, i); err == nil {
		t.Fatal("expected error when kernel path is a directory")
	}
	if err := ValidateOverridePaths(k, i); err != nil {
		t.Fatalf("valid paths failed: %v", err)
	}
}
