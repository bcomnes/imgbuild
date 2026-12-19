package imgbuild

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/lima-vm/go-qcow2reader"
	"github.com/lima-vm/go-qcow2reader/convert"
	"github.com/lima-vm/go-qcow2reader/image/qcow2"
)

// ExtractQCOW2 converts a QCOW2 disk image at srcPath into a sparse raw disk image at dstPath
// using github.com/lima-vm/go-qcow2reader.
func ExtractQCOW2(srcPath, dstPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open qcow2 %s: %w", srcPath, err)
	}
	defer f.Close()

	img, err := qcow2reader.OpenWithType(f, qcow2.Type)
	if err != nil {
		return fmt.Errorf("parse qcow2 %s: %w", srcPath, err)
	}
	defer img.Close()

	if err := img.Readable(); err != nil {
		return fmt.Errorf("qcow2 %s not readable: %w", srcPath, err)
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".imgbuild-qcow2-*")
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

	if sz := img.Size(); sz > 0 {
		if err := tmp.Truncate(sz); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("truncate raw image to %d bytes: %w", sz, err)
		}
	}

	if err := convert.Convert(tmp, img, convert.Options{}); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("convert qcow2 %s: %w", srcPath, err)
	}

	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
