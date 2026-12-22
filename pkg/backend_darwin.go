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
	"time"

	"github.com/Code-Hex/vz/v3"
)

// DarwinBackend customizes Linux disk images on macOS using a self-contained
// ephemeral Linux microVM powered by Apple Virtualization.framework.
type DarwinBackend struct {
	VMConfig
}

func defaultBackend() Backend {
	return &DarwinBackend{}
}

func resolvePlatformBackend(name string) (Backend, error) {
	switch name {
	case "", "vm":
		return defaultBackend(), nil
	case "native":
		return nil, errors.New("native backend is only supported on Linux; use the vm backend on macOS")
	default:
		return nil, fmt.Errorf("unsupported backend %q on darwin (supported: vm)", name)
	}
}

// Preflight verifies host architecture support and VM kernel/initramfs override paths
// before downloading or modifying any disk image.
func (b *DarwinBackend) Preflight(_ context.Context, _ *Config, opts BuildOptions) error {
	return b.VMConfig.preflight(runtime.GOARCH, opts)
}

// Customize boots an ephemeral Linux microVM with input.ImagePath attached as /dev/vda,
// shares staged provisioning files via VirtioFS, streams live console output,
// and waits for clean guest shutdown.
func (b *DarwinBackend) Customize(ctx context.Context, cfg *Config, input CustomizeInput, opts BuildOptions) error {
	if err := b.Preflight(ctx, cfg, opts); err != nil {
		return err
	}

	cacheDir, err := ResolveCacheDir(opts.CacheDir)
	if err != nil {
		return err
	}

	kernelPath, initramfsPath, err := b.VMConfig.resolveAssets(ctx, cacheDir, runtime.GOARCH, opts)
	if err != nil {
		return err
	}

	sess, err := prepareVMSession(cfg, input, opts)
	if err != nil {
		return err
	}
	defer sess.Cleanup()

	logf(opts.Stdout, "Booting ephemeral Linux microVM (%s) for %s\n", runtime.GOARCH, input.ImagePath)
	if err := b.runMicroVM(ctx, kernelPath, initramfsPath, input.ImagePath, sess.StageDir, sess.SourceDir, opts.Stdout); err != nil {
		return err
	}

	return verifyGuestStatus(sess.StageDir)
}

func (b *DarwinBackend) runMicroVM(ctx context.Context, kernelPath, initramfsPath, imagePath, stageDir, sourceDir string, stdout io.Writer) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	bootLoader, err := vz.NewLinuxBootLoader(
		kernelPath,
		vz.WithInitrd(initramfsPath),
		vz.WithCommandLine("console=hvc0 rdinit=/init quiet loglevel=3"),
	)
	if err != nil {
		return fmt.Errorf("create Linux boot loader: %w", err)
	}

	vmCfg, err := vz.NewVirtualMachineConfiguration(bootLoader, b.effectiveCPUs(), b.effectiveMemoryBytes())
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
	closeConsole := sync.OnceFunc(func() {
		// Close both ends because Virtualization.framework's NSFileHandle retains
		// a duplicated fd until Objective-C ARC releases the VM.
		_ = consoleW.Close()
		_ = consoleR.Close()
	})
	defer closeConsole()

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("create serial input pipe: %w", err)
	}
	defer stdinR.Close()
	defer stdinW.Close()

	serialAttachment, err := vz.NewFileHandleSerialPortAttachment(stdinR, consoleW)
	if err != nil {
		return fmt.Errorf("create serial attachment: %w", err)
	}
	serialCfg, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(serialAttachment)
	if err != nil {
		return fmt.Errorf("create serial console: %w", err)
	}
	vmCfg.SetSerialPortsVirtualMachineConfiguration([]*vz.VirtioConsoleDeviceSerialPortConfiguration{serialCfg})

	// Attach target raw disk image directly as /dev/vda.
	diskAttachment, err := vz.NewDiskImageStorageDeviceAttachment(imagePath, false)
	if err != nil {
		return fmt.Errorf("attach disk image %s: %w", imagePath, err)
	}
	blkCfg, err := vz.NewVirtioBlockDeviceConfiguration(diskAttachment)
	if err != nil {
		return fmt.Errorf("create VirtIO block device: %w", err)
	}
	vmCfg.SetStorageDevicesVirtualMachineConfiguration([]vz.StorageDeviceConfiguration{blkCfg})

	// Attach NAT network for outbound package installs / downloads inside chroot.
	natAttachment, err := vz.NewNATNetworkDeviceAttachment()
	if err != nil {
		return fmt.Errorf("create NAT network attachment: %w", err)
	}
	netCfg, err := vz.NewVirtioNetworkDeviceConfiguration(natAttachment)
	if err != nil {
		return fmt.Errorf("create VirtIO network device: %w", err)
	}
	if mac, err := vz.NewRandomLocallyAdministeredMACAddress(); err == nil {
		netCfg.SetMACAddress(mac)
	}
	vmCfg.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{netCfg})

	// Share isolated staging directory via VirtioFS ("host").
	hostFS, err := newVirtioFSDevice("host", stageDir, false)
	if err != nil {
		return err
	}
	fsDevices := []vz.DirectorySharingDeviceConfiguration{hostFS}

	// For image.method="new", expose the isolated read-only rootfs archive directory at /mnt/source.
	if sourceDir != "" {
		srcFS, err := newVirtioFSDevice("source", sourceDir, true)
		if err != nil {
			return err
		}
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
		return fmt.Errorf("invalid VM configuration (ensure binary is codesigned with com.apple.security.virtualization): %w", err)
	}

	vm, err := vz.NewVirtualMachine(vmCfg)
	if err != nil {
		return fmt.Errorf("create virtual machine: %w", err)
	}

	var consoleWG sync.WaitGroup
	consoleWG.Go(func() {
		dst := io.Discard
		if stdout != nil {
			dst = stdout
		}
		_, _ = io.Copy(dst, consoleR)
	})

	if err := vm.Start(); err != nil {
		closeConsole()
		consoleWG.Wait()
		return fmt.Errorf("start virtual machine: %w", err)
	}

	var vmErr error
	stateCh := vm.StateChangedNotify()
	for {
		select {
		case <-ctx.Done():
			vmErr = ctx.Err()
			stopped := false
			if vm.CanRequestStop() {
				if ok, _ := vm.RequestStop(); ok {
					timer := time.NewTimer(5 * time.Second)
				waitStop:
					for {
						select {
						case st := <-stateCh:
							if st == vz.VirtualMachineStateStopped || st == vz.VirtualMachineStateError {
								stopped = true
								break waitStop
							}
						case <-timer.C:
							break waitStop
						}
					}
					timer.Stop()
				}
			}
			if !stopped && vm.CanStop() {
				_ = vm.Stop()
			}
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
	closeConsole()
	consoleWG.Wait()
	return vmErr
}

func newVirtioFSDevice(tag, dir string, readOnly bool) (*vz.VirtioFileSystemDeviceConfiguration, error) {
	sharedDir, err := vz.NewSharedDirectory(dir, readOnly)
	if err != nil {
		return nil, fmt.Errorf("create %s shared directory: %w", tag, err)
	}
	dirShare, err := vz.NewSingleDirectoryShare(sharedDir)
	if err != nil {
		return nil, fmt.Errorf("create %s directory share: %w", tag, err)
	}
	fsCfg, err := vz.NewVirtioFileSystemDeviceConfiguration(tag)
	if err != nil {
		return nil, fmt.Errorf("create %s VirtioFS device: %w", tag, err)
	}
	fsCfg.SetDirectoryShare(dirShare)
	return fsCfg, nil
}
