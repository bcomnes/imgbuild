package imgbuild

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// BinfmtEntry represents a parsed kernel /proc/sys/fs/binfmt_misc entry.
type BinfmtEntry struct {
	// Name is the binfmt_misc entry filename.
	Name string
	// Enabled reports whether the entry is enabled.
	Enabled bool
	// Interpreter is the configured interpreter binary path.
	Interpreter string
	// Flags holds the raw flags string (e.g. "OCF" or "F").
	Flags string
}

// HasFixBinary reports whether the kernel F (fix-binary) flag is set.
// When true, the kernel opens the interpreter at registration time, so the binary
// does not need to be copied into the chroot.
func (e BinfmtEntry) HasFixBinary() bool {
	return strings.Contains(e.Flags, "F")
}

// ParseBinfmtEntry parses the contents of a /proc/sys/fs/binfmt_misc/<name> file.
func ParseBinfmtEntry(name, content string) BinfmtEntry {
	entry := BinfmtEntry{Name: name}
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "enabled":
			entry.Enabled = true
		case strings.HasPrefix(line, "interpreter "):
			entry.Interpreter = strings.TrimSpace(strings.TrimPrefix(line, "interpreter "))
		case strings.HasPrefix(line, "flags:"):
			entry.Flags = strings.TrimSpace(strings.TrimPrefix(line, "flags:"))
		}
	}
	return entry
}

// DetectRootfsArch detects the Go architecture name ("amd64", "arm64", "arm", "riscv64")
// of the mounted Linux root filesystem by inspecting ELF headers inside rootDir.
func DetectRootfsArch(rootDir string) (string, error) {
	candidates := []string{"/bin/sh", "/usr/bin/env", "/bin/busybox", "/sbin/init"}
	var errs []error
	for _, rel := range candidates {
		resolved, err := resolveInRoot(rootDir, rel)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		arch, err := detectELFArch(resolved)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			continue
		}
		return arch, nil
	}
	return "", fmt.Errorf("detect rootfs architecture in %s: %w", rootDir, errors.Join(errs...))
}

func detectELFArch(path string) (string, error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	switch f.Machine {
	case elf.EM_X86_64:
		return "amd64", nil
	case elf.EM_AARCH64:
		return "arm64", nil
	case elf.EM_ARM:
		return "arm", nil
	case elf.EM_RISCV:
		return "riscv64", nil
	default:
		return "", fmt.Errorf("unsupported ELF machine %s", f.Machine)
	}
}

// resolveInRoot resolves symlinks inside rootDir so absolute symlinks (like /bin/sh -> /usr/bin/dash)
// stay confined to rootDir instead of pointing at the host OS.
func resolveInRoot(rootDir, guestPath string) (string, error) {
	cur := filepath.Clean("/" + guestPath)
	for range 16 {
		hostPath := filepath.Join(rootDir, cur)
		info, err := os.Lstat(hostPath)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return hostPath, nil
		}
		linkTarget, err := os.Readlink(hostPath)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(linkTarget) {
			cur = filepath.Clean(linkTarget)
		} else {
			cur = filepath.Clean(filepath.Join(filepath.Dir(cur), linkTarget))
		}
	}
	return "", fmt.Errorf("too many symlinks resolving %s", guestPath)
}

// BinfmtRegistrationSpec returns the Linux /proc/sys/fs/binfmt_misc/register string
// (with the :F fix-binary flag) for executing targetArch ELF binaries via interpreterPath.
func BinfmtRegistrationSpec(targetArch, interpreterPath string) (string, error) {
	switch targetArch {
	case "arm64":
		return fmt.Sprintf(`:qemu-aarch64:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\xb7\x00:\xff\xff\xff\xff\xff\xff\xff\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:%s:F`, interpreterPath), nil
	case "arm":
		return fmt.Sprintf(`:qemu-arm:M::\x7fELF\x01\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x28\x00:\xff\xff\xff\xff\xff\xff\xff\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:%s:F`, interpreterPath), nil
	case "amd64":
		return fmt.Sprintf(`:qemu-x86_64:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00:\xff\xff\xff\xff\xff\xfe\xfe\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:%s:F`, interpreterPath), nil
	default:
		return "", fmt.Errorf("unsupported binfmt target architecture %q", targetArch)
	}
}

