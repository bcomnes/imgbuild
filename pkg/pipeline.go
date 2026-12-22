package imgbuild

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

// LinuxPipelineOptions configures the shared Linux customization pipeline used by
// both the native Linux backend (with loopback devices) and the microVM guest
// (operating directly on /dev/vda).
type LinuxPipelineOptions struct {
	// ImagePath is the raw image file path on Linux native mode (empty when using DirectDevice).
	ImagePath string
	// DirectDevice, when non-empty, operates directly on an existing kernel block device (e.g. /dev/vda)
	// instead of attaching ImagePath with losetup.
	DirectDevice string
	// SourceArchivePath is the rootfs archive path used when cfg.Image.Method == "new".
	SourceArchivePath string
	// GrowApplied reports whether the host grew the raw image before booting the microVM
	// so DirectDevice mode knows to expand the configured partition and filesystem.
	GrowApplied bool
	// CacheDir is the root cache directory used for materializing embedded QEMU binaries.
	CacheDir string
	// NoQemu disables cross-arch emulation setup.
	NoQemu bool
	// Color optionally overrides automatic ANSI color detection for step logs.
	Color *bool
	// EmulationProvider optionally provides embedded static QEMU binaries.
	EmulationProvider EmulationProvider
	// Runner executes external OS commands.
	Runner CommandRunner
	// Stdout receives logs and live provisioner output.
	Stdout io.Writer
	// Stderr receives provisioner stderr output.
	Stderr io.Writer

	hostArch       string
	binfmtDir      string
	procMountsPath string
}

