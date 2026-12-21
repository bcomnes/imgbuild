//go:build linux

package imgbuild

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// vmProcessSupervisor runs the Linux QEMU hypervisor process with clean cancellation
// and guaranteed exit before staging cleanup.
type vmProcessSupervisor interface {
	Run(ctx context.Context, exe string, args []string, stdout io.Writer) error
}

// LinuxVMBackend customizes Linux disk images without root privileges by booting an
// ephemeral KVM-backed Linux microVM using an embedded or cached Alpine QEMU runner.
type LinuxVMBackend struct {
	// CPUs sets the vCPU count for the microVM (defaults to 2-4 based on host cores).
	CPUs uint
	// MemoryBytes sets the microVM RAM size in bytes (defaults to 2 GiB).
	MemoryBytes uint64
	// KernelPath optionally overrides the embedded/cached Linux kernel path.
	KernelPath string
	// InitramfsPath optionally overrides the embedded/cached Linux initramfs path.
	InitramfsPath string
	// KVMPath optionally overrides "/dev/kvm" (used in tests).
	KVMPath string

	supervisor vmProcessSupervisor
	openKVM    func(name string, flag int, perm os.FileMode) (*os.File, error)
}

// Preflight verifies host architecture support, VM override paths, and /dev/kvm access
// before downloading or modifying any disk image.
func (b *LinuxVMBackend) Preflight(_ context.Context, _ *Config, opts BuildOptions) error {
	if err := validateVMArch(runtime.GOARCH); err != nil {
		return err
	}

	kernelPath := opts.VMKernel
	if kernelPath == "" {
		kernelPath = b.KernelPath
	}
	initramfsPath := opts.VMInitramfs
	if initramfsPath == "" {
		initramfsPath = b.InitramfsPath
	}
	if err := validateVMOverridePaths(kernelPath, initramfsPath); err != nil {
		return err
	}

	return checkKVMAccess(b.KVMPath, b.openKVM)
}

// Customize boots an ephemeral KVM-backed Linux microVM with imagePath attached as /dev/vda,
// shares staged provisioning files over virtio-9p, streams live console output,
// and waits for clean guest shutdown and a successful GuestStatus.
func (b *LinuxVMBackend) Customize(ctx context.Context, cfg *Config, imagePath string, opts BuildOptions) error {
	if err := b.Preflight(ctx, cfg, opts); err != nil {
		return err
	}

	cacheDir, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return err
	}

	kernelOverride := opts.VMKernel
	if kernelOverride == "" {
		kernelOverride = b.KernelPath
	}
	initramfsOverride := opts.VMInitramfs
	if initramfsOverride == "" {
		initramfsOverride = b.InitramfsPath
	}

	kernelPath, initramfsPath, err := resolveVMAssets(ctx, cacheDir, runtime.GOARCH, kernelOverride, initramfsOverride, opts.HTTPClient, opts.Stdout)
	if err != nil {
		return err
	}

	qemuRunner, err := resolveQemuSystemRunner(ctx, cacheDir, runtime.GOARCH, opts.HTTPClient, opts.Stdout)
	if err != nil {
		return err
	}

	sess, err := prepareVMSession(cfg, imagePath, opts)
	if err != nil {
		return err
	}
	defer sess.Cleanup()

	exe, args, err := buildQemuInvocation(qemuRunConfig{
		Arch:          runtime.GOARCH,
		CPUs:          b.CPUs,
		MemoryBytes:   b.MemoryBytes,
		KernelPath:    kernelPath,
		InitramfsPath: initramfsPath,
		ImagePath:     imagePath,
		StageDir:      sess.StageDir,
		SourceDir:     sess.SourceDir,
		Runner:        qemuRunner,
	})
	if err != nil {
		return err
	}

	sup := b.supervisor
	if sup == nil {
		sup = linuxProcessSupervisor{gracePeriod: 5 * time.Second}
	}

	logf(opts.Stdout, "Booting ephemeral Linux KVM microVM (%s) for %s\n", runtime.GOARCH, imagePath)
	if err := sup.Run(ctx, exe, args, opts.Stdout); err != nil {
		return err
	}

	return verifyGuestStatus(sess.StageDir)
}

type linuxProcessSupervisor struct {
	gracePeriod time.Duration
}

func (s linuxProcessSupervisor) Run(ctx context.Context, exe string, args []string, stdout io.Writer) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create VM stdin pipe: %w", err)
	}
	defer stdinW.Close()

	var stderrBuf bytes.Buffer
	cmd := exec.Command(exe, args...)
	cmd.Stdin = stdinR
	if stdout != nil {
		cmd.Stdout = stdout
	} else {
		cmd.Stdout = io.Discard
	}
	cmd.Stderr = &stderrBuf
	cmd.Env = filterOutEnv(os.Environ(), "LD_LIBRARY_PATH", "LD_PRELOAD")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		return fmt.Errorf("start Linux KVM VM (%s): %w", exe, err)
	}
	_ = stdinR.Close()

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- cmd.Wait()
	}()

	grace := s.gracePeriod
	if grace <= 0 {
		grace = 5 * time.Second
	}

	select {
	case err := <-doneCh:
		if err != nil {
			detail := bytes.TrimSpace(stderrBuf.Bytes())
			if len(detail) > 0 {
				return fmt.Errorf("Linux KVM VM failed: %w: %s", err, detail)
			}
			return fmt.Errorf("Linux KVM VM failed: %w", err)
		}
		return nil
	case <-ctx.Done():
		pgid := -cmd.Process.Pid
		_ = syscall.Kill(pgid, syscall.SIGTERM)
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-doneCh:
		case <-timer.C:
			_ = syscall.Kill(pgid, syscall.SIGKILL)
			<-doneCh
		}
		return ctx.Err()
	}
}

func filterOutEnv(env []string, dropKeys ...string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		drop := false
		for _, k := range dropKeys {
			if strings.HasPrefix(entry, k+"=") {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, entry)
		}
	}
	return out
}
