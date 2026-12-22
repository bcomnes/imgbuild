package imgbuild

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
	"github.com/bcomnes/imgbuild/pkg/vmbundle"
)

const defaultVMMemoryBytes = 2 * 1024 * 1024 * 1024 // 2 GiB

// VMConfig configures CPU, memory, and optional kernel/initramfs overrides shared
// by the macOS and Linux microVM backends.
type VMConfig struct {
	// CPUs sets the vCPU count for the microVM (defaults to 2-4 based on host cores).
	CPUs uint
	// MemoryBytes sets the microVM RAM size in bytes (defaults to 2 GiB).
	MemoryBytes uint64
	// KernelPath optionally overrides the embedded/cached Linux kernel path.
	KernelPath string
	// InitramfsPath optionally overrides the embedded/cached Linux initramfs path.
	InitramfsPath string
}

func (c VMConfig) effectiveCPUs() uint {
	if c.CPUs > 0 {
		return c.CPUs
	}
	return uint(min(max(runtime.NumCPU()/2, 2), 4))
}

func (c VMConfig) effectiveMemoryBytes() uint64 {
	return cmp.Or(c.MemoryBytes, uint64(defaultVMMemoryBytes))
}

func (c VMConfig) effectiveOverrides(opts BuildOptions) (kernelPath, initramfsPath string) {
	return cmp.Or(opts.VMKernel, c.KernelPath), cmp.Or(opts.VMInitramfs, c.InitramfsPath)
}

func (c VMConfig) preflight(goArch string, opts BuildOptions) error {
	if err := validateVMArch(goArch); err != nil {
		return err
	}
	kernelPath, initramfsPath := c.effectiveOverrides(opts)
	return vmbundle.ValidateOverridePaths(kernelPath, initramfsPath)
}

func (c VMConfig) resolveAssets(ctx context.Context, cacheDir, goArch string, opts BuildOptions) (kernelPath, initramfsPath string, err error) {
	kernelOverride, initramfsOverride := c.effectiveOverrides(opts)
	return vmbundle.ResolveVMAssetsWithProgress(ctx, cacheDir, goArch, kernelOverride, initramfsOverride, opts.HTTPClient, opts.Stdout, opts.DownloadProgress)
}

func validateVMArch(goArch string) error {
	switch goArch {
	case "amd64", "arm64":
		return nil
	default:
		return fmt.Errorf("VM backend is not supported on architecture %q (supported: amd64, arm64)", goArch)
	}
}

// vmSession holds per-build VM staging state and isolated read-only source staging.
type vmSession struct {
	StageDir   string
	SourceDir  string
	SourceName string
	cleanups   []func()
}

// Cleanup runs all registered session cleanup handlers in LIFO order.
func (s *vmSession) Cleanup() {
	for _, fn := range slices.Backward(s.cleanups) {
		fn()
	}
}

func prepareVMSession(cfg *Config, input CustomizeInput, opts BuildOptions) (*vmSession, error) {
	growApplied := false
	if cfg.Image.Method != "new" && cfg.Image.SizeBytes > 0 {
		var err error
		growApplied, err = GrowImageFile(input.ImagePath, cfg.Image.SizeBytes, opts.Stdout)
		if err != nil {
			return nil, err
		}
	}

	stageDir, err := os.MkdirTemp("", "imgbuild-vm-stage-*")
	if err != nil {
		return nil, fmt.Errorf("create VM staging dir: %w", err)
	}

	sess := &vmSession{
		StageDir: stageDir,
		cleanups: []func(){func() { _ = os.RemoveAll(stageDir) }},
	}

	if cfg.Image.Method == "new" && input.SourceArchivePath != "" {
		sourceDir, sourceName, srcCleanup, err := stageIsolatedSourceArchive(input.SourceArchivePath, stageDir)
		if err != nil {
			sess.Cleanup()
			return nil, err
		}
		if srcCleanup != nil {
			sess.cleanups = append(sess.cleanups, srcCleanup)
		}
		sess.SourceDir = sourceDir
		sess.SourceName = sourceName
	}

	color := termstyle.ColorEnabled(opts.Stdout)
	if _, err := stageGuestJob(cfg, stageDir, opts.NoQemu, growApplied, sess.SourceName, &color); err != nil {
		sess.Cleanup()
		return nil, err
	}

	return sess, nil
}

// stageIsolatedSourceArchive creates a private read-only-shareable directory containing only
// the selected rootfs archive so the VM never sees sibling cache entries or the working directory.
// It resolves host symlinks first, prefers a zero-copy hardlink inside stageDir/source
// (or a private sibling directory on EXDEV), and falls back to copying into stageDir.
func stageIsolatedSourceArchive(sourceArchivePath, stageDir string) (sourceDir, sourceName string, cleanup func(), err error) {
	return stageIsolatedSourceArchiveWithLink(sourceArchivePath, stageDir, os.Link)
}

func stageIsolatedSourceArchiveWithLink(
	sourceArchivePath, stageDir string,
	linkFn func(oldname, newname string) error,
) (sourceDir, sourceName string, cleanup func(), err error) {
	absSource, err := filepath.Abs(sourceArchivePath)
	if err != nil {
		return "", "", nil, fmt.Errorf("resolve source archive path: %w", err)
	}
	sourceName = filepath.Base(absSource)

	resolvedSource, err := filepath.EvalSymlinks(absSource)
	if err != nil {
		return "", "", nil, fmt.Errorf("resolve source archive symlink %s: %w", absSource, err)
	}
	info, err := os.Stat(resolvedSource)
	if err != nil {
		return "", "", nil, fmt.Errorf("stat source archive %s: %w", resolvedSource, err)
	}
	if info.IsDir() {
		return "", "", nil, fmt.Errorf("source archive %s is a directory", resolvedSource)
	}

	// Prefer a zero-copy hardlink inside stageDir/source so we never touch the user's source directory.
	fallbackDir := filepath.Join(stageDir, "source")
	if err := os.MkdirAll(fallbackDir, 0o700); err != nil {
		return "", "", nil, fmt.Errorf("create staged source dir: %w", err)
	}
	stagedDst := filepath.Join(fallbackDir, sourceName)
	if linkErr := linkFn(resolvedSource, stagedDst); linkErr == nil {
		return fallbackDir, sourceName, func() { _ = os.RemoveAll(fallbackDir) }, nil
	}

	// If stageDir is on a different filesystem (EXDEV), try a private sibling dir on the source filesystem.
	if isoDir, mkErr := os.MkdirTemp(filepath.Dir(resolvedSource), ".imgbuild-src-*"); mkErr == nil {
		dst := filepath.Join(isoDir, sourceName)
		if linkErr := linkFn(resolvedSource, dst); linkErr == nil {
			_ = os.RemoveAll(fallbackDir)
			return isoDir, sourceName, func() { _ = os.RemoveAll(isoDir) }, nil
		}
		_ = os.RemoveAll(isoDir)
	}

	// Fall back to copying the archive into stageDir/source.
	if err := fsutil.CopyFile(resolvedSource, stagedDst, 0o444); err != nil {
		return "", "", nil, fmt.Errorf("copy source archive %s: %w", resolvedSource, err)
	}
	return fallbackDir, sourceName, nil, nil
}

func verifyGuestStatus(stageDir string) error {
	status, err := ReadGuestStatus(stageDir, "status.json")
	if err != nil {
		return fmt.Errorf("microVM exited without reporting status: %w", err)
	}
	if !status.OK {
		return fmt.Errorf("guest customization failed: %s", status.Error)
	}
	return nil
}
