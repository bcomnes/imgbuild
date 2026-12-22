// Package vmbundle resolves, materializes, and auto-caches Linux microVM
// kernel/initramfs bundles and Alpine musl QEMU system runners.
//
// When embedded assets (built with -tags embedassets) are present, vmbundle
// materializes them directly offline via pkg/vmassets. Otherwise it assembles
// and caches verified Alpine bundles on demand via pkg/assetbuilder.
package vmbundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/arch"
	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
	"github.com/bcomnes/imgbuild/pkg/fsutil"
	"github.com/bcomnes/imgbuild/pkg/progress"
	"github.com/bcomnes/imgbuild/pkg/qemuassets"
	"github.com/bcomnes/imgbuild/pkg/vmassets"
	"github.com/bcomnes/imgbuild/vm"
)

// ValidateOverridePaths checks that kernelPath and initramfsPath are either both empty
// or both point to existing, readable regular files.
func ValidateOverridePaths(kernelPath, initramfsPath string) error {
	if kernelPath == "" && initramfsPath == "" {
		return nil
	}
	if kernelPath == "" || initramfsPath == "" {
		return errors.New("both VM kernel and initramfs override paths must be specified together")
	}
	if err := ensureReadableFile(kernelPath, "VM kernel"); err != nil {
		return err
	}
	if err := ensureReadableFile(initramfsPath, "VM initramfs"); err != nil {
		return err
	}
	return nil
}

// ResolveVMAssets returns filesystem paths to a bootable Linux kernel and initramfs
// for goArch using explicit override paths, embedded -tags embedassets blobs, or an
// auto-cached bundle assembled on demand under cacheDir.
func ResolveVMAssets(
	ctx context.Context,
	cacheDir, goArch, kernelOverride, initramfsOverride string,
	httpClient *http.Client,
	stdout io.Writer,
) (kernelPath, initramfsPath string, err error) {
	return ResolveVMAssetsWithProgress(ctx, cacheDir, goArch, kernelOverride, initramfsOverride, httpClient, stdout, nil)
}

// ResolveVMAssetsWithProgress is ResolveVMAssets with optional download updates.
func ResolveVMAssetsWithProgress(ctx context.Context, cacheDir, goArch, kernelOverride, initramfsOverride string, httpClient *http.Client, stdout io.Writer, report progress.Reporter) (string, string, error) {
	if kernelOverride != "" || initramfsOverride != "" {
		if err := ValidateOverridePaths(kernelOverride, initramfsOverride); err != nil {
			return "", "", err
		}
		return kernelOverride, initramfsOverride, nil
	}

	if kBytes, iBytes, ok := vmassets.Embedded(); ok {
		bundle, err := vmassets.Materialize(cacheDir, kBytes, iBytes)
		if err != nil {
			return "", "", err
		}
		return bundle.KernelPath, bundle.InitramfsPath, nil
	}

	return ensureAutoCachedVMBundle(ctx, cacheDir, goArch, httpClient, stdout, report)
}

// ResolveQemuSystemRunner returns a materialized Alpine musl QEMU system runner bundle
// for goArch using embedded -tags embedassets blobs or an auto-cached archive built
// on demand under cacheDir.
func ResolveQemuSystemRunner(
	ctx context.Context,
	cacheDir, goArch string,
	httpClient *http.Client,
	stdout io.Writer,
) (*qemuassets.SystemBundle, error) {
	return ResolveQemuSystemRunnerWithProgress(ctx, cacheDir, goArch, httpClient, stdout, nil)
}

