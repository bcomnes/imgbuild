package qemuassets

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
)

// BinaryName returns the standard static QEMU binary name for targetArch.
func BinaryName(targetArch string) (string, error) {
	switch targetArch {
	case "arm64":
		return "qemu-aarch64-static", nil
	case "arm":
		return "qemu-arm-static", nil
	case "amd64":
		return "qemu-x86_64-static", nil
	default:
		return "", fmt.Errorf("unsupported QEMU target architecture %q", targetArch)
	}
}

// Materialize decompresses gzBytes for targetArch into a content-addressed executable
// under <cacheDir>/qemu/<hash>/qemu-<arch>-static (mode 0755).
func Materialize(targetArch, cacheDir string, gzBytes []byte) (string, error) {
	if len(gzBytes) == 0 {
		return "", fmt.Errorf("no embedded QEMU binary for %s", targetArch)
	}
	if cacheDir == "" {
		return "", errors.New("cacheDir must not be empty")
	}

	binName, err := BinaryName(targetArch)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(gzBytes)
	hashPrefix := hex.EncodeToString(sum[:8])
	dir := filepath.Join(cacheDir, "qemu", hashPrefix)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create qemu cache dir: %w", err)
	}

	dst := filepath.Join(dir, binName)
	if info, err := os.Stat(dst); err == nil && info.Size() > 0 {
		return dst, nil
	}

	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return "", fmt.Errorf("open gzip qemu asset %s: %w", binName, err)
	}
	defer gr.Close()

	tmp, err := os.CreateTemp(dir, ".qemu-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmp, gr); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("extract %s: %w", binName, err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return "", err
	}
	cleanup = false
	return dst, nil
}
