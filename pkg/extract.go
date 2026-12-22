package imgbuild

import (
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// ExtractImage extracts or copies a downloaded base image archive into destPath.
// Supported built-in formats are raw .img/.raw, .qcow2, .gz, .zip, .xz, and .zst/.zstd.
// When unarchiveCmd is provided, $ARCHIVE_PATH and $TMP_DIR are interpolated and executed.
func ExtractImage(ctx context.Context, archivePath, destPath string, unarchiveCmd []string, runner CommandRunner, log io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}

	if len(unarchiveCmd) > 0 {
		return extractWithCustomCmd(ctx, archivePath, destPath, unarchiveCmd, runner, log)
	}

	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".img") || strings.HasSuffix(lower, ".raw"):
		logf(log, "Copying raw image %s -> %s\n", archivePath, destPath)
		return fsutil.CopyFileAtomicContext(ctx, archivePath, destPath, 0o644)
	case strings.HasSuffix(lower, ".qcow2"):
		logf(log, "Converting QCOW2 image %s -> %s\n", archivePath, destPath)
		return ExtractQCOW2Context(ctx, archivePath, destPath)
	case strings.HasSuffix(lower, ".gz") && !strings.HasSuffix(lower, ".tar.gz"):
		logf(log, "Decompressing gzip image %s -> %s\n", archivePath, destPath)
		return extractGzip(ctx, archivePath, destPath)
	case strings.HasSuffix(lower, ".zip"):
		logf(log, "Extracting zip image %s -> %s\n", archivePath, destPath)
		return extractZip(ctx, archivePath, destPath)
	case strings.HasSuffix(lower, ".xz"):
		logf(log, "Decompressing xz image %s -> %s\n", archivePath, destPath)
		return extractXZ(ctx, archivePath, destPath)
	case strings.HasSuffix(lower, ".zst") || strings.HasSuffix(lower, ".zstd"):
		logf(log, "Decompressing zstd image %s -> %s\n", archivePath, destPath)
		return extractZstd(ctx, archivePath, destPath)
	default:
		return fmt.Errorf("unsupported archive extension for %q; specify source.unarchive_cmd", filepath.Base(archivePath))
	}
}

func extractWithCustomCmd(ctx context.Context, archivePath, destPath string, unarchiveCmd []string, runner CommandRunner, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(destPath), ".imgbuild-extract-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	copiedArchive := filepath.Join(tmpDir, filepath.Base(archivePath))
	if err := fsutil.CopyFile(archivePath, copiedArchive, 0o644); err != nil {
		return fmt.Errorf("copy archive to temp dir: %w", err)
	}

	cmd := interpolateCommand(unarchiveCmd, map[string]string{
		"$ARCHIVE_PATH": copiedArchive,
		"$TMP_DIR":      tmpDir,
	})
	logf(log, "Extracting with custom command: %v\n", cmd)
	if _, err := runner.Run(ctx, CmdSpec{Name: cmd[0], Args: cmd[1:], Dir: tmpDir}); err != nil {
		return fmt.Errorf("unarchive command failed: %w", err)
	}

	// Remove the copied archive if the command did not delete it in-place (e.g. xz -d deletes, tar keeps).
	_ = os.Remove(copiedArchive)

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return err
	}
	var files []os.DirEntry
	for _, e := range entries {
		if !e.IsDir() {
			files = append(files, e)
		}
	}
	if len(files) != 1 {
		return fmt.Errorf("expected exactly 1 extracted image file, found %d", len(files))
	}

	extracted := filepath.Join(tmpDir, files[0].Name())
	if err := os.Rename(extracted, destPath); err != nil {
		return fsutil.CopyFileAtomicContext(ctx, extracted, destPath, 0o644)
	}
	return nil
}

func extractGzip(ctx context.Context, archivePath, destPath string) error {
	in, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer in.Close()

	br := bufio.NewReader(fsutil.ContextReader(ctx, in))
	gz, err := gzip.NewReader(br)
	if err != nil {
		return fmt.Errorf("open gzip %s: %w", archivePath, err)
	}
	defer gz.Close()

	// Support valid concatenated multistream gzip files while ignoring trailing
	// non-gzip metadata bytes (such as OpenWrt firmware trailers), matching gzip(1).
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			gz.Multistream(false)
			if _, err := io.Copy(pw, fsutil.ContextReader(ctx, gz)); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			magic, err := br.Peek(2)
			if err != nil || len(magic) < 2 || magic[0] != 0x1f || magic[1] != 0x8b {
				if ctxErr := ctx.Err(); ctxErr != nil {
					_ = pw.CloseWithError(ctxErr)
					return
				}
				_ = pw.Close()
				return
			}
			if err := gz.Reset(br); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
	}()
	defer func() {
		_ = pr.Close()
		<-done
	}()

	return fsutil.WriteReaderAtomic(destPath, pr, 0o644)
}

func extractZip(ctx context.Context, archivePath, destPath string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("open zip %s: %w", archivePath, err)
	}
	defer zr.Close()

	var candidates []*zip.File
	var allFiles []*zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		allFiles = append(allFiles, f)
		lower := strings.ToLower(f.Name)
		if strings.HasSuffix(lower, ".img") || strings.HasSuffix(lower, ".raw") {
			candidates = append(candidates, f)
		}
	}

	var chosen *zip.File
	switch {
	case len(candidates) == 1:
		chosen = candidates[0]
	case len(candidates) > 1:
		return fmt.Errorf("zip %q contains %d image files; expected 1", archivePath, len(candidates))
	case len(allFiles) == 1:
		chosen = allFiles[0]
	default:
		return fmt.Errorf("zip %q does not contain a single image file (found %d files)", archivePath, len(allFiles))
	}

	rc, err := chosen.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	return fsutil.WriteReaderAtomic(destPath, fsutil.ContextReader(ctx, rc), 0o644)
}

func extractXZ(ctx context.Context, archivePath, destPath string) error {
	in, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer in.Close()

	xr, err := xz.NewReader(fsutil.ContextReader(ctx, in))
	if err != nil {
		return fmt.Errorf("open xz %s: %w", archivePath, err)
	}
	return fsutil.WriteReaderAtomic(destPath, fsutil.ContextReader(ctx, xr), 0o644)
}

func extractZstd(ctx context.Context, archivePath, destPath string) error {
	in, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer in.Close()

	zr, err := zstd.NewReader(fsutil.ContextReader(ctx, in))
	if err != nil {
		return fmt.Errorf("open zstd %s: %w", archivePath, err)
	}
	defer zr.Close()

	return fsutil.WriteReaderAtomic(destPath, fsutil.ContextReader(ctx, zr), 0o644)
}

func interpolateCommand(cmd []string, vars map[string]string) []string {
	out := make([]string, len(cmd))
	for i, elem := range cmd {
		for k, v := range vars {
			elem = strings.ReplaceAll(elem, k, v)
		}
		out[i] = elem
	}
	return out
}