// ResolveQemuSystemRunnerWithProgress is ResolveQemuSystemRunner with optional download updates.
func ResolveQemuSystemRunnerWithProgress(ctx context.Context, cacheDir, goArch string, httpClient *http.Client, stdout io.Writer, report progress.Reporter) (*qemuassets.SystemBundle, error) {
	if raw, ok := qemuassets.EmbeddedSystem(); ok {
		return qemuassets.MaterializeSystem(cacheDir, goArch, raw)
	}

	alpineArch, err := arch.GoToAlpine(goArch)
	if err != nil {
		return nil, err
	}

	repo := assetbuilder.AlpineRepo{
		CacheDir:         filepath.Join(cacheDir, "apk-cache"),
		HTTPClient:       httpClient,
		Log:              stdout,
		DownloadProgress: report,
	}
	idx, err := repo.FetchIndex(ctx, alpineArch, []string{"main", "community"}, false)
	if err != nil {
		return nil, fmt.Errorf("fetch Alpine package index for auto-cached QEMU runner: %w", err)
	}

	h := sha256.Sum256([]byte("qemu-system-auto-v1|" + goArch + "|" + assetbuilder.DefaultAlpineVersion + "|" + idx.Digest))
	key := hex.EncodeToString(h[:8])
	autoDir := filepath.Join(cacheDir, "qemu-system", "auto-archive-"+goArch+"-"+key)
	archivePath := filepath.Join(autoDir, "qemu-system.tar.zst")

	if !fsutil.FileNonEmpty(archivePath) {
		logf(stdout, "No embedded QEMU runner found; building and caching Alpine %s QEMU bundle in %s\n", assetbuilder.DefaultAlpineVersion, autoDir)
		if err := os.MkdirAll(filepath.Dir(autoDir), 0o755); err != nil {
			return nil, err
		}
		tmpDir, err := os.MkdirTemp(filepath.Dir(autoDir), ".qemu-sys-auto-*")
		if err != nil {
			return nil, fmt.Errorf("create temp QEMU bundle dir: %w", err)
		}
		defer os.RemoveAll(tmpDir)

		if err := assetbuilder.BuildQemuSystemBundle(ctx, assetbuilder.BuildOptions{
			AlpineRepo: repo,
			Arch:       goArch,
			OutputDir:  tmpDir,
			Index:      idx,
		}); err != nil {
			return nil, fmt.Errorf("auto-build QEMU runner bundle: %w", err)
		}

		if err := os.Rename(tmpDir, autoDir); err != nil {
			if !fsutil.FileNonEmpty(archivePath) {
				return nil, fmt.Errorf("commit auto-cached QEMU runner bundle: %w", err)
			}
		}
	}

	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return nil, fmt.Errorf("read cached QEMU runner archive: %w", err)
	}
	return qemuassets.MaterializeSystem(cacheDir, goArch, raw)
}

