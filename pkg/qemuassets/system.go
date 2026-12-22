package qemuassets

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/arch"
	"github.com/klauspost/compress/zstd"
)

// SystemBundle points to an extracted Alpine musl QEMU system runner tree on disk.
type SystemBundle struct {
	// RootDir is the root directory containing lib/, usr/lib/, usr/bin/, and usr/share/.
	RootDir string
	// LoaderPath is the path to the bundled musl dynamic loader (ld-musl-<arch>.so.1).
	LoaderPath string
	// LibraryPath is the colon-separated library search path passed to --library-path.
	LibraryPath string
	// QemuPath is the path to the bundled qemu-system-<arch> binary.
	QemuPath string
	// DataDirs holds existing BIOS/firmware data directories passed to QEMU via -L.
	DataDirs []string
}

// MaterializeSystem unpacks a zstd-compressed tar archive created by
// assetbuilder.BuildQemuSystemBundle into a content-addressed directory under
// <cacheDir>/qemu-system/<goArch>-<hash>/.
func MaterializeSystem(cacheDir, goArch string, tarZstBytes []byte) (*SystemBundle, error) {
	if len(tarZstBytes) == 0 {
		return nil, fmt.Errorf("embedded QEMU system bundle is empty for %s", goArch)
	}
	if cacheDir == "" {
		return nil, errors.New("cacheDir must not be empty")
	}

	alpineArch, err := arch.GoToAlpine(goArch)
	if err != nil {
		return nil, err
	}
	qemuBin, err := arch.QemuSystemBinary(goArch)
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(tarZstBytes)
	hashPrefix := hex.EncodeToString(sum[:8])
	baseDir := filepath.Join(cacheDir, "qemu-system")
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return nil, fmt.Errorf("create qemu-system cache dir: %w", err)
	}

	targetDir := filepath.Join(baseDir, goArch+"-"+hashPrefix)
	readyMarker := filepath.Join(targetDir, ".ready")
	if _, err := os.Stat(readyMarker); err == nil {
		return resolveSystemBundle(targetDir, alpineArch, qemuBin)
	}

	tmpDir, err := os.MkdirTemp(baseDir, ".unpack-*")
	if err != nil {
		return nil, fmt.Errorf("create temp qemu-system unpack dir: %w", err)
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if err := extractTarZst(tarZstBytes, tmpDir); err != nil {
		return nil, fmt.Errorf("extract qemu-system bundle: %w", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, ".ready"), []byte("ok\n"), 0o644); err != nil {
		return nil, fmt.Errorf("write ready marker: %w", err)
	}

	if err := os.Rename(tmpDir, targetDir); err != nil {
		// Another concurrent process may have finished unpacking the exact same hash.
		if _, statErr := os.Stat(readyMarker); statErr != nil {
			return nil, fmt.Errorf("commit qemu-system bundle %s: %w", targetDir, err)
		}
	} else {
		cleanupTmp = false
	}

	return resolveSystemBundle(targetDir, alpineArch, qemuBin)
}

func resolveSystemBundle(rootDir, alpineArch, qemuBin string) (*SystemBundle, error) {
	loaderPath := filepath.Join(rootDir, "lib", fmt.Sprintf("ld-musl-%s.so.1", alpineArch))
	if _, err := os.Stat(loaderPath); err != nil {
		return nil, fmt.Errorf("bundled musl loader missing at %s: %w", loaderPath, err)
	}
	qemuPath := filepath.Join(rootDir, "usr", "bin", qemuBin)
	if _, err := os.Stat(qemuPath); err != nil {
		return nil, fmt.Errorf("bundled QEMU binary missing at %s: %w", qemuPath, err)
	}

	var libDirs []string
	for _, rel := range []string{"lib", filepath.Join("usr", "lib"), filepath.Join("usr", "lib", "qemu")} {
		p := filepath.Join(rootDir, rel)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			libDirs = append(libDirs, p)
		}
	}

	var dataDirs []string
	for _, rel := range []string{filepath.Join("usr", "share", "qemu"), filepath.Join("usr", "share", "seabios")} {
		p := filepath.Join(rootDir, rel)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			dataDirs = append(dataDirs, p)
		}
	}

	return &SystemBundle{
		RootDir:     rootDir,
		LoaderPath:  loaderPath,
		LibraryPath: strings.Join(libDirs, ":"),
		QemuPath:    qemuPath,
		DataDirs:    dataDirs,
	}, nil
}

func extractTarZst(tarZstBytes []byte, destDir string) error {
	zr, err := zstd.NewReader(bytes.NewReader(tarZstBytes))
	if err != nil {
		return err
	}
	defer zr.Close()

	root, err := os.OpenRoot(destDir)
	if err != nil {
		return err
	}
	defer root.Close()

	ensureParent := func(rel string) error {
		dir := filepath.Dir(rel)
		if dir == "." || dir == "" {
			return nil
		}
		return root.MkdirAll(dir, 0o755)
	}

	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}

		rel := filepath.Clean(filepath.FromSlash(hdr.Name))
		if rel == "." || rel == "" {
			continue
		}
		if filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
			return fmt.Errorf("invalid archive entry path %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := ensureParent(rel); err != nil {
				return err
			}
			_ = root.Remove(rel)
			mode := os.FileMode(hdr.Mode & 0o777)
			if mode == 0 {
				mode = 0o644
			}
			f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(hdr.Linkname) || strings.HasPrefix(hdr.Linkname, "/") {
				return fmt.Errorf("archive symlink %q has absolute target %q", hdr.Name, hdr.Linkname)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(rel), filepath.FromSlash(hdr.Linkname)))
			if resolved == "." || resolved == ".." || strings.HasPrefix(resolved, ".."+string(filepath.Separator)) || filepath.IsAbs(resolved) {
				return fmt.Errorf("archive symlink %q target %q escapes destination", hdr.Name, hdr.Linkname)
			}
			if err := ensureParent(rel); err != nil {
				return err
			}
			_ = root.Remove(rel)
			if err := root.Symlink(hdr.Linkname, rel); err != nil {
				return err
			}
		}
	}
	return nil
}
