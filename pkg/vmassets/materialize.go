package vmassets

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Bundle points to the materialized kernel and initramfs files on disk.
type Bundle struct {
	// KernelPath is the filesystem path to the extracted Linux vmlinuz image.
	KernelPath string
	// InitramfsPath is the filesystem path to the extracted initramfs.cpio.gz archive.
	InitramfsPath string
}

// Materialize writes kernelBytes and initramfsBytes into a content-addressed directory
// under <cacheDir>/vm/<hash>/ so Apple Virtualization.framework can boot them offline.
// Subsequent calls with identical bytes reuse the existing files without rewriting.
func Materialize(cacheDir string, kernelBytes, initramfsBytes []byte) (*Bundle, error) {
	if len(kernelBytes) == 0 || len(initramfsBytes) == 0 {
		return nil, errors.New("embedded VM assets are empty; build with 'make assets && make build' or pass -vm-kernel and -vm-initramfs")
	}
	if cacheDir == "" {
		return nil, errors.New("cacheDir must not be empty")
	}

	h := sha256.New()
	_, _ = h.Write(kernelBytes)
	_, _ = h.Write(initramfsBytes)
	hashPrefix := hex.EncodeToString(h.Sum(nil))[:16]

	dir := filepath.Join(cacheDir, "vm", hashPrefix)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create vm cache dir: %w", err)
	}

	kernelPath := filepath.Join(dir, "vmlinuz")
	initramfsPath := filepath.Join(dir, "initramfs.cpio.gz")

	if err := ensureFile(kernelPath, kernelBytes, 0o644); err != nil {
		return nil, fmt.Errorf("materialize vmlinuz: %w", err)
	}
	if err := ensureFile(initramfsPath, initramfsBytes, 0o644); err != nil {
		return nil, fmt.Errorf("materialize initramfs: %w", err)
	}

	return &Bundle{
		KernelPath:    kernelPath,
		InitramfsPath: initramfsPath,
	}, nil
}

func ensureFile(dst string, data []byte, mode os.FileMode) error {
	if info, err := os.Stat(dst); err == nil && info.Size() == int64(len(data)) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".asset-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}