func ensureAutoCachedVMBundle(
	ctx context.Context,
	cacheDir, goArch string,
	httpClient *http.Client,
	stdout io.Writer,
	report progress.Reporter,
) (kernelPath, initramfsPath string, err error) {
	alpineArch, err := arch.GoToAlpine(goArch)
	if err != nil {
		return "", "", err
	}

	repo := assetbuilder.AlpineRepo{
		CacheDir:         filepath.Join(cacheDir, "apk-cache"),
		HTTPClient:       httpClient,
		Log:              stdout,
		DownloadProgress: report,
	}
	idx, err := repo.FetchIndex(ctx, alpineArch, []string{"main", "community"}, false)
	if err != nil {
		return "", "", fmt.Errorf("fetch Alpine package index for auto-cached VM bundle: %w", err)
	}

	guestBin, repoRoot, err := resolveAutoGuestBinary(goArch)
	if err != nil {
		return "", "", err
	}

	// Build a deterministic key from arch, signed APKINDEX digest, vm/init, and guest binary.
	h := sha256.New()
	_, _ = h.Write([]byte("vm-auto-v1|" + goArch + "|" + assetbuilder.DefaultAlpineVersion + "|" + idx.Digest + "|"))
	_, _ = h.Write(vm.InitScript)
	if len(guestBin) > 0 {
		_, _ = h.Write(guestBin)
	} else {
		// When cross-compiling from a local repo checkout, include executable bytes as version proxy.
		if exePath, eErr := os.Executable(); eErr == nil {
			if b, rErr := os.ReadFile(exePath); rErr == nil {
				_, _ = h.Write(b)
			}
		}
	}
	key := hex.EncodeToString(h.Sum(nil))[:16]

	autoDir := filepath.Join(cacheDir, "vm", "auto-"+goArch+"-"+key)
	rawKernelPath := filepath.Join(autoDir, "vmlinuz")
	rawInitramfsPath := filepath.Join(autoDir, "initramfs.cpio.gz")

	if !fsutil.FileNonEmpty(rawKernelPath) || !fsutil.FileNonEmpty(rawInitramfsPath) {
		logf(stdout, "No embedded microVM assets found; building and caching Alpine %s VM bundle in %s\n", assetbuilder.DefaultAlpineVersion, autoDir)
		if err := os.MkdirAll(filepath.Dir(autoDir), 0o755); err != nil {
			return "", "", fmt.Errorf("create VM cache dir: %w", err)
		}
		tmpDir, err := os.MkdirTemp(filepath.Dir(autoDir), ".vm-auto-*")
		if err != nil {
			return "", "", fmt.Errorf("create temp VM bundle dir: %w", err)
		}
		defer os.RemoveAll(tmpDir)

		if err := assetbuilder.BuildVMBundle(ctx, assetbuilder.BuildOptions{
			AlpineRepo:  repo,
			RepoRoot:    repoRoot,
			Arch:        goArch,
			OutputDir:   tmpDir,
			GuestBinary: guestBin,
			InitScript:  vm.InitScript,
			Index:       idx,
		}); err != nil {
			return "", "", fmt.Errorf("auto-build VM bundle: %w", err)
		}

		if err := os.Rename(tmpDir, autoDir); err != nil {
			// Concurrent builder may have won the race.
			if !fsutil.FileNonEmpty(rawKernelPath) || !fsutil.FileNonEmpty(rawInitramfsPath) {
				return "", "", fmt.Errorf("commit auto-cached VM bundle: %w", err)
			}
		}
	}

	kBytes, err := os.ReadFile(rawKernelPath)
	if err != nil {
		return "", "", fmt.Errorf("read cached VM kernel: %w", err)
	}
	iBytes, err := os.ReadFile(rawInitramfsPath)
	if err != nil {
		return "", "", fmt.Errorf("read cached VM initramfs: %w", err)
	}
	bundle, err := vmassets.Materialize(cacheDir, kBytes, iBytes)
	if err != nil {
		return "", "", err
	}
	return bundle.KernelPath, bundle.InitramfsPath, nil
}

func resolveAutoGuestBinary(goArch string) (guestBin []byte, repoRoot string, err error) {
	if runtime.GOOS == "linux" && runtime.GOARCH == goArch {
		if exePath, exeErr := os.Executable(); exeErr == nil {
			if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
				exePath = resolved
			}
			if !strings.HasSuffix(exePath, ".test") && isStaticLinuxELF(exePath, goArch) {
				b, readErr := os.ReadFile(exePath)
				if readErr == nil && len(b) > 0 {
					return b, "", nil
				}
			}
		}
	}

	if root := findImgbuildRepoRoot(); root != "" {
		if _, lookErr := exec.LookPath("go"); lookErr == nil {
			return nil, root, nil
		}
	}

	if runtime.GOOS == "linux" {
		return nil, "", errors.New("no embedded microVM assets found and current binary cannot be reused inside Alpine initramfs; build a static binary (CGO_ENABLED=0), build with embedassets, or provide explicit VM kernel and initramfs paths")
	}
	return nil, "", errors.New("no embedded microVM assets found and no imgbuild source checkout with 'go' in PATH was found to cross-compile the Linux guest binary; build with embedassets or provide explicit VM kernel and initramfs paths")
}

func isStaticLinuxELF(path, goArch string) bool {
	f, err := elf.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	switch goArch {
	case "amd64":
		if f.Machine != elf.EM_X86_64 {
			return false
		}
	case "arm64":
		if f.Machine != elf.EM_AARCH64 {
			return false
		}
	default:
		return false
	}

	for _, prog := range f.Progs {
		if prog.Type == elf.PT_INTERP {
			return false
		}
	}
	return true
}

func findImgbuildRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		goMod := filepath.Join(dir, "go.mod")
		if data, err := os.ReadFile(goMod); err == nil {
			if bytes.Contains(data, []byte("module github.com/bcomnes/imgbuild")) {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func ensureReadableFile(path, label string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s %q: %w", label, path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s %q is a directory", label, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s %q: %w", label, path, err)
	}
	return f.Close()
}

func logf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, format, args...)
}