// ReadBinfmtEntries reads all registered entries from binfmtDir (default /proc/sys/fs/binfmt_misc).
func ReadBinfmtEntries(binfmtDir string) ([]BinfmtEntry, error) {
	if binfmtDir == "" {
		binfmtDir = "/proc/sys/fs/binfmt_misc"
	}
	files, err := os.ReadDir(binfmtDir)
	if err != nil {
		return nil, err
	}
	var entries []BinfmtEntry
	for _, f := range files {
		if f.Name() == "register" || f.Name() == "status" || f.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(binfmtDir, f.Name()))
		if err != nil {
			continue
		}
		entries = append(entries, ParseBinfmtEntry(f.Name(), string(data)))
	}
	return entries, nil
}

// FindBinfmtEntry finds an enabled binfmt_misc entry matching either binaryPath (via os.SameFile)
// or well-known interpreter names for targetArch (including rosetta for amd64).
func FindBinfmtEntry(binfmtDir, targetArch, binaryPath string) (BinfmtEntry, bool, error) {
	entries, err := ReadBinfmtEntries(binfmtDir)
	if err != nil {
		return BinfmtEntry{}, false, err
	}

	var wantStat os.FileInfo
	if binaryPath != "" {
		wantStat, _ = os.Stat(binaryPath)
	}

	// First pass: exact binary match via os.SameFile.
	if wantStat != nil {
		for _, e := range entries {
			if !e.Enabled || e.Interpreter == "" {
				continue
			}
			if st, err := os.Stat(e.Interpreter); err == nil && os.SameFile(st, wantStat) {
				return e, true, nil
			}
		}
	}

	// Second pass: match by architecture naming conventions (preferring F-flag entries).
	var fallback BinfmtEntry
	hasFallback := false
	for _, e := range entries {
		if !e.Enabled {
			continue
		}
		if matchesArchBinfmt(e, targetArch) {
			if e.HasFixBinary() {
				return e, true, nil
			}
			if !hasFallback {
				fallback = e
				hasFallback = true
			}
		}
	}

	return fallback, hasFallback, nil
}

func matchesArchBinfmt(e BinfmtEntry, targetArch string) bool {
	name := strings.ToLower(e.Name)
	interp := strings.ToLower(filepath.Base(e.Interpreter))
	switch targetArch {
	case "arm64":
		return strings.Contains(name, "aarch64") || strings.Contains(interp, "aarch64")
	case "arm":
		return (strings.Contains(name, "arm") && !strings.Contains(name, "arm64") && !strings.Contains(name, "aarch64")) ||
			(strings.Contains(interp, "qemu-arm") && !strings.Contains(interp, "aarch64"))
	case "amd64":
		return strings.Contains(name, "x86_64") || strings.Contains(name, "rosetta") ||
			strings.Contains(interp, "x86_64") || strings.Contains(interp, "rosetta")
	default:
		return false
	}
}

// RegisterBinfmt writes a binfmt_misc registration spec to <binfmtDir>/register,
// mounting the binfmt_misc filesystem automatically if needed on Linux hosts.
func RegisterBinfmt(binfmtDir, targetArch, interpreterPath string) error {
	return RegisterBinfmtContext(context.Background(), binfmtDir, targetArch, interpreterPath)
}

