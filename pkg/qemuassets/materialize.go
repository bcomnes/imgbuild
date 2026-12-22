package qemuassets

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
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
	dst := filepath.Join(cacheDir, "qemu", hashPrefix, binName)
	if fsutil.FileNonEmpty(dst) {
		return dst, nil
	}

	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return "", fmt.Errorf("open gzip qemu asset %s: %w", binName, err)
	}
	defer gr.Close()

	if err := fsutil.WriteReaderAtomic(dst, gr, 0o755); err != nil {
		return "", fmt.Errorf("extract %s: %w", binName, err)
	}
	return dst, nil
}
