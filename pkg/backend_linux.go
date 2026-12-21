//go:build linux

package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/bcomnes/imgbuild/pkg/qemuassets"
)

// LinuxBackend customizes disk images natively on Linux using losetup, mount, and chroot.
type LinuxBackend struct {
	// SkipRootCheck disables the root privilege check (used in unit tests).
	SkipRootCheck bool
	// EmulationProvider optionally supplies embedded static QEMU binaries.
	EmulationProvider EmulationProvider
}

func defaultBackend() Backend {
	return &LinuxBackend{
		EmulationProvider: defaultLinuxEmulationProvider,
	}
}

func resolvePlatformBackend(name string) (Backend, error) {
	switch name {
	case "", "native":
		return defaultBackend(), nil
	case "vm":
		return &LinuxVMBackend{}, nil
	default:
		return nil, fmt.Errorf("unsupported backend %q on linux (supported: native, vm)", name)
	}
}

func defaultLinuxEmulationProvider(targetArch, cacheDir string) (string, error) {
	gz, ok := qemuassets.Embedded(targetArch)
	if !ok {
		return "", fmt.Errorf("no embedded QEMU binary for %s", targetArch)
	}
	return qemuassets.Materialize(targetArch, cacheDir, gz)
}

// Preflight validates root privileges, VM-flag compatibility, and required host tools
// before downloading or modifying any disk image.
func (b *LinuxBackend) Preflight(_ context.Context, cfg *Config, opts BuildOptions) error {
	if opts.VMKernel != "" || opts.VMInitramfs != "" {
		return errors.New("-vm-kernel and -vm-initramfs cannot be used with -backend=native")
	}
	if !b.SkipRootCheck && os.Geteuid() != 0 {
		return errors.New("native Linux image customization requires root privileges (re-run with sudo or use -backend=vm)")
	}
	runner := opts.Runner
	if runner == nil {
		runner = OSCommandRunner{}
	}
	return checkLinuxHostTools(runner, cfg)
}

// Customize executes the Linux customization pipeline natively on imagePath.
func (b *LinuxBackend) Customize(ctx context.Context, cfg *Config, imagePath string, opts BuildOptions) error {
	if err := b.Preflight(ctx, cfg, opts); err != nil {
		return err
	}

	runner := opts.Runner
	if runner == nil {
		runner = OSCommandRunner{}
	}

	cacheDir, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return err
	}

	provider := b.EmulationProvider
	if provider == nil {
		provider = defaultLinuxEmulationProvider
	}

	return RunLinuxPipeline(ctx, cfg, LinuxPipelineOptions{
		ImagePath:         imagePath,
		SourceArchivePath: opts.SourceArchivePath,
		CacheDir:          cacheDir,
		NoQemu:            opts.NoQemu,
		EmulationProvider: provider,
		Runner:            runner,
		Stdout:            opts.Stdout,
		Stderr:            opts.Stderr,
	})
}

func checkLinuxHostTools(runner CommandRunner, cfg *Config) error {
	required := []string{"losetup", "mount", "umount", "chroot"}
	if cfg.Image.Method == "new" {
		required = append(required, "sgdisk")
		if cfg.Image.PartitionTable == "" || cfg.Image.PartitionTable == "dos" {
			required = append(required, "sfdisk")
		}
		for _, p := range cfg.Image.Partitions {
			if p.Filesystem != "" {
				required = append(required, "mkfs."+p.Filesystem)
			}
		}
	} else if expandIdx, _ := FindExpandablePartition(cfg.Image.Partitions); expandIdx > 0 {
		required = append(required, "parted", "e2fsck", "resize2fs")
	}
	for _, bin := range required {
		if _, err := runner.LookPath(bin); err != nil {
			return fmt.Errorf("required Linux tool %q not found in PATH: %w", bin, err)
		}
	}
	return nil
}
