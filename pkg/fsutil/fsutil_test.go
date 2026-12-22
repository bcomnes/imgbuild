package fsutil

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileAtomicAndFileNonEmpty(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "nested", "data.txt")
	if FileNonEmpty(dst) {
		t.Fatal("expected missing file not to be non-empty")
	}
	if err := WriteFileAtomic(dst, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}
	if !FileNonEmpty(dst) {
		t.Fatal("expected written file to be non-empty")
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hello" {
		t.Fatalf("read = (%q, %v), want hello", got, err)
	}

	// Failing WriteAtomicFunc must leave dst unchanged and clean up temp files.
	wantErr := errors.New("write aborted")
	if err := WriteAtomicFunc(dst, 0o644, func(f *os.File) error {
		_, _ = f.WriteString("partial")
		return wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatalf("WriteAtomicFunc error = %v, want %v", err, wantErr)
	}
	got, err = os.ReadFile(dst)
	if err != nil || string(got) != "hello" {
		t.Fatalf("dst modified after failed WriteAtomicFunc: (%q, %v)", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected temp file cleanup, dir entries = %v (err=%v)", entries, err)
	}
}

func TestCleanArchivePath(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"./usr/bin/qemu/", "usr/bin/qemu"},
		{"/lib/ld-musl.so.1", "lib/ld-musl.so.1"},
		{"  .PKGINFO  ", ".PKGINFO"},
		{"./", ""},
	} {
		if got := CleanArchivePath(tc.in); got != tc.want {
			t.Errorf("CleanArchivePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestContextReaderStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := ContextReader(ctx, bytes.NewReader([]byte("payload")))
	if _, err := io.ReadAll(r); !errors.Is(err, context.Canceled) {
		t.Fatalf("ContextReader error = %v, want context.Canceled", err)
	}
}
