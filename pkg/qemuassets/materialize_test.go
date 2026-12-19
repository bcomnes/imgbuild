package qemuassets

import (
	"bytes"
	"compress/gzip"
	"os"
	"testing"
)

func TestMaterialize(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	payload := []byte("fake-qemu-elf-binary")
	_, _ = gw.Write(payload)
	_ = gw.Close()

	cacheDir := t.TempDir()
	p1, err := Materialize("arm64", cacheDir, buf.Bytes())
	if err != nil {
		t.Fatalf("Materialize failed: %v", err)
	}
	got, err := os.ReadFile(p1)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("got %q, err=%v", got, err)
	}
	info, err := os.Stat(p1)
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable permissions, got %o", info.Mode().Perm())
	}

	p2, err := Materialize("arm64", cacheDir, buf.Bytes())
	if err != nil || p1 != p2 {
		t.Fatalf("expected cache reuse: %q vs %q (err=%v)", p1, p2, err)
	}
}
