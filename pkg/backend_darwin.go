//go:build darwin

package imgbuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/Code-Hex/vz/v3"

	"github.com/bcomnes/imgbuild/pkg/vmassets"
)

const defaultVMMemoryBytes = 2 * 1024 * 1024 * 1024 // 2 GiB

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

// Customize boots an ephemeral Linux microVM with imagePath attached as /dev/vda,
// shares staged provisioning files via VirtioFS, streams live console output,
// and waits for clean guest shutdown.
func (b *DarwinBackend) Customize(ctx context.Context, cfg *Config, imagePath string, opts BuildOptions) error {
	cacheDir, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return err
	}

	kernelPath, initramfsPath, err := b.resolveVMAssets(cacheDir, opts)
	if err != nil {
		return err
	}

	growApplied := false
	if cfg.Image.Method != "new" && cfg.Image.SizeBytes > 0 {
		growApplied, err = GrowImageFile(imagePath, cfg.Image.SizeBytes, opts.Stdout)
		if err != nil {
			return err
		}
	}

	stageDir, err := os.MkdirTemp("", "imgbuild-vm-stage-*")
	if err != nil {
		return fmt.Errorf("create VM staging dir: %w", err)
	}
	defer os.RemoveAll(stageDir)

	var sourceDir, sourceName string
	if cfg.Image.Method == "new" && opts.SourceArchivePath != "" {
		absSource, err := filepath.Abs(opts.SourceArchivePath)
		if err != nil {
			return fmt.Errorf("resolve source archive path: %w", err)
		}
		sourceDir = filepath.Dir(absSource)
		sourceName = filepath.Base(absSource)
	}

	jobPath, err := StageGuestJob(cfg, stageDir, opts.NoQemu, growApplied, sourceName)
	if err != nil {
		return err
	}
	if err := setGuestJobColor(jobPath, ColorEnabled(opts.Stdout)); err != nil {
		return err
	}

	logf(opts.Stdout, "Booting ephemeral Linux microVM (%s) for %s\n", runtime.GOARCH, imagePath)
	if err := b.runMicroVM(ctx, kernelPath, initramfsPath, imagePath, stageDir, sourceDir, opts.Stdout); err != nil {
		return err
	}

	status, err := ReadGuestStatus(stageDir, "status.json")
	if err != nil {
		return fmt.Errorf("microVM exited without reporting status: %w", err)
	}
	if !status.OK {
		return fmt.Errorf("guest customization failed: %s", status.Error)
	}
	return nil
}

func (b *DarwinBackend) resolveVMAssets(cacheDir string, opts BuildOptions) (kernelPath, initramfsPath string, err error) {
	kernelPath = opts.VMKernel
	if kernelPath == "" {
		kernelPath = b.KernelPath
	}
	initramfsPath = opts.VMInitramfs
	if initramfsPath == "" {
		initramfsPath = b.InitramfsPath
	}

	if kernelPath != "" || initramfsPath != "" {
		if kernelPath == "" || initramfsPath == "" {
			return "", "", errors.New("both -vm-kernel and -vm-initramfs must be specified together")
		}
		return kernelPath, initramfsPath, nil
	}

	kBytes, iBytes, ok := vmassets.Embedded()
	if !ok {
		return "", "", errors.New("no embedded macOS microVM assets found; build with 'make assets && make build' or pass -vm-kernel and -vm-initramfs")
	}

	bundle, err := vmassets.Materialize(cacheDir, kBytes, iBytes)
	if err != nil {
		return "", "", err
	}
	return bundle.KernelPath, bundle.InitramfsPath, nil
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

	cpus := b.CPUs
	if cpus == 0 {
		n := runtime.NumCPU() / 2
		if n < 2 {
			n = 2
		}
		if n > 4 {
			n = 4
		}
		cpus = uint(n)
	}
	mem := b.MemoryBytes
	if mem == 0 {
		mem = defaultVMMemoryBytes
	}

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

	// For image.method="new", expose the downloaded rootfs archive directory read-only at /mnt/source.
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
	consoleWG.Add(1)
	go func() {
		defer consoleWG.Done()
		if stdout != nil {
			_, _ = io.Copy(stdout, consoleR)
		} else {
			_, _ = io.Copy(io.Discard, consoleR)
		}
	}()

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

func setGuestJobColor(jobPath string, enabled bool) error {
	data, err := os.ReadFile(jobPath)
	if err != nil {
		return err
	}
	var job GuestJob
	if err := json.Unmarshal(data, &job); err != nil {
		return err
	}
	job.Color = &enabled
	out, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(jobPath, out, 0o644)
}
