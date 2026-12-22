package imgbuild

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BlockDevice represents an attached Linux disk whose partitions can be formatted, mounted, or resized.
//
// It is consumed by partition and filesystem helpers such as FormatPartitions, MountPartitions,
// RunLinuxPipeline, and RunGuest. Built-in implementations are LoopbackDevice (host loop/kpartx
// attachment) and DirectBlockDevice (existing kernel block device such as /dev/vda inside a microVM).
type BlockDevice interface {
	// DevicePath returns the whole-disk block device path (e.g. /dev/loop0 or /dev/vda)
	// passed to partitioning tools such as parted, sgdisk, and sfdisk.
	DevicePath() string
	// PartitionPath returns the device node path for the 1-based partition index.
	PartitionPath(index int) string
	// Detach releases any loop or device-mapper attachments created for this device
	// and must be safe to invoke during cleanup. Direct devices treat Detach as a no-op.
	Detach(ctx context.Context) error
}

// PartitionDevicePath formats the Linux partition device path for whole-disk dev and 1-based index.
// Devices ending in a digit (e.g. /dev/loop0, /dev/nvme0n1, /dev/mapper/loop0) use "p<index>";
// devices ending in a letter (e.g. /dev/vda, /dev/sda) use "<index>".
func PartitionDevicePath(dev string, index int) string {
	if len(dev) > 0 {
		last := dev[len(dev)-1]
		if last >= '0' && last <= '9' {
			return fmt.Sprintf("%sp%d", dev, index)
		}
	}
	return fmt.Sprintf("%s%d", dev, index)
}

// DirectBlockDevice wraps an existing kernel block device (such as /dev/vda inside a microVM).
type DirectBlockDevice struct {
	// Path is the whole-disk block device node path (for example, "/dev/vda").
	Path string
}

// DevicePath returns the underlying device path.
func (d *DirectBlockDevice) DevicePath() string {
	return d.Path
}

// PartitionPath returns the partition node path for the 1-based index.
func (d *DirectBlockDevice) PartitionPath(index int) string {
	return PartitionDevicePath(d.Path, index)
}

// Detach is a no-op for direct VirtIO/hardware block devices.
func (d *DirectBlockDevice) Detach(_ context.Context) error {
	return nil
}

// LoopbackDevice attaches a raw image file to a Linux loop device with optional kpartx fallback.
type LoopbackDevice struct {
	loopDev   string
	partBase  string
	usedKpart bool
	runner    CommandRunner
	log       io.Writer
}

// AttachLoopback maps imagePath to a free Linux loop device using losetup --partscan.
// If partition device nodes do not appear under /dev (common inside Docker containers),
// it automatically falls back to kpartx -av (/dev/mapper/loopNpX).
func AttachLoopback(ctx context.Context, runner CommandRunner, imagePath string, probePartitionIndex int, log io.Writer) (*LoopbackDevice, error) {
	return attachLoopbackWithProbe(ctx, runner, imagePath, probePartitionIndex, probeBlockNode, 50*time.Millisecond, log)
}

func probeBlockNode(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return f.Close()
}

func settleUdev(ctx context.Context, runner CommandRunner) {
	if _, err := runner.LookPath("udevadm"); err == nil {
		_, _ = runner.Run(ctx, CmdSpec{Name: "udevadm", Args: []string{"settle", "--timeout=10"}})
	}
}

func attachLoopbackWithProbe(
	ctx context.Context,
	runner CommandRunner,
	imagePath string,
	probePartitionIndex int,
	probeFn func(string) error,
	pollDelay time.Duration,
	log io.Writer,
) (*LoopbackDevice, error) {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	if probePartitionIndex < 1 {
		probePartitionIndex = 1
	}

	logf(log, "Mapping %s to loopback device\n", imagePath)
	out, err := runner.Run(ctx, CmdSpec{
		Name: "losetup",
		Args: []string{"--find", "--partscan", "--show", imagePath},
	})
	if err != nil {
		return nil, fmt.Errorf("losetup attach %s: %w", imagePath, err)
	}

	loopDev := strings.TrimSpace(string(out))
	if loopDev == "" {
		return nil, fmt.Errorf("losetup returned empty device path for %s", imagePath)
	}

	dev := &LoopbackDevice{
		loopDev:  loopDev,
		partBase: loopDev,
		runner:   runner,
		log:      log,
	}

	// Wait for udev and kernel --partscan to finish creating /dev/loopNpX so mkfs/mount do not race.
	settleUdev(ctx, runner)

	probeNode := PartitionDevicePath(loopDev, probePartitionIndex)
	found := waitForBlockNode(ctx, probeNode, probeFn, 20, pollDelay)
	if !found {
		if _, err := runner.LookPath("partprobe"); err == nil {
			_, _ = runner.Run(ctx, CmdSpec{Name: "partprobe", Args: []string{loopDev}})
			settleUdev(ctx, runner)
			found = waitForBlockNode(ctx, probeNode, probeFn, 10, pollDelay)
		}
	}

	if !found {
		if err := ctx.Err(); err != nil {
			detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
			_ = dev.Detach(detachCtx)
			cancel()
			return nil, err
		}
		logf(log, "Partition node %s not found; falling back to kpartx\n", probeNode)
		if _, err := runner.Run(ctx, CmdSpec{
			Name: "kpartx",
			Args: []string{"-av", loopDev},
		}); err != nil {
			detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCleanupTimeout)
			_ = dev.Detach(detachCtx)
			cancel()
			return nil, fmt.Errorf("kpartx map %s: %w", loopDev, err)
		}
		settleUdev(ctx, runner)
		dev.usedKpart = true
		dev.partBase = filepath.Join("/dev/mapper", filepath.Base(loopDev))
	}

	logf(log, "Mapped %s to %s (partitions at %spN)\n", imagePath, loopDev, dev.partBase)
	return dev, nil
}

func waitForBlockNode(ctx context.Context, node string, probeFn func(string) error, attempts int, pollDelay time.Duration) bool {
	for i := range attempts {
		if err := probeFn(node); err == nil {
			return true
		}
		if i < attempts-1 && pollDelay > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(pollDelay):
			}
		}
	}
	return false
}

// DevicePath returns the attached /dev/loopN path.
func (d *LoopbackDevice) DevicePath() string {
	return d.loopDev
}

// PartitionPath returns the /dev/loopNp<index> or /dev/mapper/loopNp<index> path.
func (d *LoopbackDevice) PartitionPath(index int) string {
	return PartitionDevicePath(d.partBase, index)
}

// Detach removes kpartx mappings (if created) and detaches the loop device.
func (d *LoopbackDevice) Detach(ctx context.Context) error {
	if d == nil || d.loopDev == "" {
		return nil
	}
	var firstErr error
	if d.usedKpart {
		logf(d.log, "Removing kpartx mappings for %s\n", d.loopDev)
		if _, err := d.runner.Run(ctx, CmdSpec{
			Name: "kpartx",
			Args: []string{"-d", d.loopDev},
		}); err != nil {
			firstErr = fmt.Errorf("kpartx detach %s: %w", d.loopDev, err)
		}
		d.usedKpart = false
	}

	logf(d.log, "Detaching loop device %s\n", d.loopDev)
	if _, err := d.runner.Run(ctx, CmdSpec{
		Name: "losetup",
		Args: []string{"--detach", d.loopDev},
	}); err != nil && firstErr == nil {
		firstErr = fmt.Errorf("losetup detach %s: %w", d.loopDev, err)
	}
	d.loopDev = ""
	return firstErr
}
