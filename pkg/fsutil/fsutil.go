// Package fsutil provides atomic file writes, file/directory copying,
// and archive path normalization helpers shared across imgbuild packages.
package fsutil

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

// Read implements io.Reader, checking ctx.Err() before delegating to the underlying reader.
func (cr *contextReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

// ContextReader wraps r so every Read checks ctx.Err() before reading,
// allowing long-running io.Copy operations to abort promptly on cancellation.
func ContextReader(ctx context.Context, r io.Reader) io.Reader {
	if ctx == nil || ctx.Done() == nil {
		return r
	}
	return &contextReader{ctx: ctx, r: r}
}

// WriteFileAtomic atomically writes data to dst with permissions mode,
// creating parent directories as needed.
func WriteFileAtomic(dst string, data []byte, mode os.FileMode) error {
	return WriteReaderAtomic(dst, bytes.NewReader(data), mode)
}

// WriteReaderAtomic atomically streams r to dst via a temporary file in dst's
// directory and renames it into place with permissions mode.
func WriteReaderAtomic(dst string, r io.Reader, mode os.FileMode) error {
	return WriteAtomicFunc(dst, mode, func(f *os.File) error {
		_, err := io.Copy(f, r)
		return err
	})
}

// WriteAtomicFunc creates a temporary file in dst's directory, passes it to fn,
// sets permissions mode, closes it, and atomically renames it to dst.
// If fn or any file operation fails, the temporary file is removed and dst is untouched.
func WriteAtomicFunc(dst string, mode os.FileMode, fn func(f *os.File) error) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".imgbuild-tmp-*")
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

	if err := fn(tmp); err != nil {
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

// CopyFile copies a single file from src to dst with permissions mode.
func CopyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// CopyFileAtomic atomically copies src to dst with permissions mode.
func CopyFileAtomic(src, dst string, mode os.FileMode) error {
	return CopyFileAtomicContext(context.Background(), src, dst, mode)
}

// CopyFileAtomicContext atomically copies src to dst with permissions mode,
// aborting promptly if ctx is cancelled.
func CopyFileAtomicContext(ctx context.Context, src, dst string, mode os.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return WriteReaderAtomic(dst, ContextReader(ctx, in), mode)
}

// CopyPathRecursive copies a regular file or directory tree from src to dst,
// preserving file permission bits.
func CopyPathRecursive(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return CopyFile(src, dst, info.Mode().Perm())
	}

	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return CopyFile(p, target, fi.Mode().Perm())
	})
}

// FileNonEmpty reports whether path exists as a non-directory file with size > 0.
func FileNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// CleanArchivePath normalizes a tar or CPIO entry path by trimming surrounding
// whitespace, leading "./" or "/", and any trailing "/".
func CleanArchivePath(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "./")
	name = strings.TrimPrefix(name, "/")
	name = strings.TrimSuffix(name, "/")
	return name
}