// RunLinuxPipeline executes the ordered resize, block-device attach, mount, chroot,
// emulation, provisioning, and LIFO teardown steps on a Linux kernel.
func RunLinuxPipeline(ctx context.Context, cfg *Config, opts LinuxPipelineOptions) error {
	runner := opts.Runner
	if runner == nil {
		runner = OSCommandRunner{}
	}
	hostArch := opts.hostArch
	if hostArch == "" {
		hostArch = runtime.GOARCH
	}

	expandIndex, err := FindExpandablePartition(cfg.Image.Partitions)
	if err != nil {
		return err
	}

	var (
		dev             BlockDevice
		rootDir         string
		removeRootDir   bool
		mountedParts    []string
		resolvCleanup   func() error
		emulCleanup     func() error
		didExpandPart   bool
		isGPT           bool
		probePartNumber = firstPartitionIndex(cfg.Image.Partitions)
	)

	var steps []Step

	// Step 1: Partition new image, OR optionally grow and expand an existing image.
	if cfg.Image.Method == "new" {
		steps = append(steps, Step{
			Name: "Partition disk image",
			Run: func(ctx context.Context) error {
				target := opts.ImagePath
				if opts.DirectDevice != "" {
					target = opts.DirectDevice
				}
				if err := PartitionDisk(ctx, runner, target, cfg.Image.PartitionTable, cfg.Image.Partitions, opts.Stdout); err != nil {
					return err
				}
				if opts.DirectDevice != "" {
					_, _ = runner.Run(ctx, CmdSpec{Name: "partprobe", Args: []string{opts.DirectDevice}})
				}
				return nil
			},
		})
	} else if cfg.Image.SizeBytes > 0 && opts.DirectDevice == "" {
		steps = append(steps, Step{
			Name: "Resize image and partition",
			Run: func(ctx context.Context) error {
				grew, err := GrowImageFile(opts.ImagePath, cfg.Image.SizeBytes, opts.Stdout)
				if err != nil {
					return err
				}
				if expandIndex > 0 && grew {
					isGPT, err = IsGPTImage(opts.ImagePath)
					if err != nil {
						return err
					}
					if err := ExpandPartition(ctx, runner, opts.ImagePath, expandIndex, isGPT, opts.Stdout); err != nil {
						return err
					}
					didExpandPart = true
				}
				return nil
			},
		})
	} else if expandIndex > 0 && opts.DirectDevice != "" && opts.GrowApplied {
		steps = append(steps, Step{
			Name: "Expand partition on block device",
			Run: func(ctx context.Context) error {
				var err error
				isGPT, err = IsGPTImage(opts.DirectDevice)
				if err != nil {
					return err
				}
				if err := ExpandPartition(ctx, runner, opts.DirectDevice, expandIndex, isGPT, opts.Stdout); err != nil {
					return err
				}
				// Re-read partition table on /dev/vda after parted updates it.
				_, _ = runner.Run(ctx, CmdSpec{Name: "partprobe", Args: []string{opts.DirectDevice}})
				didExpandPart = true
				return nil
			},
		})
	}

	// Step 2: Attach block device (loopback on Linux host, or direct /dev/vda in microVM).
	steps = append(steps, Step{
		Name: "Attach block device",
		Run: func(ctx context.Context) error {
			if opts.DirectDevice != "" {
				dev = &DirectBlockDevice{Path: opts.DirectDevice}
				return nil
			}
			var err error
			dev, err = AttachLoopback(ctx, runner, opts.ImagePath, probePartNumber, opts.Stdout)
			return err
		},
		Cleanup: func() error {
			if dev == nil {
				return nil
			}
			return dev.Detach(context.Background())
		},
	})

	// Step 3: Format partitions for new images, OR resize expanded ext filesystem for existing images.
	if cfg.Image.Method == "new" {
		steps = append(steps, Step{
			Name: "Format partitions",
			Run: func(ctx context.Context) error {
				return FormatPartitions(ctx, runner, dev, cfg.Image.Partitions, opts.Stdout)
			},
		})
	} else if expandIndex > 0 {
		steps = append(steps, Step{
			Name: "Resize expanded filesystem",
			Run: func(ctx context.Context) error {
				if !didExpandPart {
					return nil
				}
				return ResizeExtFilesystem(ctx, runner, dev.PartitionPath(expandIndex), opts.Stdout)
			},
		})
	}

	// Step 4: Mount image partitions.
	steps = append(steps, Step{
		Name: "Mount image partitions",
		Run: func(ctx context.Context) error {
			if cfg.Image.MountPath != "" {
				rootDir = cfg.Image.MountPath
			} else {
				tmp, err := os.MkdirTemp("", "imgbuild-mnt-*")
				if err != nil {
					return fmt.Errorf("create temp mount dir: %w", err)
				}
				rootDir = tmp
				removeRootDir = true
			}
			var err error
			mountedParts, err = MountPartitions(ctx, runner, dev, cfg.Image.Partitions, rootDir, opts.Stdout)
			return err
		},
		Cleanup: func() error {
			rmRoot := ""
			if removeRootDir {
				rmRoot = rootDir
			}
			return UnmountPartitions(context.Background(), runner, mountedParts, rmRoot, opts.Stdout)
		},
	})

	// Step 4b: Populate mounted filesystem from rootfs archive when building a new image.
	if cfg.Image.Method == "new" {
		steps = append(steps, Step{
			Name: "Unpack rootfs archive",
			Run: func(ctx context.Context) error {
				return UnpackRootfs(ctx, runner, opts.SourceArchivePath, rootDir, cfg.Source.UnarchiveCmd, opts.Stdout)
			},
		})
	}

	// Step 5: Optional pre-chroot host setup commands.
	if len(cfg.HostSetup) > 0 {
		steps = append(steps, Step{
			Name: "Run host setup commands",
			Run: func(ctx context.Context) error {
				imgRef := opts.ImagePath
				if imgRef == "" {
					imgRef = opts.DirectDevice
				}
				return RunHostSetup(ctx, runner, cfg.HostSetup, rootDir, imgRef, opts.Stdout)
			},
		})
	}

	// Step 6: Mount chroot virtual filesystems.
	steps = append(steps, Step{
		Name: "Mount chroot virtual filesystems",
		Run: func(ctx context.Context) error {
			return MountChroot(ctx, runner, rootDir, cfg.Chroot.Mounts, opts.Stdout)
		},
		Cleanup: func() error {
			return UnmountChroot(context.Background(), runner, rootDir, cfg.Chroot.Mounts, opts.procMountsPath, opts.Stdout)
		},
	})

	// Step 7: Optional temporary resolv.conf for chroot networking.
	if cfg.Chroot.ResolvConf {
		steps = append(steps, Step{
			Name: "Configure chroot resolv.conf",
			Run: func(ctx context.Context) error {
				var err error
				resolvCleanup, err = SetupChrootResolvConf(rootDir, opts.Stdout)
				return err
			},
			Cleanup: func() error {
				if resolvCleanup != nil {
					return resolvCleanup()
				}
				return nil
			},
		})
	}

	// Step 8: Detect architecture and configure cross-arch emulation if needed.
	qemuCfg := cfg.Qemu
	if opts.NoQemu {
		qemuCfg.Disabled = true
	}
	steps = append(steps, Step{
		Name: "Configure architecture emulation",
		Run: func(ctx context.Context) error {
			var err error
			emulCleanup, err = SetupEmulation(ctx, qemuCfg, rootDir, hostArch, opts.binfmtDir, opts.CacheDir, opts.EmulationProvider, opts.Stdout)
			return err
		},
		Cleanup: func() error {
			if emulCleanup != nil {
				return emulCleanup()
			}
			return nil
		},
	})

	// Step 9: Run provisioning steps inside chroot.
	if len(cfg.Provision) > 0 {
		steps = append(steps, Step{
			Name: "Run chroot provisioners",
			Run: func(ctx context.Context) error {
				return RunProvision(ctx, runner, cfg.Provision, cfg.BaseDir, rootDir, cfg.Chroot.Env, opts.Stdout, opts.Stderr)
			},
		})
	}

	style := termstyle.Detect(opts.Stdout)
	if opts.Color != nil {
		style = termstyle.New(*opts.Color)
	}
	return runSteps(ctx, opts.Stdout, style, steps)
}

func firstPartitionIndex(partitions []Partition) int {
	best := 1
	for i, p := range partitions {
		if i == 0 || p.Index < best {
			best = p.Index
		}
	}
	return best
}
