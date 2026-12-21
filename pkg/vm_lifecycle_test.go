package imgbuild

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/bcomnes/imgbuild/pkg/vmassets"
	"github.com/bcomnes/imgbuild/vm"
)

func TestBuildRunsPreflightBeforeFetchSource(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{
		BaseDir: dir,
		Source: SourceConfig{
			URLs:         []string{"does-not-exist.img"},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Path:       "custom.img",
			Partitions: []Partition{{Index: 1, Mountpoint: "/"}},
		},
	}

	wantErr := errors.New("preflight blocked")
	fb := &fakeBackend{preflightErr: wantErr}
	_, err := Build(context.Background(), cfg, BuildOptions{
		CacheDir: t.TempDir(),
		Backend:  fb,
		Stdout:   &bytes.Buffer{},
		Stderr:   &bytes.Buffer{},
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Build error = %v, want %v", err, wantErr)
	}
	if !fb.preflightCalled {
		t.Fatal("expected Preflight to be called")
	}
	if fb.called {
		t.Fatal("Customize must not be called when Preflight fails")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "custom.img")); !os.IsNotExist(statErr) {
		t.Fatalf("expected custom.img not to be created on preflight failure")
	}
}

func TestResolveBackend(t *testing.T) {
	if _, err := ResolveBackend("docker"); err == nil {
		t.Fatal("expected error for unsupported backend name")
	}

	b, err := ResolveBackend("")
	if err != nil {
		t.Fatalf("ResolveBackend(\"\") unexpected error: %v", err)
	}
	if b == nil {
		t.Fatal("ResolveBackend(\"\") returned nil backend")
	}

	vmBackend, err := ResolveBackend("vm")
	if err != nil {
		t.Fatalf("ResolveBackend(\"vm\") unexpected error on %s: %v", runtime.GOOS, err)
	}
	if vmBackend == nil {
		t.Fatal("ResolveBackend(\"vm\") returned nil")
	}

	nativeBackend, nativeErr := ResolveBackend("native")
	switch runtime.GOOS {
	case "linux":
		if nativeErr != nil || nativeBackend == nil {
			t.Fatalf("ResolveBackend(\"native\") on linux = (%v, %v), want non-nil backend", nativeBackend, nativeErr)
		}
	case "darwin":
		if nativeErr == nil || !strings.Contains(nativeErr.Error(), "only supported on Linux") {
			t.Fatalf("ResolveBackend(\"native\") on darwin error = %v, want Linux-only diagnostic", nativeErr)
		}
	}
}

