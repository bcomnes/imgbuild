package imgbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SortPartitionsForMount filters partitions that define a mountpoint and sorts them
// in ascending lexicographical order (or descending when reverse is true).
func SortPartitionsForMount(partitions []Partition, reverse bool) []Partition {
	mountable := make([]Partition, 0, len(partitions))
	for _, p := range partitions {
		if strings.TrimSpace(p.Mountpoint) != "" {
			p.Mountpoint = filepath.Clean(p.Mountpoint)
			mountable = append(mountable, p)
		}
	}

	sort.Slice(mountable, func(i, j int) bool {
		if reverse {
			return mountable[i].Mountpoint > mountable[j].Mountpoint
		}
		return mountable[i].Mountpoint < mountable[j].Mountpoint
	})
	return mountable
}

// MountPartitions mounts configured image partitions from dev under rootDir in ascending mountpoint order.
// It returns the mounted host paths in mount order so callers can unmount them in reverse.
func MountPartitions(ctx context.Context, runner CommandRunner, dev BlockDevice, partitions []Partition, rootDir string, log io.Writer) ([]string, error) {
	if runner == nil {
		runner = OSCommandRunner{}
	}
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, fmt.Errorf("create mount root %s: %w", rootDir, err)
	}

	sorted := SortPartitionsForMount(partitions, false)
	mounted := make([]string, 0, len(sorted))

	for _, p := range sorted {
		partDev := dev.PartitionPath(p.Index)
		target := filepath.Join(rootDir, p.Mountpoint)
		if err := os.MkdirAll(target, 0o755); err != nil {
			return mounted, fmt.Errorf("create mountpoint %s: %w", target, err)
		}

		args := make([]string, 0, 4)
		if len(p.MountOptions) > 0 {
			args = append(args, "-o", strings.Join(p.MountOptions, ","))
		}
		args = append(args, partDev, target)

		logf(log, "Mounting %s at %s\n", partDev, target)
		if _, err := runner.Run(ctx, CmdSpec{Name: "mount", Args: args}); err != nil {
			return mounted, fmt.Errorf("mount %s at %s: %w", partDev, target, err)
		}
		mounted = append(mounted, target)
	}

	return mounted, nil
}

// UnmountPartitions syncs pending writes, unmounts mounted paths in reverse order,
// and removes removeRoot when non-empty.
func UnmountPartitions(ctx context.Context, runner CommandRunner, mounted []string, removeRoot string, log io.Writer) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}

	if len(mounted) > 0 {
		logf(log, "Syncing filesystems before unmount\n")
		if _, err := runner.Run(ctx, CmdSpec{Name: "sync"}); err != nil {
			logf(log, "warning: sync failed: %v\n", err)
		}
	}

	var errs []error
	for i := len(mounted) - 1; i >= 0; i-- {
		mp := mounted[i]
		logf(log, "Unmounting %s\n", mp)
		if _, err := runner.Run(ctx, CmdSpec{Name: "umount", Args: []string{mp}}); err != nil {
			errs = append(errs, fmt.Errorf("umount %s: %w", mp, err))
		}
	}

	if removeRoot != "" && len(errs) == 0 {
		if err := os.Remove(removeRoot); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("remove mount root %s: %w", removeRoot, err))
		}
	}

	return errors.Join(errs...)
}
