package imgbuild

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// CreateSparseImage creates a new sparse raw disk image of sizeBytes at path.
func CreateSparseImage(path string, sizeBytes uint64, log io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create image directory: %w", err)
	}
	logf(log, "Creating sparse %d-byte image %s\n", sizeBytes, path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create image %s: %w", path, err)
	}
	if err := f.Truncate(int64(sizeBytes)); err != nil {
		_ = f.Close()
		return fmt.Errorf("truncate image %s: %w", path, err)
	}
	return f.Close()
}

// PartitionDisk writes a new MBR ("dos") or GPT ("gpt") partition table on target
// (a raw image file or block device).
func PartitionDisk(ctx context.Context, runner CommandRunner, target, tableType string, partitions []Partition, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	if tableType == "" {
		tableType = "dos"
	}

	logf(log, "Zeroing existing partition tables on %s\n", target)
	if _, err := runner.Run(ctx, CmdSpec{
		Name: "sgdisk",
		Args: []string{"-Z", target},
	}); err != nil {
		return fmt.Errorf("sgdisk -Z %s: %w", target, err)
	}

	switch tableType {
	case "dos":
		return partitionDiskDOS(ctx, runner, target, partitions, log)
	case "gpt":
		return partitionDiskGPT(ctx, runner, target, partitions, log)
	default:
		return fmt.Errorf("unsupported partition table %q (supported: dos, gpt)", tableType)
	}
}

func partitionDiskDOS(ctx context.Context, runner CommandRunner, target string, partitions []Partition, log io.Writer) error {
	lines := []string{
		"label: dos",
		"unit: sectors",
	}
	for _, p := range partitions {
		var parts []string
		if p.StartSector > 0 {
			parts = append(parts, fmt.Sprintf("start=%d", p.StartSector))
		}
		if p.Size != "" && p.Size != "0" {
			parts = append(parts, fmt.Sprintf("size=%s", p.Size))
		}
		if p.Type != "" {
			parts = append(parts, fmt.Sprintf("type=%s", p.Type))
		}
		lines = append(lines, fmt.Sprintf("%d: %s", p.Index, strings.Join(parts, ", ")))
	}

	script := strings.Join(lines, "\n") + "\n"
	logf(log, "Creating %d DOS partition(s) on %s via sfdisk\n", len(partitions), target)
	if _, err := runner.Run(ctx, CmdSpec{
		Name:  "sfdisk",
		Args:  []string{target},
		Stdin: strings.NewReader(script),
	}); err != nil {
		return fmt.Errorf("sfdisk %s: %w", target, err)
	}
	return nil
}

func partitionDiskGPT(ctx context.Context, runner CommandRunner, target string, partitions []Partition, log io.Writer) error {
	logf(log, "Creating %d GPT partition(s) on %s via sgdisk\n", len(partitions), target)
	for _, p := range partitions {
		sizeSpec := p.Size
		if sizeSpec == "" || sizeSpec == "0" {
			sizeSpec = "0"
		} else if !strings.HasPrefix(sizeSpec, "+") {
			sizeSpec = "+" + sizeSpec
		}

		args := []string{
			"-n", fmt.Sprintf("%d:%d:%s", p.Index, p.StartSector, sizeSpec),
		}
		if p.Type != "" {
			args = append(args, "-t", fmt.Sprintf("%d:%s", p.Index, p.Type))
		}
		if p.Name != "" {
			args = append(args, "-c", fmt.Sprintf("%d:%s", p.Index, p.Name))
		}
		args = append(args, target)

		if _, err := runner.Run(ctx, CmdSpec{Name: "sgdisk", Args: args}); err != nil {
			return fmt.Errorf("sgdisk partition %d on %s: %w", p.Index, target, err)
		}
	}
	return nil
}

// FormatPartitions runs mkfs.<filesystem> on each partition of dev that defines a Filesystem.
func FormatPartitions(ctx context.Context, runner CommandRunner, dev BlockDevice, partitions []Partition, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	for _, p := range partitions {
		if p.Filesystem == "" {
			continue
		}
		partDev := dev.PartitionPath(p.Index)
		cmdName := "mkfs." + p.Filesystem
		args := append([]string(nil), p.FilesystemOptions...)
		args = append(args, partDev)

		logf(log, "Formatting partition %d: %s %s\n", p.Index, cmdName, strings.Join(args, " "))
		if _, err := runner.Run(ctx, CmdSpec{Name: cmdName, Args: args}); err != nil {
			return fmt.Errorf("%s %s: %w", cmdName, partDev, err)
		}
	}
	return nil
}

// UnpackRootfs extracts a rootfs archive (e.g. Arch Linux ARM .tar.gz) onto mountpoint.
func UnpackRootfs(ctx context.Context, runner CommandRunner, archivePath, mountpoint string, unarchiveCmd []string, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	if archivePath == "" {
		return fmt.Errorf("source rootfs archive path is empty")
	}

	var cmd []string
	if len(unarchiveCmd) > 0 {
		cmd = interpolateCommand(unarchiveCmd, map[string]string{
			"$ARCHIVE_PATH": archivePath,
			"$MOUNTPOINT":   mountpoint,
		})
	} else {
		if _, err := runner.LookPath("bsdtar"); err == nil {
			cmd = []string{"bsdtar", "-xpf", archivePath, "-C", mountpoint}
		} else {
			cmd = []string{"tar", "-xpf", archivePath, "-C", mountpoint}
		}
	}

	logf(log, "Unpacking rootfs %s -> %s (%v)\n", archivePath, mountpoint, cmd)
	if _, err := runner.Run(ctx, CmdSpec{Name: cmd[0], Args: cmd[1:]}); err != nil {
		return fmt.Errorf("unpack rootfs %s: %w", archivePath, err)
	}
	return nil
}
