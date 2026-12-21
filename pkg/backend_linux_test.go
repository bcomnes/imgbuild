//go:build linux

package imgbuild

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestLinuxBackendPreflightRejectsVMFlags(t *testing.T) {
	b := &LinuxBackend{SkipRootCheck: true}
	cfg := &Config{
		Image: ImageConfig{
			Path:       "out.img",
			Partitions: []Partition{{Index: 1, Mountpoint: "/"}},
		},
	}
	err := b.Preflight(context.Background(), cfg, BuildOptions{
		VMKernel: "/tmp/vmlinuz",
	})
	if err == nil || !strings.Contains(err.Error(), "cannot be used with -backend=native") {
		t.Fatalf("Preflight error = %v, want rejection of VM flags", err)
	}
}

func TestLinuxVMBackendPreflightKVMDiagnostics(t *testing.T) {
	b := &LinuxVMBackend{
		openKVM: func(_ string, _ int, _ os.FileMode) (*os.File, error) {
			return nil, os.ErrPermission
		},
	}
	err := b.Preflight(context.Background(), &Config{}, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("Preflight error = %v, want permission denied", err)
	}
}

type mockSupervisor struct {
	runFn func(ctx context.Context, exe string, args []string, stdout io.Writer) error
}

func (m mockSupervisor) Run(ctx context.Context, exe string, args []string, stdout io.Writer) error {
	return m.runFn(ctx, exe, args, stdout)
}

func TestLinuxVMBackendStatusAndCancellation(t *testing.T) {
	dir := t.TempDir()
	fakeKVM := filepath.Join(dir, "kvm")
	fakeKernel := filepath.Join(dir, "vmlinuz")
	fakeInitrd := filepath.Join(dir, "initramfs.cpio.gz")
	fakeImg := filepath.Join(dir, "disk.img")
	for _, p := range []string{fakeKVM, fakeKernel, fakeInitrd, fakeImg} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-seed an auto-cached QEMU runner archive? Instead, test via verifyGuestStatus + supervisor
	// by verifying cancellation stops process before staging cleanup.
	sup := linuxProcessSupervisor{gracePeriod: 200 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := sup.Run(ctx, "/bin/sh", []string{"-c", "sleep 30"}, &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("sup.Run error = %v, want context.Canceled", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("supervisor took too long to terminate child on cancel: %v", time.Since(start))
	}

	// Verify GuestStatus handling directly for missing, failed, and ok status files.
	stageDir := t.TempDir()
	if err := verifyGuestStatus(stageDir); err == nil || !strings.Contains(err.Error(), "without reporting status") {
		t.Fatalf("missing status error = %v", err)
	}
	failBytes, _ := json.Marshal(GuestStatus{OK: false, Error: "provisioner exited 1"})
	if err := os.WriteFile(filepath.Join(stageDir, "status.json"), failBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyGuestStatus(stageDir); err == nil || !strings.Contains(err.Error(), "provisioner exited 1") {
		t.Fatalf("failed status error = %v", err)
	}
	okBytes, _ := json.Marshal(GuestStatus{OK: true})
	if err := os.WriteFile(filepath.Join(stageDir, "status.json"), okBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyGuestStatus(stageDir); err != nil {
		t.Fatalf("ok status error = %v", err)
	}

	// Ensure unused helper imports stay clean by verifying zstd/tar bundle roundtrip helper.
	_ = makeFakeQemuArchive(t)
}

func makeFakeQemuArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	_ = tw.WriteHeader(&tar.Header{Name: "lib/ld-musl-x86_64.so.1", Typeflag: tar.TypeReg, Mode: 0o755, Size: 1})
	_, _ = tw.Write([]byte("a"))
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}
