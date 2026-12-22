package fsutil

import (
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
