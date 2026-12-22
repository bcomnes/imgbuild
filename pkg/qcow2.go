package imgbuild

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
	"github.com/klauspost/compress/zstd"
	"github.com/lima-vm/go-qcow2reader"
	"github.com/lima-vm/go-qcow2reader/convert"
	"github.com/lima-vm/go-qcow2reader/image/qcow2"
)

func init() {
	// Register pure-Go zstd cluster decompression for QCOW2 v3 images compressed with zstd.
	qcow2.SetDecompressor(qcow2.CompressionTypeZstd, func(r io.Reader) (io.ReadCloser, error) {
		dec, err := zstd.NewReader(r)
		if err != nil {
			return nil, err
		}
		return dec.IOReadCloser(), nil
	})
}

// ExtractQCOW2 converts a QCOW2 disk image at srcPath into a sparse raw disk image at dstPath
// using github.com/lima-vm/go-qcow2reader.
func ExtractQCOW2(srcPath, dstPath string) error {
	return ExtractQCOW2Context(context.Background(), srcPath, dstPath)
}

// ExtractQCOW2Context converts a QCOW2 disk image at srcPath into a sparse raw disk image at dstPath,
// aborting promptly if ctx is cancelled.
func ExtractQCOW2Context(ctx context.Context, srcPath, dstPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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

	return fsutil.WriteAtomicFunc(dstPath, 0o644, func(tmp *os.File) error {
		if sz := img.Size(); sz > 0 {
			if err := tmp.Truncate(sz); err != nil {
				return fmt.Errorf("truncate raw image to %d bytes: %w", sz, err)
			}
		}
		dst := io.WriterAt(tmp)
		if ctx != nil && ctx.Done() != nil {
			dst = ctxWriterAt{ctx: ctx, w: tmp}
		}
		if err := convert.Convert(dst, img, convert.Options{}); err != nil {
			return fmt.Errorf("convert qcow2 %s: %w", srcPath, err)
		}
		return nil
	})
}

type ctxWriterAt struct {
	ctx context.Context
	w   io.WriterAt
}

// WriteAt implements io.WriterAt, checking ctx.Err() before writing to the underlying file.
func (c ctxWriterAt) WriteAt(p []byte, off int64) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.WriteAt(p, off)
}
