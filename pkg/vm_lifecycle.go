package imgbuild

import (
	"bytes"
	"cmp"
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
	"slices"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
	"github.com/bcomnes/imgbuild/pkg/vmassets"
	"github.com/bcomnes/imgbuild/vm"
)

const defaultVMMemoryBytes = 2 * 1024 * 1024 * 1024 // 2 GiB

func defaultVMCPUs(configured uint) uint {
	if configured > 0 {
		return configured
	}
	return uint(min(max(runtime.NumCPU()/2, 2), 4))
}

func defaultVMMemory(configured uint64) uint64 {
	return cmp.Or(configured, uint64(defaultVMMemoryBytes))
}

func validateVMArch(goArch string) error {
	switch goArch {
	case "amd64", "arm64":
		return nil
	default:
		return fmt.Errorf("VM backend is not supported on architecture %q (supported: amd64, arm64)", goArch)
	}
}

func validateVMOverridePaths(kernelPath, initramfsPath string) error {
	if kernelPath == "" && initramfsPath == "" {
		return nil
	}
	if kernelPath == "" || initramfsPath == "" {
		return errors.New("both -vm-kernel and -vm-initramfs must be specified together")
	}
	if err := ensureReadableFile(kernelPath, "VM kernel"); err != nil {
		return err
	}
	if err := ensureReadableFile(initramfsPath, "VM initramfs"); err != nil {
		return err
	}
	return nil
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

func prepareVMSession(cfg *Config, imagePath string, opts BuildOptions) (*vmSession, error) {
	growApplied := false
	if cfg.Image.Method != "new" && cfg.Image.SizeBytes > 0 {
		var err error
		growApplied, err = GrowImageFile(imagePath, cfg.Image.SizeBytes, opts.Stdout)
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

	if cfg.Image.Method == "new" && opts.SourceArchivePath != "" {
		sourceDir, sourceName, srcCleanup, err := stageIsolatedSourceArchive(opts.SourceArchivePath, stageDir)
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

	color := ColorEnabled(opts.Stdout)
	if _, err := stageGuestJob(cfg, stageDir, opts.NoQemu, growApplied, sess.SourceName, &color); err != nil {
		sess.Cleanup()
		return nil, err
	}

	return sess, nil
}

// stageIsolatedSourceArchive creates a private read-only-shareable directory containing only
// the selected rootfs archive so the VM never sees sibling cache entries or the working directory.
// It resolves host symlinks first, prefers a zero-copy hardlink on the same filesystem,
// and falls back to copying into stageDir on EXDEV or unwritable source directories.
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
	if err := copyFile(resolvedSource, stagedDst, 0o444); err != nil {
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

func resolveVMAssets(
	ctx context.Context,
	cacheDir, goArch, kernelOverride, initramfsOverride string,
	httpClient *http.Client,
	stdout io.Writer,
) (kernelPath, initramfsPath string, err error) {
	if kernelOverride != "" || initramfsOverride != "" {
		if err := validateVMOverridePaths(kernelOverride, initramfsOverride); err != nil {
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

	return ensureAutoCachedVMBundle(ctx, cacheDir, goArch, httpClient, stdout)
}

func ensureAutoCachedVMBundle(
	ctx context.Context,
	cacheDir, goArch string,
	httpClient *http.Client,
	stdout io.Writer,
) (kernelPath, initramfsPath string, err error) {
	alpineArch, err := goArchToAlpine(goArch)
	if err != nil {
		return "", "", err
	}

	apkCacheDir := filepath.Join(cacheDir, "apk-cache")
	idx, err := assetbuilder.FetchAPKIndexWithOptions(ctx, assetbuilder.DefaultAlpineMirror, assetbuilder.DefaultAlpineVersion, alpineArch, []string{"main", "community"}, assetbuilder.FetchAPKIndexOptions{
		HTTPClient: httpClient,
		CacheDir:   apkCacheDir,
		Log:        stdout,
	})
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

	if !fileNonEmpty(rawKernelPath) || !fileNonEmpty(rawInitramfsPath) {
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
			RepoRoot:    repoRoot,
			Arch:        goArch,
			OutputDir:   tmpDir,
			CacheDir:    apkCacheDir,
			GuestBinary: guestBin,
			InitScript:  vm.InitScript,
			Index:       idx,
			HTTPClient:  httpClient,
			Log:         stdout,
		}); err != nil {
			return "", "", fmt.Errorf("auto-build VM bundle: %w", err)
		}

		if err := os.Rename(tmpDir, autoDir); err != nil {
			// Concurrent builder may have won the race.
			if !fileNonEmpty(rawKernelPath) || !fileNonEmpty(rawInitramfsPath) {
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

func resolveQemuSystemRunner(
	ctx context.Context,
	cacheDir, goArch string,
	httpClient *http.Client,
	stdout io.Writer,
) (*vmassets.QemuSystemBundle, error) {
	if raw, ok := vmassets.EmbeddedQemuSystem(); ok {
		return vmassets.MaterializeQemuSystem(cacheDir, goArch, raw)
	}

	alpineArch, err := goArchToAlpine(goArch)
	if err != nil {
		return nil, err
	}

	apkCacheDir := filepath.Join(cacheDir, "apk-cache")
	idx, err := assetbuilder.FetchAPKIndexWithOptions(ctx, assetbuilder.DefaultAlpineMirror, assetbuilder.DefaultAlpineVersion, alpineArch, []string{"main", "community"}, assetbuilder.FetchAPKIndexOptions{
		HTTPClient: httpClient,
		CacheDir:   apkCacheDir,
		Log:        stdout,
	})
	if err != nil {
		return nil, fmt.Errorf("fetch Alpine package index for auto-cached QEMU runner: %w", err)
	}

	h := sha256.Sum256([]byte("qemu-system-auto-v1|" + goArch + "|" + assetbuilder.DefaultAlpineVersion + "|" + idx.Digest))
	key := hex.EncodeToString(h[:8])
	autoDir := filepath.Join(cacheDir, "qemu-system", "auto-archive-"+goArch+"-"+key)
	archivePath := filepath.Join(autoDir, "qemu-system.tar.zst")

	if !fileNonEmpty(archivePath) {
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
			Arch:       goArch,
			OutputDir:  tmpDir,
			CacheDir:   apkCacheDir,
			Index:      idx,
			HTTPClient: httpClient,
			Log:        stdout,
		}); err != nil {
			return nil, fmt.Errorf("auto-build QEMU runner bundle: %w", err)
		}

		if err := os.Rename(tmpDir, autoDir); err != nil {
			if !fileNonEmpty(archivePath) {
				return nil, fmt.Errorf("commit auto-cached QEMU runner bundle: %w", err)
			}
		}
	}

	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return nil, fmt.Errorf("read cached QEMU runner archive: %w", err)
	}
	return vmassets.MaterializeQemuSystem(cacheDir, goArch, raw)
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
		return nil, "", errors.New("no embedded microVM assets found and current binary cannot be reused inside Alpine initramfs; rebuild with 'CGO_ENABLED=0 go build .' or 'go generate -tags embedassets ./... && go build -tags embedassets .', or pass -vm-kernel and -vm-initramfs")
	}
	return nil, "", errors.New("no embedded microVM assets found and no imgbuild source checkout with 'go' in PATH was found to cross-compile the Linux guest binary; rebuild with 'go generate -tags embedassets ./... && go build -tags embedassets .', or pass -vm-kernel and -vm-initramfs")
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

func goArchToAlpine(goArch string) (string, error) {
	switch goArch {
	case "amd64":
		return "x86_64", nil
	case "arm64":
		return "aarch64", nil
	default:
		return "", fmt.Errorf("unsupported VM architecture %q (expected amd64 or arm64)", goArch)
	}
}

func fileNonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func formatQemuOptValue(v string) string {
	return strings.ReplaceAll(v, ",", ",,")
}
