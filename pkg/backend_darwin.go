//go:build darwin

package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"

	"github.com/Code-Hex/vz/v3"
)

// DarwinBackend customizes Linux disk images on macOS using a self-contained
// ephemeral Linux microVM powered by Apple Virtualization.framework.
type DarwinBackend struct {
	// CPUs sets the vCPU count for the microVM (defaults to 2-4 based on host cores).
	CPUs uint
	// MemoryBytes sets the microVM RAM size in bytes (defaults to 2 GiB).
	MemoryBytes uint64
	// KernelPath optionally overrides the embedded Linux kernel path.
	KernelPath string
	// InitramfsPath optionally overrides the embedded Linux initramfs path.
	InitramfsPath string
}

func defaultBackend() Backend {
	return &DarwinBackend{}
}

func resolvePlatformBackend(name string) (Backend, error) {
	switch name {
	case "", "vm":
		return defaultBackend(), nil
	case "native":
		return nil, errors.New("-backend=native is only supported on Linux; use -backend=vm or omit -backend on macOS")
	default:
		return nil, fmt.Errorf("unsupported backend %q on darwin (supported: vm)", name)
	}
}

// Preflight verifies host architecture support and VM kernel/initramfs override paths
// before downloading or modifying any disk image.
func (b *DarwinBackend) Preflight(_ context.Context, _ *Config, opts BuildOptions) error {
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
	return validateVMOverridePaths(kernelPath, initramfsPath)
}

// Customize boots an ephemeral Linux microVM with imagePath attached as /dev/vda,
// shares staged provisioning files via VirtioFS, streams live console output,
// and waits for clean guest shutdown.
func (b *DarwinBackend) Customize(ctx context.Context, cfg *Config, imagePath string, opts BuildOptions) error {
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

	sess, err := prepareVMSession(cfg, imagePath, opts)
	if err != nil {
		return err
	}
	defer sess.Cleanup()

	logf(opts.Stdout, "Booting ephemeral Linux microVM (%s) for %s\n", runtime.GOARCH, imagePath)
	if err := b.runMicroVM(ctx, kernelPath, initramfsPath, imagePath, sess.StageDir, sess.SourceDir, opts.Stdout); err != nil {
		return err
	}

	return verifyGuestStatus(sess.StageDir)
}

