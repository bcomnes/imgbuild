package imgbuild

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// PackageOutput applies optional post-unmount compression and checksum generation to rawImagePath.
func PackageOutput(ctx context.Context, runner CommandRunner, rawImagePath string, out OutputConfig, log io.Writer) (*BuildResult, error) {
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
		if err := compressGzip(rawImagePath, dst); err != nil {
			return nil, fmt.Errorf("compress gzip: %w", err)
		}
		res.OutputPath = dst
	case "xz":
		dst := rawImagePath + ".xz"
		logf(log, "Compressing %s -> %s\n", rawImagePath, dst)
		if err := compressStreamCmd(ctx, runner, "xz", []string{"-T0", "-c", rawImagePath}, dst); err != nil {
			return nil, fmt.Errorf("compress xz: %w", err)
		}
		res.OutputPath = dst
	case "tar.gz":
		dst := rawImagePath + ".tar.gz"
		logf(log, "Archiving sparse image %s -> %s\n", rawImagePath, dst)
		if _, err := runner.Run(ctx, CmdSpec{
			Name: "tar",
			Args: []string{"--sparse", "-czf", dst, "-C", filepath.Dir(rawImagePath), filepath.Base(rawImagePath)},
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
		digest, err := HashFile(res.OutputPath, out.Checksum)
		if err != nil {
			return nil, fmt.Errorf("compute %s checksum: %w", out.Checksum, err)
		}
		checksumPath := res.OutputPath + "." + out.Checksum
		line := fmt.Sprintf("%s  %s\n", digest, filepath.Base(res.OutputPath))
		if err := os.WriteFile(checksumPath, []byte(line), 0o644); err != nil {
			return nil, fmt.Errorf("write checksum file %s: %w", checksumPath, err)
		}
		res.Checksum = digest
		res.ChecksumPath = checksumPath
		logf(log, "Wrote %s checksum: %s\n", out.Checksum, checksumPath)
	}

	return res, nil
}

func compressGzip(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".imgbuild-gz-*")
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

	gw := gzip.NewWriter(tmp)
	gw.Name = filepath.Base(srcPath)
	if _, err := io.Copy(gw, in); err != nil {
		_ = gw.Close()
		_ = tmp.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = tmp.Close()
		return err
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

func compressStreamCmd(ctx context.Context, runner CommandRunner, name string, args []string, dstPath string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".imgbuild-cmp-*")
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

	_, err = runner.Run(ctx, CmdSpec{
		Name:   name,
		Args:   args,
		Stdout: tmp,
	})
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
