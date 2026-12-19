package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SortChrootMounts returns a copy of mounts sorted by Destination path.
func SortChrootMounts(mounts []ChrootMount, reverse bool) []ChrootMount {
	out := make([]ChrootMount, len(mounts))
	copy(out, mounts)
	sort.Slice(out, func(i, j int) bool {
		if reverse {
			return out[i].Destination > out[j].Destination
		}
		return out[i].Destination < out[j].Destination
	})
	return out
}

// ChrootMountArgs builds the mount command arguments for m at target.
func ChrootMountArgs(m ChrootMount, target string) []string {
	switch m.Type {
	case "bind":
		return []string{"--bind", m.Source, target}
	case "rbind":
		return []string{"--rbind", m.Source, target}
	default:
		return []string{"-t", m.Type, m.Source, target}
	}
}

// ParseProcMounts parses /proc/mounts content and returns a set of mounted target paths.
func ParseProcMounts(content string) map[string]bool {
	mounts := make(map[string]bool)
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		target := strings.ReplaceAll(fields[1], `\040`, " ")
		mounts[target] = true
	}
	return mounts
}

// MountChroot mounts chroot virtual filesystems under rootDir in ascending path order.
func MountChroot(ctx context.Context, runner CommandRunner, rootDir string, mounts []ChrootMount, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}

	for _, m := range SortChrootMounts(mounts, false) {
		target := filepath.Join(rootDir, m.Destination)
		if err := os.MkdirAll(target, 0o755); err != nil {
			return fmt.Errorf("create chroot mountpoint %s: %w", target, err)
		}
		args := ChrootMountArgs(m, target)
		logf(log, "Mounting chroot fs: mount %s\n", strings.Join(args, " "))
		if _, err := runner.Run(ctx, CmdSpec{Name: "mount", Args: args}); err != nil {
			return fmt.Errorf("mount chroot %s -> %s: %w", m.Source, target, err)
		}
	}
	return nil
}

// UnmountChroot terminates lingering chroot processes (best-effort fuser -k) and unmounts
// virtual filesystems under rootDir in reverse order with retries.
func UnmountChroot(ctx context.Context, runner CommandRunner, rootDir string, mounts []ChrootMount, procMountsPath string, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	if procMountsPath == "" {
		procMountsPath = "/proc/mounts"
	}

	// Best-effort kill processes holding open handles inside the chroot (e.g. gpg-agent).
	_, _ = runner.Run(ctx, CmdSpec{Name: "fuser", Args: []string{"-k", rootDir}})

	var mounted map[string]bool
	if data, err := os.ReadFile(procMountsPath); err == nil {
		mounted = ParseProcMounts(string(data))
	}

	var errs []error
	for _, m := range SortChrootMounts(mounts, true) {
		target := filepath.Join(rootDir, m.Destination)
		if mounted != nil {
			if !mounted[target] {
				if canon, err := filepath.EvalSymlinks(target); err == nil && canon != "" && mounted[canon] {
					target = canon
				} else {
					continue
				}
			}
		} else if canon, err := filepath.EvalSymlinks(target); err == nil && canon != "" {
			target = canon
		}

		var lastErr error
		for attempt := 0; attempt < 3; attempt++ {
			logf(log, "Unmounting chroot fs %s\n", target)
			if _, err := runner.Run(ctx, CmdSpec{Name: "umount", Args: []string{target}}); err != nil {
				lastErr = err
				if attempt < 2 {
					_, _ = runner.Run(ctx, CmdSpec{Name: "fuser", Args: []string{"-k", rootDir}})
				}
				continue
			}
			lastErr = nil
			break
		}
		if lastErr != nil {
			errs = append(errs, fmt.Errorf("umount %s: %w", target, lastErr))
		}
	}

	return errors.Join(errs...)
}

// SetupChrootResolvConf temporarily replaces <rootDir>/etc/resolv.conf with host DNS settings
// and returns a cleanup function that restores the original file or symlink.
func SetupChrootResolvConf(rootDir string, log io.Writer) (func() error, error) {
	etcDir := filepath.Join(rootDir, "etc")
	if err := os.MkdirAll(etcDir, 0o755); err != nil {
		return nil, err
	}

	target := filepath.Join(etcDir, "resolv.conf")
	backup := filepath.Join(etcDir, ".resolv.conf.imgbuild.bak")

	hadOriginal := false
	if _, err := os.Lstat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return nil, fmt.Errorf("backup %s: %w", target, err)
		}
		hadOriginal = true
	}

	content, err := os.ReadFile("/etc/resolv.conf")
	if err != nil || len(bytesTrimSpace(content)) == 0 {
		content = []byte("nameserver 1.1.1.1\nnameserver 8.8.8.8\n")
	}

	logf(log, "Configuring temporary %s for chroot networking\n", target)
	if err := os.WriteFile(target, content, 0o644); err != nil {
		if hadOriginal {
			_ = os.Rename(backup, target)
		}
		return nil, fmt.Errorf("write %s: %w", target, err)
	}

	cleanup := func() error {
		_ = os.Remove(target)
		if hadOriginal {
			return os.Rename(backup, target)
		}
		return nil
	}
	return cleanup, nil
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
