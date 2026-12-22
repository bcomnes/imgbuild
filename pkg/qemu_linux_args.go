package imgbuild

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/bcomnes/imgbuild/pkg/qemuassets"
)

type qemuRunConfig struct {
	Arch          string
	CPUs          uint
	MemoryBytes   uint64
	KernelPath    string
	InitramfsPath string
	ImagePath     string
	StageDir      string
	SourceDir     string
	Runner        *qemuassets.SystemBundle
}

// buildQemuInvocation constructs the argv to launch QEMU via its bundled Alpine musl dynamic loader.
func buildQemuInvocation(cfg qemuRunConfig) (exe string, args []string, err error) {
	if cfg.Runner == nil {
		return "", nil, errors.New("QEMU runner bundle is nil")
	}
	if cfg.Runner.LoaderPath == "" || cfg.Runner.QemuPath == "" {
		return "", nil, errors.New("QEMU runner bundle missing loader or binary path")
	}
	if cfg.KernelPath == "" || cfg.InitramfsPath == "" {
		return "", nil, errors.New("VM kernel and initramfs paths are required")
	}
	if cfg.ImagePath == "" || cfg.StageDir == "" {
		return "", nil, errors.New("imagePath and stageDir are required")
	}

	cpus := defaultVMCPUs(cfg.CPUs)
	memMiB := max(defaultVMMemory(cfg.MemoryBytes)/(1024*1024), 256)

	exe = cfg.Runner.LoaderPath
	if cfg.Runner.LibraryPath != "" {
		args = append(args, "--library-path", cfg.Runner.LibraryPath)
	}
	args = append(args, cfg.Runner.QemuPath)
	for _, dir := range cfg.Runner.DataDirs {
		args = append(args, "-L", dir)
	}

	switch cfg.Arch {
	case "amd64":
		args = append(args,
			"-machine", "q35,accel=kvm",
			"-cpu", "host",
		)
	case "arm64":
		args = append(args,
			"-machine", "virt,accel=kvm,gic-version=max",
			"-cpu", "host",
		)
	default:
		return "", nil, fmt.Errorf("unsupported Linux VM architecture %q (supported: amd64, arm64)", cfg.Arch)
	}

	imagePath := cfg.ImagePath
	if !filepath.IsAbs(imagePath) {
		if abs, absErr := filepath.Abs(imagePath); absErr == nil {
			imagePath = abs
		}
	}

	args = append(args,
		"-smp", strconv.FormatUint(uint64(cpus), 10),
		"-m", fmt.Sprintf("%dM", memMiB),
		"-nodefaults",
		"-display", "none",
		"-monitor", "none",
		"-no-reboot",
		"-kernel", cfg.KernelPath,
		"-initrd", cfg.InitramfsPath,
		"-append", "console=hvc0 rdinit=/init quiet loglevel=3 panic=-1 imgbuild.fs=9p",
		// VirtIO serial console streamed over stdout with signal=off so QEMU never traps Ctrl-C.
		"-chardev", "stdio,id=con,signal=off",
		"-device", "virtio-serial-pci,romfile=",
		"-device", "virtconsole,chardev=con",
		// Host entropy for fast boot and chroot crypto operations.
		"-object", "rng-random,id=rng0,filename=/dev/urandom",
		"-device", "virtio-rng-pci,rng=rng0,romfile=",
		// Target raw disk image attached as /dev/vda (writeback works on both tmpfs and ext4).
		"-drive", fmt.Sprintf("file=%s,format=raw,if=none,id=disk0,cache=writeback", formatQemuOptValue(imagePath)),
		"-device", "virtio-blk-pci,drive=disk0,romfile=",
		// Unprivileged user-mode NAT networking via bundled libslirp (no inbound port forwards).
		"-netdev", "user,id=net0",
		"-device", "virtio-net-pci,netdev=net0,romfile=",
		// Private per-build staging share mounted at /mnt/host.
		"-fsdev", fmt.Sprintf("local,id=fs_host,path=%s,security_model=none", formatQemuOptValue(cfg.StageDir)),
		"-device", "virtio-9p-pci,fsdev=fs_host,mount_tag=host,romfile=",
	)

	if cfg.SourceDir != "" {
		args = append(args,
			"-fsdev", fmt.Sprintf("local,id=fs_source,path=%s,security_model=none,readonly=on", formatQemuOptValue(cfg.SourceDir)),
			"-device", "virtio-9p-pci,fsdev=fs_source,mount_tag=source,romfile=",
		)
	}

	return exe, args, nil
}

// checkKVMAccess verifies that path (typically "/dev/kvm") exists and can be opened read/write.
func checkKVMAccess(path string, openFn func(name string, flag int, perm os.FileMode) (*os.File, error)) error {
	path = cmp.Or(path, "/dev/kvm")
	if openFn == nil {
		openFn = os.OpenFile
	}
	f, err := openFn(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.ENOENT) {
			return fmt.Errorf("KVM device %s is not available (%w); ensure hardware virtualization is enabled and the kvm kernel module is loaded, or use the native backend", path, err)
		}
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
			return fmt.Errorf("permission denied opening %s (%w); add your user to the kvm group or grant read/write access to %s, or use the native backend", path, err, path)
		}
		return fmt.Errorf("cannot access KVM device %s: %w", path, err)
	}
	_ = f.Close()
	return nil
}

func formatQemuOptValue(v string) string {
	return strings.ReplaceAll(v, ",", ",,")
}
