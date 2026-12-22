//go:build linux

package imgbuild

import (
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

	"github.com/bcomnes/imgbuild/pkg/qemuassets"
)

func TestLinuxBackendPreflightRejectsVMFlags(t *testing.T) {
	b := &LinuxBackend{skipRootCheck: true}
	cfg := &Config{
		Image: ImageConfig{
			Path:       "out.img",
			Partitions: []Partition{{Index: 1, Mountpoint: "/"}},
		},
	}
	err := b.Preflight(context.Background(), cfg, BuildOptions{
		VMKernel: "/tmp/vmlinuz",
	})
	if err == nil || !strings.Contains(err.Error(), "cannot be used with the native Linux backend") {
		t.Fatalf("Preflight error = %v, want rejection of VM overrides", err)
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

func TestLinuxProcessSupervisorGracefulCancel(t *testing.T) {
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
}

func TestLinuxProcessSupervisorEscalatesToSIGKILL(t *testing.T) {
	sup := linuxProcessSupervisor{gracePeriod: 150 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := sup.Run(ctx, "/bin/sh", []string{"-c", "trap '' TERM; sleep 30 & wait"}, &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("sup.Run error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("unexpected SIGKILL escalation duration: %v", elapsed)
	}
}

func TestLinuxVMBackendCustomizeStatusAndCleanup(t *testing.T) {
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

	fakeRunner := &qemuassets.SystemBundle{
		RootDir:     "/fake/qemu",
		LoaderPath:  "/fake/qemu/lib/ld-musl.so.1",
		LibraryPath: "/fake/qemu/lib",
		QemuPath:    "/fake/qemu/usr/bin/qemu-system",
	}

	cfg := &Config{
		BaseDir: dir,
		Image: ImageConfig{
			Path:       "disk.img",
			Partitions: []Partition{{Index: 1, Mountpoint: "/"}},
		},
	}

	extractStageDir := func(args []string) string {
		for _, a := range args {
			if rest, ok := strings.CutPrefix(a, "local,id=fs_host,path="); ok {
				pathPart, _, _ := strings.Cut(rest, ",security_model=")
				return strings.ReplaceAll(pathPart, ",,", ",")
			}
		}
		return ""
	}

	for _, tc := range []struct {
		name      string
		status    *GuestStatus
		runErr    error
		wantError string
	}{
		{
			name:   "succeeds when status.json reports ok",
			status: &GuestStatus{OK: true},
		},
		{
			name:      "fails when hypervisor exits cleanly without status.json",
			wantError: "without reporting status",
		},
		{
			name:      "fails when status.json reports guest error",
			status:    &GuestStatus{OK: false, Error: "provisioner exited 1"},
			wantError: "guest customization failed: provisioner exited 1",
		},
		{
			name:      "propagates cancellation and cleans staging dir after supervisor exits",
			runErr:    context.Canceled,
			wantError: context.Canceled.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var capturedStageDir string
			b := &LinuxVMBackend{
				VMConfig: VMConfig{
					KernelPath:    fakeKernel,
					InitramfsPath: fakeInitrd,
				},
				kvmPath:        fakeKVM,
				runnerOverride: fakeRunner,
				supervisor: mockSupervisor{
					runFn: func(_ context.Context, _ string, args []string, _ io.Writer) error {
						capturedStageDir = extractStageDir(args)
						if capturedStageDir == "" {
							t.Fatal("missing fs_host stage dir in QEMU args")
						}
						if _, err := os.Stat(filepath.Join(capturedStageDir, "job.json")); err != nil {
							t.Fatalf("expected job.json in stageDir during VM run: %v", err)
						}
						if tc.status != nil {
							raw, _ := json.Marshal(tc.status)
							if err := os.WriteFile(filepath.Join(capturedStageDir, "status.json"), raw, 0o644); err != nil {
								t.Fatal(err)
							}
						}
						return tc.runErr
					},
				},
			}

			err := b.Customize(context.Background(), cfg, CustomizeInput{ImagePath: fakeImg}, BuildOptions{
				CacheDir: t.TempDir(),
				Stdout:   &bytes.Buffer{},
				Stderr:   &bytes.Buffer{},
			})
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("Customize unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("Customize error = %v, want substring %q", err, tc.wantError)
			}

			if capturedStageDir == "" {
				t.Fatal("supervisor was not invoked")
			}
			if _, statErr := os.Stat(capturedStageDir); !os.IsNotExist(statErr) {
				t.Fatalf("expected stageDir %s to be removed after Customize returns", capturedStageDir)
			}
		})
	}
}
