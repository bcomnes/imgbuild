package imgbuild

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// PackageOutput applies optional post-unmount compression and checksum generation to rawImagePath.
func PackageOutput(ctx context.Context, runner CommandRunner, rawImagePath string, out OutputConfig, log io.Writer) (*BuildResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if runner == nil {
		runner = OSCommandRunner{}
	}

	res := &BuildResult{
		ImagePath:  rawImagePath,
		OutputPath: rawImagePath,
	}

	switch out.Compress {
	case "":
		// Keep raw image as final output.
	case "gz":
		dst := rawImagePath + ".gz"
		logf(log, "Compressing %s -> %s\n", rawImagePath, dst)
		if err := compressGzip(ctx, rawImagePath, dst); err != nil {
			return nil, fmt.Errorf("compress gzip: %w", err)
		}
		res.OutputPath = dst
	case "xz":
		dst := rawImagePath + ".xz"
		logf(log, "Compressing %s -> %s\n", rawImagePath, dst)
		if err := compressXZ(ctx, rawImagePath, dst); err != nil {
			return nil, fmt.Errorf("compress xz: %w", err)
		}
		res.OutputPath = dst
	case "zst":
		dst := rawImagePath + ".zst"
		logf(log, "Compressing %s -> %s\n", rawImagePath, dst)
		if err := compressZstd(ctx, rawImagePath, dst); err != nil {
			return nil, fmt.Errorf("compress zstd: %w", err)
		}
		res.OutputPath = dst
	case "tar.gz":
		dst := rawImagePath + ".tar.gz"
		logf(log, "Archiving sparse image %s -> %s\n", rawImagePath, dst)
		if err := fsutil.WriteAtomicFunc(dst, 0o644, func(f *os.File) error {
			_, err := runner.Run(ctx, CmdSpec{
				Name:   "tar",
				Args:   []string{"--sparse", "-czf", "-", "-C", filepath.Dir(rawImagePath), filepath.Base(rawImagePath)},
				Stdout: f,
			})
			return err
		}); err != nil {
			return nil, fmt.Errorf("compress tar.gz: %w", err)
		}
		res.OutputPath = dst
	default:
		return nil, fmt.Errorf("unsupported output.compress %q", out.Compress)
	}

	if out.Compress != "" && !out.KeepRaw {
		if err := os.Remove(rawImagePath); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove intermediate raw image %s: %w", rawImagePath, err)
		}
		res.ImagePath = ""
	}

	if out.Checksum != "" {
		digest, err := HashFileContext(ctx, res.OutputPath, out.Checksum)
		if err != nil {
			return nil, fmt.Errorf("compute %s checksum: %w", out.Checksum, err)
		}
		checksumPath := res.OutputPath + "." + out.Checksum
		line := fmt.Sprintf("%s  %s\n", digest, filepath.Base(res.OutputPath))
		if err := fsutil.WriteFileAtomic(checksumPath, []byte(line), 0o644); err != nil {
			return nil, fmt.Errorf("write checksum file %s: %w", checksumPath, err)
		}
		res.Checksum = digest
		res.ChecksumPath = checksumPath
		logf(log, "Wrote %s checksum: %s\n", out.Checksum, checksumPath)
	}

	return res, nil
}

func compressGzip(ctx context.Context, srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	return fsutil.WriteAtomicFunc(dstPath, 0o644, func(f *os.File) error {
		gw := gzip.NewWriter(f)
		gw.Name = filepath.Base(srcPath)
		if _, err := io.Copy(gw, fsutil.ContextReader(ctx, in)); err != nil {
			_ = gw.Close()
			return err
		}
		return gw.Close()
	})
}

func compressXZ(ctx context.Context, srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	return fsutil.WriteAtomicFunc(dstPath, 0o644, func(f *os.File) error {
		xw, err := xz.NewWriter(f)
		if err != nil {
			return err
		}
		if _, err := io.Copy(xw, fsutil.ContextReader(ctx, in)); err != nil {
			_ = xw.Close()
			return err
		}
		return xw.Close()
	})
}

func compressZstd(ctx context.Context, srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	return fsutil.WriteAtomicFunc(dstPath, 0o644, func(f *os.File) error {
		zw, err := zstd.NewWriter(f)
		if err != nil {
			return err
		}
		if _, err := io.Copy(zw, fsutil.ContextReader(ctx, in)); err != nil {
			_ = zw.Close()
			return err
		}
		return zw.Close()
	})
}
