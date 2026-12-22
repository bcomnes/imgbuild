//go:build linux && kvmintegration

package imgbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bcomnes/imgbuild/pkg/arch"
	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// TestLinuxKVMIntegration exercises the rootless Linux VM backend (-backend=vm) as a non-root user
// without host QEMU, covering image.method="new", image.method="existing" with resize, foreign-arch
// chroot execution, guest DNS, output packaging, and provisioner failure propagation.
func TestLinuxKVMIntegration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("KVM integration test must run as a non-root user")
	}
	if err := checkKVMAccess("/dev/kvm", os.OpenFile); err != nil {
		t.Skipf("skipping KVM integration test: %v", err)
	}
	if os.Getenv("IMGBUILD_EXPECT_NO_HOST_QEMU") == "1" {
		for _, bin := range []string{"qemu-system-x86_64", "qemu-system-aarch64"} {
			if p, err := exec.LookPath(bin); err == nil {
				t.Fatalf("expected no host QEMU on PATH, found %s", p)
			}
		}
	}

	cacheDir := os.Getenv("IMGBUILD_TEST_CACHE_DIR")
	if cacheDir == "" {
		cacheDir = t.TempDir()
	}

	nativeArch := runtime.GOARCH
	foreignArch := "arm64"
	if nativeArch == "arm64" {
		foreignArch = "amd64"
	}

	fixtureDir := t.TempDir()
	nativeTarball := buildMinimalBusyboxRootfsTarGZ(t, nativeArch, cacheDir, filepath.Join(fixtureDir, "rootfs-native.tar.gz"))
	// Place a sibling file next to the tarball to ensure isolated source staging works normally.
	if err := os.WriteFile(filepath.Join(fixtureDir, "unrelated-sibling.txt"), []byte("do-not-share"), 0o644); err != nil {
		t.Fatal(err)
	}

	workDir := t.TempDir()
	motdSrc := filepath.Join(workDir, "motd.txt")
	if err := os.WriteFile(motdSrc, []byte("from-file-provisioner\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. image.method="new" + file/shell provisioners + guest DNS + gz/sha256 output.
	newCfg := &Config{
		BaseDir: workDir,
		Source: SourceConfig{
			URLs:         []string{nativeTarball},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Method:         "new",
			Path:           "new-base.img",
			Size:           "32M",
			SizeBytes:      32 * 1024 * 1024,
			PartitionTable: "dos",
			Partitions: []Partition{
				{Index: 1, StartSector: 2048, Size: "0", Type: "83", Filesystem: "ext4", Mountpoint: "/"},
			},
		},
		Chroot: ChrootConfig{
			Mounts:     DefaultChrootMounts(),
			ResolvConf: true,
		},
		Provision: []ProvisionStep{
			{Type: "file", Source: "motd.txt", Destination: "/etc/file-marker", Mode: "0644"},
			{
				Type: "shell",
				Inline: []string{
					"echo shell-ok > /etc/shell-marker",
					"nslookup dl-cdn.alpinelinux.org > /etc/dns-check.txt",
					"echo dns-ok > /etc/dns-marker",
				},
			},
		},
		Output: OutputConfig{
			Compress: "gz",
			Checksum: "sha256",
			KeepRaw:  true,
		},
	}

	var newLogs bytes.Buffer
	newRes, err := Build(context.Background(), newCfg, BuildOptions{
		CacheDir: cacheDir,
		Backend:  &LinuxVMBackend{},
		Stdout:   &newLogs,
		Stderr:   &newLogs,
	})
	if err != nil {
		t.Fatalf("method=new KVM build failed: %v\nlogs:\n%s", err, newLogs.String())
	}
	if _, err := os.Stat(newRes.OutputPath); err != nil {
		t.Fatalf("missing compressed output %s: %v", newRes.OutputPath, err)
	}
	if _, err := os.Stat(newRes.ChecksumPath); err != nil {
		t.Fatalf("missing checksum %s: %v", newRes.ChecksumPath, err)
	}

	assertExt4FileContains(t, newRes.ImagePath, 1, "/etc/file-marker", "from-file-provisioner")
	assertExt4FileContains(t, newRes.ImagePath, 1, "/etc/shell-marker", "shell-ok")
	assertExt4FileContains(t, newRes.ImagePath, 1, "/etc/dns-marker", "dns-ok")

	// 2. image.method="existing" with partition growth (32M -> 48M) + shell provisioner.
	existingCfg := &Config{
		BaseDir: workDir,
		Source: SourceConfig{
			URLs:         []string{newRes.ImagePath},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Method:    "existing",
			Path:      "grown.img",
			Size:      "48M",
			SizeBytes: 48 * 1024 * 1024,
			Partitions: []Partition{
				{Index: 1, Mountpoint: "/", Expand: true},
			},
		},
		Chroot: ChrootConfig{
			Mounts: DefaultChrootMounts(),
		},
		Provision: []ProvisionStep{
			{Type: "shell", Inline: []string{"echo existing-resized-ok > /etc/existing-marker"}},
		},
	}

	var existingLogs bytes.Buffer
	existingRes, err := Build(context.Background(), existingCfg, BuildOptions{
		CacheDir: cacheDir,
		Backend:  &LinuxVMBackend{},
		Stdout:   &existingLogs,
		Stderr:   &existingLogs,
	})
	if err != nil {
		t.Fatalf("method=existing KVM build failed: %v\nlogs:\n%s", err, existingLogs.String())
	}
	info, err := os.Stat(existingRes.ImagePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 48*1024*1024 {
		t.Fatalf("grown image size = %d, want %d", info.Size(), 48*1024*1024)
	}
	assertExt4FileContains(t, existingRes.ImagePath, 1, "/etc/existing-marker", "existing-resized-ok")

	// 3. Foreign-architecture rootfs target inside the KVM VM.
	foreignTarball := buildMinimalBusyboxRootfsTarGZ(t, foreignArch, cacheDir, filepath.Join(fixtureDir, "rootfs-foreign.tar.gz"))
	crossCfg := &Config{
		BaseDir: workDir,
		Source: SourceConfig{
			URLs:         []string{foreignTarball},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Method:         "new",
			Path:           "cross.img",
			Size:           "32M",
			SizeBytes:      32 * 1024 * 1024,
			PartitionTable: "dos",
			Partitions: []Partition{
				{Index: 1, StartSector: 2048, Size: "0", Type: "83", Filesystem: "ext4", Mountpoint: "/"},
			},
		},
		Chroot: ChrootConfig{
			Mounts: DefaultChrootMounts(),
		},
		Provision: []ProvisionStep{
			{Type: "shell", Inline: []string{"echo cross-arch-ok > /etc/cross-marker"}},
		},
	}

	var crossLogs bytes.Buffer
	crossRes, err := Build(context.Background(), crossCfg, BuildOptions{
		CacheDir: cacheDir,
		Backend:  &LinuxVMBackend{},
		Stdout:   &crossLogs,
		Stderr:   &crossLogs,
	})
	if err != nil {
		t.Fatalf("foreign-arch (%s on %s) KVM build failed: %v\nlogs:\n%s", foreignArch, nativeArch, err, crossLogs.String())
	}
	assertExt4FileContains(t, crossRes.ImagePath, 1, "/etc/cross-marker", "cross-arch-ok")

	// 4. Failing provisioner must fail the build cleanly.
	failCfg := &Config{
		BaseDir: workDir,
		Source: SourceConfig{
			URLs:         []string{newRes.ImagePath},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Method: "existing",
			Path:   "fail.img",
			Partitions: []Partition{
				{Index: 1, Mountpoint: "/"},
			},
		},
		Chroot: ChrootConfig{
			Mounts: DefaultChrootMounts(),
		},
		Provision: []ProvisionStep{
			{Type: "shell", Inline: []string{"echo failing-step; exit 42"}},
		},
	}

	var failLogs bytes.Buffer
	_, err = Build(context.Background(), failCfg, BuildOptions{
		CacheDir: cacheDir,
		Backend:  &LinuxVMBackend{},
		Stdout:   &failLogs,
		Stderr:   &failLogs,
	})
	if err == nil || !strings.Contains(err.Error(), "guest customization failed") {
		t.Fatalf("expected guest customization failure, got err=%v\nlogs:\n%s", err, failLogs.String())
	}
}

// TestLinuxKVMPlainCLISmoke runs a compiled non-embedded imgbuild binary (from IMGBUILD_PLAIN_BIN)
// outside the repository and without go on PATH, verifying static os.Executable() reuse builds
// the cached Alpine VM bundle end-to-end.
func TestLinuxKVMPlainCLISmoke(t *testing.T) {
	plainBin := os.Getenv("IMGBUILD_PLAIN_BIN")
	if plainBin == "" {
		t.Skip("IMGBUILD_PLAIN_BIN not set")
	}
	if os.Geteuid() == 0 {
		t.Fatal("KVM smoke test must run as a non-root user")
	}
	if err := checkKVMAccess("/dev/kvm", os.OpenFile); err != nil {
		t.Skipf("skipping KVM smoke test: %v", err)
	}

	smokeDir := t.TempDir()
	smokeCache := filepath.Join(smokeDir, "cache")
	if err := os.MkdirAll(smokeCache, 0o755); err != nil {
		t.Fatal(err)
	}

	// Reuse pre-populated apk-cache when provided to avoid redundant Alpine downloads.
	if seedCache := os.Getenv("IMGBUILD_TEST_CACHE_DIR"); seedCache != "" {
		seedAPK := filepath.Join(seedCache, "apk-cache")
		if info, err := os.Stat(seedAPK); err == nil && info.IsDir() {
			if err := fsutil.CopyPathRecursive(seedAPK, filepath.Join(smokeCache, "apk-cache")); err != nil {
				t.Fatalf("seed apk-cache: %v", err)
			}
		}
	}

	smokeBin := filepath.Join(smokeDir, "imgbuild")
	if err := fsutil.CopyFile(plainBin, smokeBin, 0o755); err != nil {
		t.Fatalf("copy plain binary: %v", err)
	}

	tarball := buildMinimalBusyboxRootfsTarGZ(t, runtime.GOARCH, smokeCache, filepath.Join(smokeDir, "rootfs.tar.gz"))
	if err := os.WriteFile(filepath.Join(smokeDir, "motd.txt"), []byte("standalone-plain-cli-ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		Source: SourceConfig{
			URLs:         []string{filepath.Base(tarball)},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Method:         "new",
			Path:           "smoke.img",
			Size:           "32M",
			PartitionTable: "dos",
			Partitions: []Partition{
				{Index: 1, StartSector: 2048, Size: "0", Type: "83", Filesystem: "ext4", Mountpoint: "/"},
			},
		},
		Provision: []ProvisionStep{
			{Type: "file", Source: "motd.txt", Destination: "/etc/motd", Mode: "0644"},
			{Type: "shell", Inline: []string{"test -f /etc/motd"}},
		},
		Output: OutputConfig{
			Compress: "gz",
			Checksum: "sha256",
			KeepRaw:  false,
		},
	}
	cfgBytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(smokeDir, "imgbuild.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(smokeBin, "build", "-backend=vm", "-cache-dir", smokeCache, cfgPath)
	cmd.Dir = smokeDir
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + smokeDir,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("standalone plain CLI build failed: %v\noutput:\n%s", err, out)
	}

	for _, name := range []string{"smoke.img.gz", "smoke.img.gz.sha256"} {
		info, err := os.Stat(filepath.Join(smokeDir, name))
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected non-empty output %s (err=%v)", name, err)
		}
	}
}

func buildMinimalBusyboxRootfsTarGZ(t *testing.T, goArch, cacheDir, outPath string) string {
	t.Helper()
	alpineArch, err := arch.GoToAlpine(goArch)
	if err != nil {
		t.Fatal(err)
	}
	apkCache := filepath.Join(cacheDir, "apk-cache")
	idx, err := assetbuilder.FetchAPKIndexWithOptions(context.Background(), assetbuilder.DefaultAlpineMirror, assetbuilder.DefaultAlpineVersion, alpineArch, []string{"main"}, assetbuilder.FetchAPKIndexOptions{
		CacheDir: apkCache,
	})
	if err != nil {
		t.Fatalf("fetch Alpine index for %s fixture: %v", goArch, err)
	}
	pkg, ok := idx.ByName["busybox-static"]
	if !ok {
		t.Fatalf("busybox-static not found for %s", goArch)
	}
	apkBytes, err := assetbuilder.DownloadAPK(context.Background(), nil, assetbuilder.DefaultAlpineMirror, assetbuilder.DefaultAlpineVersion, alpineArch, pkg, apkCache)
	if err != nil {
		t.Fatalf("download busybox-static (%s): %v", goArch, err)
	}
	var busyboxBin []byte
	if err := assetbuilder.ExtractAPK(apkBytes, func(hdr *tar.Header, data []byte) error {
		if strings.TrimPrefix(hdr.Name, "./") == "bin/busybox.static" && hdr.Typeflag == tar.TypeReg {
			busyboxBin = append([]byte(nil), data...)
		}
		return nil
	}); err != nil {
		t.Fatalf("extract busybox-static: %v", err)
	}
	if len(busyboxBin) == 0 {
		t.Fatalf("bin/busybox.static not found in %s", pkg.Filename())
	}

	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	for _, dir := range []string{"bin", "usr", "usr/bin", "etc", "tmp", "proc", "sys", "dev", "dev/pts"} {
		if err := tw.WriteHeader(&tar.Header{Name: dir, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     "bin/busybox",
		Typeflag: tar.TypeReg,
		Mode:     0o755,
		Size:     int64(len(busyboxBin)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(busyboxBin); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"bin/sh":           "busybox",
		"bin/echo":         "busybox",
		"usr/bin/env":      "/bin/busybox",
		"usr/bin/nslookup": "/bin/busybox",
	} {
		if err := tw.WriteHeader(&tar.Header{
			Name:     link,
			Typeflag: tar.TypeSymlink,
			Mode:     0o777,
			Linkname: target,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return outPath
}

func assertExt4FileContains(t *testing.T, rawImgPath string, partIndex int, filePath, wantSubstr string) {
	t.Helper()
	partSlice := extractMBRPartitionSlice(t, rawImgPath, partIndex)
	out, err := exec.Command("debugfs", "-R", fmt.Sprintf("cat %s", filePath), partSlice).CombinedOutput()
	if err != nil {
		t.Fatalf("debugfs cat %s failed: %v: %s", filePath, err, out)
	}
	if !strings.Contains(string(out), wantSubstr) {
		t.Fatalf("%s content = %q, want substring %q", filePath, string(out), wantSubstr)
	}
}

func extractMBRPartitionSlice(t *testing.T, rawImgPath string, partIndex int) string {
	t.Helper()
	if partIndex < 1 || partIndex > 4 {
		t.Fatalf("unsupported MBR partition index %d", partIndex)
	}
	in, err := os.Open(rawImgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()

	mbr := make([]byte, 512)
	if _, err := io.ReadFull(in, mbr); err != nil {
		t.Fatalf("read MBR: %v", err)
	}
	entryOff := 446 + (partIndex-1)*16
	startLBA := uint64(binary.LittleEndian.Uint32(mbr[entryOff+8 : entryOff+12]))
	numSectors := uint64(binary.LittleEndian.Uint32(mbr[entryOff+12 : entryOff+16]))
	if startLBA == 0 || numSectors == 0 {
		t.Fatalf("MBR partition %d is empty (start=%d sectors=%d)", partIndex, startLBA, numSectors)
	}

	slicePath := filepath.Join(t.TempDir(), fmt.Sprintf("part%d.ext4", partIndex))
	out, err := os.Create(slicePath)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	if _, err := in.Seek(int64(startLBA*512), io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(out, in, int64(numSectors*512)); err != nil {
		t.Fatalf("copy partition %d slice: %v", partIndex, err)
	}
	return slicePath
}
