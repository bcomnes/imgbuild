package imgbuild

import (
	"context"
	"debug/elf"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunLinuxPipelineNewMethod(t *testing.T) {
	rootMount := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootMount, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootMount, "bin", "sh"), makeMinimalELF(elf.EM_AARCH64), 0o755); err != nil {
		t.Fatal(err)
	}

	mr := &mockRunner{}
	cfg := &Config{
		Source: SourceConfig{
			URLs:         []string{"http://os.archlinuxarm.org/os/ArchLinuxARM-rpi-aarch64-latest.tar.gz"},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Method:         "new",
			Path:           "rpi5.img",
			Size:           "4G",
			SizeBytes:      4 * 1024 * 1024 * 1024,
			PartitionTable: "dos",
			MountPath:      rootMount,
			Partitions: []Partition{
				{Index: 1, Name: "boot", Type: "b", StartSector: 2048, Size: "256M", Filesystem: "vfat", Mountpoint: "/boot"},
				{Index: 2, Name: "root", Type: "83", StartSector: 526336, Size: "0", Filesystem: "ext4", Mountpoint: "/"},
			},
		},
		Chroot: ChrootConfig{
			Mounts: DefaultChrootMounts(),
		},
		Provision: []ProvisionStep{
			{Type: "shell", Inline: []string{"echo hi"}},
		},
	}

	if err := Validate(cfg); err != nil {
		t.Fatalf("Validate(new cfg) failed: %v", err)
	}

	err := RunLinuxPipeline(context.Background(), cfg, LinuxPipelineOptions{
		CustomizeInput: CustomizeInput{SourceArchivePath: "/mnt/source/ArchLinuxARM-rpi-aarch64-latest.tar.gz"},
		DirectDevice:   "/dev/vda",
		hostArch:       "arm64",
		Runner:         mr,
	})
	if err != nil {
		t.Fatalf("RunLinuxPipeline(new) failed: %v", err)
	}

	joined := strings.Join(mr.names(), ",")
	for _, want := range []string{"sgdisk,sfdisk,partprobe,mkfs.vfat,mkfs.ext4,mount,mount,bsdtar", "chroot,fuser"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in commands: %s", want, joined)
		}
	}
}
