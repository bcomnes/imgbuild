package vmassets

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// Bundle points to the materialized kernel and initramfs files on disk.
type Bundle struct {
	// KernelPath is the filesystem path to the extracted Linux vmlinuz image.
	KernelPath string
	// InitramfsPath is the filesystem path to the extracted initramfs.cpio.gz archive.
	InitramfsPath string
}

// Materialize writes kernelBytes and initramfsBytes into a content-addressed directory
// under <cacheDir>/vm/<hash>/ so the VM hypervisor can boot them offline.
// On arm64, if kernelBytes is gzip-compressed, it is decompressed to a raw ARM64 Linux Image on disk.
// Subsequent calls with identical bytes reuse the existing files without rewriting.
func Materialize(cacheDir string, kernelBytes, initramfsBytes []byte) (*Bundle, error) {
	return materializeForArch(cacheDir, runtime.GOARCH, kernelBytes, initramfsBytes)
}

func materializeForArch(cacheDir, goArch string, kernelBytes, initramfsBytes []byte) (*Bundle, error) {
	if len(kernelBytes) == 0 || len(initramfsBytes) == 0 {
		return nil, errors.New("embedded VM assets are empty; build with embedassets or provide explicit VM kernel and initramfs paths")
	}
	if cacheDir == "" {
		return nil, errors.New("cacheDir must not be empty")
	}

	h := sha256.New()
	_, _ = h.Write([]byte(goArch))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(kernelBytes)
	_, _ = h.Write(initramfsBytes)
	hashPrefix := hex.EncodeToString(h.Sum(nil))[:16]

	dir := filepath.Join(cacheDir, "vm", hashPrefix)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create vm cache dir: %w", err)
	}

	kernelPath := filepath.Join(dir, "vmlinuz")
	initramfsPath := filepath.Join(dir, "initramfs.cpio.gz")

	diskKernel := kernelBytes
	if goArch == "arm64" && len(kernelBytes) >= 2 && kernelBytes[0] == 0x1f && kernelBytes[1] == 0x8b {
		if info, err := os.Stat(kernelPath); err != nil || info.Size() == 0 {
			gr, err := gzip.NewReader(bytes.NewReader(kernelBytes))
			if err != nil {
				return nil, fmt.Errorf("open compressed arm64 vmlinuz: %w", err)
			}
			unpacked, readErr := io.ReadAll(gr)
			_ = gr.Close()
			if readErr != nil {
				return nil, fmt.Errorf("decompress arm64 vmlinuz: %w", readErr)
			}
			diskKernel = unpacked
		} else {
			diskKernel = nil
		}
	}

	if diskKernel != nil {
		if err := ensureFile(kernelPath, diskKernel, 0o644); err != nil {
			return nil, fmt.Errorf("materialize vmlinuz: %w", err)
		}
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
	return fsutil.WriteFileAtomic(dst, data, mode)
}
