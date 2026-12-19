package imgbuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
)

var gptHeaderMagic = []byte("EFI PART")

// IsGPTImage inspects sector 1 (offset 512) of path to detect a GPT partition table.
func IsGPTImage(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	buf := make([]byte, 8)
	n, err := f.ReadAt(buf, 512)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	if n < len(gptHeaderMagic) {
		return false, nil
	}
	return bytes.Equal(buf, gptHeaderMagic), nil
}

// GrowImageFile extends raw image path to targetBytes using os.Truncate.
// If the file is already at least targetBytes, it returns false without modifying the file.
func GrowImageFile(path string, targetBytes uint64, log io.Writer) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, fmt.Errorf("stat image %s: %w", path, err)
	}
	cur := uint64(info.Size())
	if targetBytes <= cur {
		logf(log, "Image %s is already %d bytes (>= target %d); skipping grow\n", path, cur, targetBytes)
		return false, nil
	}

	logf(log, "Growing image %s from %d to %d bytes\n", path, cur, targetBytes)
	if err := os.Truncate(path, int64(targetBytes)); err != nil {
		return false, fmt.Errorf("truncate image %s to %d bytes: %w", path, targetBytes, err)
	}
	return true, nil
}

// FindExpandablePartition returns the 1-based partition index marked Expand=true,
// or 0 if no partition is configured to expand.
func FindExpandablePartition(partitions []Partition) (int, error) {
	var found int
	for _, p := range partitions {
		if p.Expand {
			if found != 0 {
				return 0, fmt.Errorf("multiple expandable partitions configured (%d and %d)", found, p.Index)
			}
			found = p.Index
		}
	}
	return found, nil
}

// ExpandPartition expands partIndex on target (an image file or block device) to 100% of available space.
// When isGPT is true, it first relocates the backup GPT header to the end of the disk with sgdisk -e
// so parted executes non-interactively without prompting to fix the backup table.
func ExpandPartition(ctx context.Context, runner CommandRunner, target string, partIndex int, isGPT bool, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	if isGPT {
		logf(log, "Relocating backup GPT header on %s\n", target)
		if _, err := runner.Run(ctx, CmdSpec{
			Name: "sgdisk",
			Args: []string{"-e", target},
		}); err != nil {
			return fmt.Errorf("sgdisk relocate GPT header on %s: %w", target, err)
		}
	}

	logf(log, "Expanding partition %d on %s to 100%%\n", partIndex, target)
	if _, err := runner.Run(ctx, CmdSpec{
		Name: "parted",
		Args: []string{"-s", target, "resizepart", strconv.Itoa(partIndex), "100%"},
	}); err != nil {
		return fmt.Errorf("parted resizepart %d on %s: %w", partIndex, target, err)
	}
	return nil
}

// ResizeExtFilesystem checks and expands an ext2/ext3/ext4 filesystem on partDev.
func ResizeExtFilesystem(ctx context.Context, runner CommandRunner, partDev string, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}

	logf(log, "Checking filesystem on %s with e2fsck\n", partDev)
	if _, err := runner.Run(ctx, CmdSpec{
		Name: "e2fsck",
		Args: []string{"-f", "-p", partDev},
	}); err != nil {
		// e2fsck exit code 1 means filesystem errors were successfully corrected.
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return fmt.Errorf("e2fsck %s: %w", partDev, err)
		}
		logf(log, "e2fsck corrected minor filesystem issues on %s\n", partDev)
	}

	logf(log, "Resizing filesystem on %s with resize2fs\n", partDev)
	if _, err := runner.Run(ctx, CmdSpec{
		Name: "resize2fs",
		Args: []string{"-f", partDev},
	}); err != nil {
		return fmt.Errorf("resize2fs %s: %w", partDev, err)
	}
	return nil
}