func TestValidateVMOverridePaths(t *testing.T) {
	dir := t.TempDir()
	k := filepath.Join(dir, "vmlinuz")
	i := filepath.Join(dir, "initramfs.cpio.gz")
	if err := os.WriteFile(k, []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(i, []byte("i"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := validateVMOverridePaths("", ""); err != nil {
		t.Fatalf("empty paths should be valid: %v", err)
	}
	if err := validateVMOverridePaths(k, ""); err == nil {
		t.Fatal("expected error when only kernel is specified")
	}
	if err := validateVMOverridePaths("", i); err == nil {
		t.Fatal("expected error when only initramfs is specified")
	}
	if err := validateVMOverridePaths(filepath.Join(dir, "missing"), i); err == nil {
		t.Fatal("expected error when kernel file is missing")
	}
	if err := validateVMOverridePaths(dir, i); err == nil {
		t.Fatal("expected error when kernel path is a directory")
	}
	if err := validateVMOverridePaths(k, i); err != nil {
		t.Fatalf("valid paths failed: %v", err)
	}
}

func TestStageIsolatedSourceArchiveHardlinkAndSymlink(t *testing.T) {
	cacheDir := t.TempDir()
	stageDir := t.TempDir()

	realArchive := filepath.Join(cacheDir, "real-rootfs.tar.gz")
	siblingSecret := filepath.Join(cacheDir, "other-cached-image.img")
	symlinkArchive := filepath.Join(cacheDir, "selected.tar.gz")

	if err := os.WriteFile(realArchive, []byte("rootfs-tar-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingSecret, []byte("should-not-be-exposed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realArchive, symlinkArchive); err != nil {
		t.Fatal(err)
	}

	srcDir, srcName, cleanup, err := stageIsolatedSourceArchive(symlinkArchive, stageDir)
	if err != nil {
		t.Fatalf("stageIsolatedSourceArchive failed: %v", err)
	}
	if cleanup == nil {
		t.Fatal("expected cleanup callback for hardlinked isolated source dir")
	}
	if srcName != "selected.tar.gz" {
		t.Fatalf("sourceName = %q, want selected.tar.gz", srcName)
	}
	if srcDir == cacheDir {
		t.Fatal("sourceDir must not be the shared cacheDir itself")
	}
	if srcDir != filepath.Join(stageDir, "source") {
		t.Fatalf("expected same-filesystem hardlink inside stageDir/source, got %q", srcDir)
	}

	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "selected.tar.gz" {
		t.Fatalf("isolated dir entries = %v, want only [selected.tar.gz]", entries)
	}

	stagedPath := filepath.Join(srcDir, srcName)
	linfo, err := os.Lstat(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		t.Fatal("staged archive must not be a symlink (would break inside VM share)")
	}
	origInfo, err := os.Stat(realArchive)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(origInfo, linfo) {
		t.Fatal("expected zero-copy hardlink on same filesystem")
	}

	cleanup()
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Fatalf("expected isolated dir %s to be removed by cleanup", srcDir)
	}
	if _, err := os.Stat(realArchive); err != nil {
		t.Fatalf("original archive must remain intact after cleanup: %v", err)
	}
}

func TestStageIsolatedSourceArchiveCopyFallbackOnEXDEV(t *testing.T) {
	srcRoot := t.TempDir()
	stageDir := t.TempDir()
	archive := filepath.Join(srcRoot, "rootfs.tar.gz")
	if err := os.WriteFile(archive, []byte("archive-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	srcDir, srcName, cleanup, err := stageIsolatedSourceArchiveWithLink(archive, stageDir, func(_, _ string) error {
		return syscall.EXDEV
	})
	if err != nil {
		t.Fatalf("stageIsolatedSourceArchiveWithLink failed: %v", err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	if srcDir != filepath.Join(stageDir, "source") {
		t.Fatalf("fallback srcDir = %q, want %q", srcDir, filepath.Join(stageDir, "source"))
	}
	got, err := os.ReadFile(filepath.Join(srcDir, srcName))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "archive-payload" {
		t.Fatalf("copied archive = %q, want archive-payload", got)
	}
}

func TestBuildQemuInvocationAMD64AndARM64(t *testing.T) {
	runner := &vmassets.QemuSystemBundle{
		RootDir:     "/cache/qemu",
		LoaderPath:  "/cache/qemu/lib/ld-musl-x86_64.so.1",
		LibraryPath: "/cache/qemu/lib:/cache/qemu/usr/lib",
		QemuPath:    "/cache/qemu/usr/bin/qemu-system-x86_64",
		DataDirs:    []string{"/cache/qemu/usr/share/qemu"},
	}

	exe, args, err := buildQemuInvocation(qemuRunConfig{
		Arch:          "amd64",
		CPUs:          2,
		MemoryBytes:   1024 * 1024 * 1024,
		KernelPath:    "/cache/vmlinuz",
		InitramfsPath: "/cache/initramfs.cpio.gz",
		ImagePath:     "/tmp/my,image.img",
		StageDir:      "/tmp/stage,dir",
		SourceDir:     "/tmp/source,dir",
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("buildQemuInvocation(amd64) failed: %v", err)
	}
	if exe != runner.LoaderPath {
		t.Fatalf("exe = %q, want %q", exe, runner.LoaderPath)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--library-path /cache/qemu/lib:/cache/qemu/usr/lib /cache/qemu/usr/bin/qemu-system-x86_64",
		"-L /cache/qemu/usr/share/qemu",
		"-machine q35,accel=kvm",
		"-cpu host",
		"-smp 2",
		"-m 1024M",
		"-nodefaults",
		"-display none",
		"-monitor none",
		"-no-reboot",
		"console=hvc0 rdinit=/init quiet loglevel=3 panic=-1 imgbuild.fs=9p",
		"stdio,id=con,signal=off",
		"file=/tmp/my,,image.img,format=raw,if=none,id=disk0,cache=writeback",
		"-netdev user,id=net0",
		"local,id=fs_host,path=/tmp/stage,,dir,security_model=none",
		"local,id=fs_source,path=/tmp/source,,dir,security_model=none,readonly=on",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("amd64 args missing %q\nfull args: %s", want, joined)
		}
	}

	// Verify arm64 machine/GIC flags and omission of source share when SourceDir is empty.
	_, armArgs, err := buildQemuInvocation(qemuRunConfig{
		Arch:          "arm64",
		KernelPath:    "/cache/vmlinuz",
		InitramfsPath: "/cache/initramfs.cpio.gz",
		ImagePath:     "/tmp/disk.img",
		StageDir:      "/tmp/stage",
		Runner:        runner,
	})
	if err != nil {
		t.Fatalf("buildQemuInvocation(arm64) failed: %v", err)
	}
	if !slices.Contains(armArgs, "virt,accel=kvm,gic-version=max") {
		t.Errorf("arm64 args missing virt,accel=kvm,gic-version=max: %v", armArgs)
	}
	if strings.Contains(strings.Join(armArgs, " "), "fs_source") {
		t.Errorf("arm64 args unexpectedly included fs_source when SourceDir is empty")
	}

	if _, _, err := buildQemuInvocation(qemuRunConfig{
		Arch:          "riscv64",
		KernelPath:    "/k",
		InitramfsPath: "/i",
		ImagePath:     "/img",
		StageDir:      "/s",
		Runner:        runner,
	}); err == nil {
		t.Fatal("expected error for unsupported architecture")
	}

	// Empty LibraryPath omits --library-path, and relative ImagePath with ':' is absolutized.
	noLibRunner := *runner
	noLibRunner.LibraryPath = ""
	_, relArgs, err := buildQemuInvocation(qemuRunConfig{
		Arch:          "amd64",
		KernelPath:    "/cache/vmlinuz",
		InitramfsPath: "/cache/initramfs.cpio.gz",
		ImagePath:     "build:1/disk.img",
		StageDir:      "/tmp/stage",
		Runner:        &noLibRunner,
	})
	if err != nil {
		t.Fatalf("buildQemuInvocation(relative image) failed: %v", err)
	}
	if slices.Contains(relArgs, "--library-path") {
		t.Errorf("unexpected --library-path when LibraryPath is empty: %v", relArgs)
	}
	if !strings.Contains(strings.Join(relArgs, " "), "file=/") {
		t.Errorf("expected relative ImagePath with ':' to be absolutized in -drive arg: %v", relArgs)
	}
}

func TestCheckKVMAccess(t *testing.T) {
	err := checkKVMAccess("/dev/kvm", func(_ string, _ int, _ os.FileMode) (*os.File, error) {
		return nil, os.ErrNotExist
	})
	if err == nil || !strings.Contains(err.Error(), "not available") || !strings.Contains(err.Error(), "-backend=native") {
		t.Fatalf("missing KVM error = %v", err)
	}

	err = checkKVMAccess("/dev/kvm", func(_ string, _ int, _ os.FileMode) (*os.File, error) {
		return nil, os.ErrPermission
	})
	if err == nil || !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), "kvm group") {
		t.Fatalf("permission denied KVM error = %v", err)
	}

	f, createErr := os.CreateTemp(t.TempDir(), "fake-kvm")
	if createErr != nil {
		t.Fatal(createErr)
	}
	path := f.Name()
	_ = f.Close()

	if err := checkKVMAccess(path, os.OpenFile); err != nil {
		t.Fatalf("expected accessible KVM file to pass: %v", err)
	}
}

func TestVMInitScriptTransportAndTrap(t *testing.T) {
	script := string(vm.InitScript)
	for _, want := range []string{
		"trap cleanup_and_poweroff EXIT",
		"9p 9pnet 9pnet_virtio",
		"imgbuild.fs=*",
		"mount -t virtiofs host /mnt/host",
		"mount -t 9p -o trans=virtio,version=9p2000.L,msize=1048576 host /mnt/host",
		"mount -t 9p -o trans=virtio,version=9p2000.L,msize=1048576,ro source /mnt/source",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("vm/init missing %q", want)
		}
	}
}
