//go:build linux

package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// LinuxBackend customizes disk images natively on Linux using losetup, mount, and chroot.
type LinuxBackend struct {
	// SkipRootCheck disables the root privilege check (used in unit tests).
	SkipRootCheck bool
	// EmulationProvider optionally supplies embedded static QEMU binaries.
	EmulationProvider EmulationProvider
}

func defaultBackend() Backend {
	return &LinuxBackend{}
}

// Customize executes the Linux customization pipeline natively on imagePath.
func (b *LinuxBackend) Customize(ctx context.Context, cfg *Config, imagePath string, opts BuildOptions) error {
	if !b.SkipRootCheck && os.Geteuid() != 0 {
		return errors.New("native Linux image customization requires root privileges (re-run with sudo)")
	}

	runner := opts.Runner
	if runner == nil {
		runner = OSCommandRunner{}
	}

	if err := checkLinuxHostTools(runner, cfg); err != nil {
		return err
	}

	cacheDir, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return err
	}

	return RunLinuxPipeline(ctx, cfg, LinuxPipelineOptions{
		ImagePath:         imagePath,
		CacheDir:          cacheDir,
		NoQemu:            opts.NoQemu,
		EmulationProvider: b.EmulationProvider,
		Runner:            runner,
		Stdout:            opts.Stdout,
		Stderr:            opts.Stderr,
	})
}

func checkLinuxHostTools(runner CommandRunner, cfg *Config) error {
	required := []string{"losetup", "mount", "umount", "chroot"}
	if expandIdx, _ := FindExpandablePartition(cfg.Image.Partitions); expandIdx > 0 {
		required = append(required, "parted", "e2fsck", "resize2fs")
	}
	for _, bin := range required {
		if _, err := runner.LookPath(bin); err != nil {
			return fmt.Errorf("required Linux tool %q not found in PATH: %w", bin, err)
		}
	}
	return nil
}
