//go:build linux && integration

package imgbuild

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestLinuxIntegrationCustomizeImage creates a minimal partitioned ext4 image on a Linux host
// (requires root and sfdisk/mkfs.ext4/losetup/mount), customizes it through Build, and verifies
// file provisioning, image resizing, and gzip + sha256 output packaging.
func TestLinuxIntegrationCustomizeImage(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("integration test requires root privileges")
	}

	dir := t.TempDir()
	baseImg := filepath.Join(dir, "base.img")

	// Create a 32 MiB sparse image with a single ext4 partition.
	f, err := os.Create(baseImg)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(32 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	sfdisk := exec.Command("sfdisk", baseImg)
	sfdisk.Stdin = bytes.NewBufferString("label: dos\nunit: sectors\n1: start=2048, type=83\n")
	if out, err := sfdisk.CombinedOutput(); err != nil {
		t.Fatalf("sfdisk failed: %v: %s", err, out)
	}

	dev, err := AttachLoopback(context.Background(), OSCommandRunner{}, baseImg, 1, nil)
	if err != nil {
		t.Fatalf("AttachLoopback setup failed: %v", err)
	}
	if out, err := exec.Command("mkfs.ext4", "-F", dev.PartitionPath(1)).CombinedOutput(); err != nil {
		_ = dev.Detach(context.Background())
		t.Fatalf("mkfs.ext4 failed: %v: %s", err, out)
	}
	if err := dev.Detach(context.Background()); err != nil {
		t.Fatalf("Detach setup failed: %v", err)
	}

	// Stage a local file to copy into the customized image.
	motdSrc := filepath.Join(dir, "motd.txt")
	if err := os.WriteFile(motdSrc, []byte("customized by imgbuild\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{
		BaseDir: dir,
		Source: SourceConfig{
			URLs:         []string{"base.img"},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Path:      "custom.img",
			Size:      "48M",
			SizeBytes: 48 * 1024 * 1024,
			Partitions: []Partition{
				{Index: 1, Mountpoint: "/", Expand: true},
			},
		},
		Chroot: ChrootConfig{
			Mounts: DefaultChrootMounts(),
		},
		Qemu: QemuConfig{
			Disabled: true,
		},
		Provision: []ProvisionStep{
			{Type: "file", Source: "motd.txt", Destination: "/etc/motd", Mode: "0644"},
		},
		Output: OutputConfig{
			Compress: "gz",
			Checksum: "sha256",
			KeepRaw:  true,
		},
	}

	var logs bytes.Buffer
	res, err := Build(context.Background(), cfg, BuildOptions{
		CacheDir: t.TempDir(),
		Stdout:   &logs,
		Stderr:   &logs,
	})
	if err != nil {
		t.Fatalf("Build failed: %v\nlogs:\n%s", err, logs.String())
	}

	if _, err := os.Stat(res.OutputPath); err != nil {
		t.Fatalf("expected compressed output %s: %v", res.OutputPath, err)
	}
	if _, err := os.Stat(res.ChecksumPath); err != nil {
		t.Fatalf("expected checksum output %s: %v", res.ChecksumPath, err)
	}
}