func (b *DarwinBackend) runMicroVM(ctx context.Context, kernelPath, initramfsPath, imagePath, stageDir, sourceDir string, stdout io.Writer) error {
	bootLoader, err := vz.NewLinuxBootLoader(
		kernelPath,
		vz.WithInitrd(initramfsPath),
		vz.WithCommandLine("console=hvc0 rdinit=/init quiet loglevel=3"),
	)
	if err != nil {
		return fmt.Errorf("create Linux boot loader: %w", err)
	}

	cpus := defaultVMCPUs(b.CPUs)
	mem := defaultVMMemory(b.MemoryBytes)

	vmCfg, err := vz.NewVirtualMachineConfiguration(bootLoader, cpus, mem)
	if err != nil {
		return fmt.Errorf("create VM configuration: %w", err)
	}

	// Entropy device for fast boot and cryptographic operations inside chroot (e.g. pacman-key/apt).
	entropy, err := vz.NewVirtioEntropyDeviceConfiguration()
	if err != nil {
		return fmt.Errorf("create entropy device: %w", err)
	}
	vmCfg.SetEntropyDevicesVirtualMachineConfiguration([]*vz.VirtioEntropyDeviceConfiguration{entropy})

	// Serial console streaming guest stdout/stderr live to host stdout.
	consoleR, consoleW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create console pipe: %w", err)
	}
	defer consoleR.Close()

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create serial input pipe: %w", err)
	}
	defer stdinR.Close()
	defer stdinW.Close()

	serialAttachment, err := vz.NewFileHandleSerialPortAttachment(stdinR, consoleW)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create serial attachment: %w", err)
	}
	serialCfg, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(serialAttachment)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create serial console: %w", err)
	}
	vmCfg.SetSerialPortsVirtualMachineConfiguration([]*vz.VirtioConsoleDeviceSerialPortConfiguration{serialCfg})

	// Attach target raw disk image directly as /dev/vda.
	diskAttachment, err := vz.NewDiskImageStorageDeviceAttachment(imagePath, false)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("attach disk image %s: %w", imagePath, err)
	}
	blkCfg, err := vz.NewVirtioBlockDeviceConfiguration(diskAttachment)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create VirtIO block device: %w", err)
	}
	vmCfg.SetStorageDevicesVirtualMachineConfiguration([]vz.StorageDeviceConfiguration{blkCfg})

	// Attach NAT network for outbound package installs / downloads inside chroot.
	natAttachment, err := vz.NewNATNetworkDeviceAttachment()
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create NAT network attachment: %w", err)
	}
	netCfg, err := vz.NewVirtioNetworkDeviceConfiguration(natAttachment)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create VirtIO network device: %w", err)
	}
	if mac, err := vz.NewRandomLocallyAdministeredMACAddress(); err == nil {
		netCfg.SetMACAddress(mac)
	}
	vmCfg.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{netCfg})

	// Share isolated staging directory via VirtioFS ("host").
	hostDir, err := vz.NewSharedDirectory(stageDir, false)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create shared directory: %w", err)
	}
	hostShare, err := vz.NewSingleDirectoryShare(hostDir)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create directory share: %w", err)
	}
	hostFS, err := vz.NewVirtioFileSystemDeviceConfiguration("host")
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create VirtioFS device: %w", err)
	}
	hostFS.SetDirectoryShare(hostShare)
	fsDevices := []vz.DirectorySharingDeviceConfiguration{hostFS}

	// For image.method="new", expose the isolated read-only rootfs archive directory at /mnt/source.
	if sourceDir != "" {
		srcShared, err := vz.NewSharedDirectory(sourceDir, true)
		if err != nil {
			_ = consoleW.Close()
			return fmt.Errorf("create source shared directory: %w", err)
		}
		srcShare, err := vz.NewSingleDirectoryShare(srcShared)
		if err != nil {
			_ = consoleW.Close()
			return fmt.Errorf("create source directory share: %w", err)
		}
		srcFS, err := vz.NewVirtioFileSystemDeviceConfiguration("source")
		if err != nil {
			_ = consoleW.Close()
			return fmt.Errorf("create source VirtioFS device: %w", err)
		}
		srcFS.SetDirectoryShare(srcShare)
		fsDevices = append(fsDevices, srcFS)
	}

	// On Apple Silicon, share Rosetta 2 for fast x86_64 Linux binary translation when installed.
	if runtime.GOARCH == "arm64" && vz.LinuxRosettaDirectoryShareAvailability() == vz.LinuxRosettaAvailabilityInstalled {
		if rosettaShare, rErr := vz.NewLinuxRosettaDirectoryShare(); rErr == nil {
			if rosettaFS, fErr := vz.NewVirtioFileSystemDeviceConfiguration("rosetta"); fErr == nil {
				rosettaFS.SetDirectoryShare(rosettaShare)
				fsDevices = append(fsDevices, rosettaFS)
			}
		}
	}
	vmCfg.SetDirectorySharingDevicesVirtualMachineConfiguration(fsDevices)

	if ok, err := vmCfg.Validate(); !ok || err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("invalid VM configuration (ensure binary is codesigned with com.apple.security.virtualization): %w", err)
	}

	vm, err := vz.NewVirtualMachine(vmCfg)
	if err != nil {
		_ = consoleW.Close()
		return fmt.Errorf("create virtual machine: %w", err)
	}

	var consoleWG sync.WaitGroup
	consoleWG.Go(func() {
		if stdout != nil {
			_, _ = io.Copy(stdout, consoleR)
		} else {
			_, _ = io.Copy(io.Discard, consoleR)
		}
	})

	if err := vm.Start(); err != nil {
		_ = consoleW.Close()
		consoleWG.Wait()
		return fmt.Errorf("start virtual machine: %w", err)
	}

	var vmErr error
	stateCh := vm.StateChangedNotify()
	for {
		select {
		case <-ctx.Done():
			if vm.CanRequestStop() {
				_, _ = vm.RequestStop()
			}
			if vm.CanStop() {
				_ = vm.Stop()
			}
			vmErr = ctx.Err()
			goto done
		case st := <-stateCh:
			switch st {
			case vz.VirtualMachineStateStopped:
				goto done
			case vz.VirtualMachineStateError:
				vmErr = errors.New("microVM entered error state")
				goto done
			}
		}
	}

done:
	// Close both ends of the serial pipe because Virtualization.framework's
	// NSFileHandle retains a duplicated fd until Objective-C ARC releases the VM.
	_ = consoleW.Close()
	_ = consoleR.Close()
	consoleWG.Wait()
	return vmErr
}