// RegisterBinfmtContext writes a binfmt_misc registration spec to <binfmtDir>/register,
// honoring ctx if mounting binfmt_misc is required on Linux hosts.
func RegisterBinfmtContext(ctx context.Context, binfmtDir, targetArch, interpreterPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if binfmtDir == "" {
		binfmtDir = "/proc/sys/fs/binfmt_misc"
	}
	registerPath := filepath.Join(binfmtDir, "register")
	if binfmtDir == "/proc/sys/fs/binfmt_misc" {
		if _, err := os.Stat(registerPath); os.IsNotExist(err) {
			_ = exec.CommandContext(ctx, "mount", "-t", "binfmt_misc", "binfmt_misc", binfmtDir).Run()
		}
	}
	spec, err := BinfmtRegistrationSpec(targetArch, interpreterPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(registerPath, []byte(spec), 0o200); err != nil {
		return fmt.Errorf("register binfmt_misc for %s: %w", targetArch, err)
	}
	return nil
}

// EmulationProvider resolves or materializes a static QEMU user-mode binary for targetArch
// (such as "arm64", "arm", or "amd64") inside cacheDir, returning its host filesystem path.
// It is consumed by SetupEmulation and LinuxBackend when no host qemu-*-static binary is installed.
type EmulationProvider func(targetArch, cacheDir string) (string, error)

// SetupEmulation inspects rootDir's architecture and ensures cross-arch execution works
// inside chroot, returning an optional cleanup function if a QEMU binary was copied into rootDir.
func SetupEmulation(
	ctx context.Context,
	cfg QemuConfig,
	rootDir, hostArch, binfmtDir, cacheDir string,
	provider EmulationProvider,
	log io.Writer,
) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Disabled {
		logf(log, "Emulation setup disabled; running chroot commands natively\n")
		return nil, nil
	}
	if binfmtDir == "" {
		binfmtDir = "/proc/sys/fs/binfmt_misc"
	}

	targetArch, err := DetectRootfsArch(rootDir)
	if err != nil {
		if cfg.Binary == "" {
			return nil, err
		}
		logf(log, "warning: could not auto-detect rootfs arch (%v); using explicit qemu.binary %s\n", err, cfg.Binary)
	} else {
		logf(log, "Detected rootfs architecture: %s (host/VM: %s)\n", targetArch, hostArch)
		if targetArch == hostArch && cfg.Binary == "" {
			logf(log, "Architectures match; running natively without emulation\n")
			return nil, nil
		}
	}

	entry, found, readErr := FindBinfmtEntry(binfmtDir, targetArch, cfg.Binary)
	if found {
		logf(log, "Found binfmt_misc entry %q (interpreter=%s, flags=%q)\n", entry.Name, entry.Interpreter, entry.Flags)
		if entry.HasFixBinary() {
			return nil, nil
		}
		src := cfg.Binary
		if src == "" {
			src = entry.Interpreter
		}
		dstRel := cfg.Destination
		if dstRel == "" {
			dstRel = entry.Interpreter
		}
		return copyQemuIntoRoot(rootDir, src, dstRel, log)
	}

	// No existing binfmt_misc registration found; try embedded static QEMU + auto-register (:F).
	if provider != nil && targetArch != "" {
		qemuBin, err := provider(targetArch, cacheDir)
		if err == nil && qemuBin != "" {
			logf(log, "Registering embedded QEMU interpreter %s for %s with binfmt_misc (:F)\n", qemuBin, targetArch)
			if err := RegisterBinfmtContext(ctx, binfmtDir, targetArch, qemuBin); err != nil {
				return nil, fmt.Errorf("auto-register binfmt_misc for %s: %w", targetArch, err)
			}
			return nil, nil
		}
	}

	if readErr != nil {
		return nil, fmt.Errorf("binfmt_misc unavailable at %s (needed for %s on %s): %w", binfmtDir, targetArch, hostArch, readErr)
	}
	return nil, fmt.Errorf("no binfmt_misc handler found for %s under %s; install qemu-user-static or build imgbuild with embedded assets", targetArch, binfmtDir)
}

func copyQemuIntoRoot(rootDir, srcPath, dstRelPath string, log io.Writer) (func() error, error) {
	if srcPath == "" {
		return nil, errors.New("qemu source binary path is empty")
	}
	dstPath := filepath.Join(rootDir, dstRelPath)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return nil, fmt.Errorf("create qemu destination dir: %w", err)
	}
	logf(log, "Copying QEMU binary %s -> %s\n", srcPath, dstPath)
	if err := fsutil.CopyFile(srcPath, dstPath, 0o755); err != nil {
		return nil, fmt.Errorf("copy qemu binary: %w", err)
	}
	cleanup := func() error {
		logf(log, "Removing temporary QEMU binary %s\n", dstPath)
		if err := os.Remove(dstPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return cleanup, nil
}
