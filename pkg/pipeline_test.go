package imgbuild

import (
	"bytes"
	"compress/gzip"
	"context"
	"debug/elf"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type recordedCmd struct {
	name string
	args []string
}

type mockRunner struct {
	cmds     []recordedCmd
	handlers map[string]func(CmdSpec) ([]byte, error)
}

func (m *mockRunner) Run(_ context.Context, spec CmdSpec) ([]byte, error) {
	m.cmds = append(m.cmds, recordedCmd{name: spec.Name, args: append([]string(nil), spec.Args...)})
	if m.handlers != nil {
		if fn, ok := m.handlers[spec.Name]; ok {
			return fn(spec)
		}
	}
	return nil, nil
}

func (m *mockRunner) LookPath(file string) (string, error) {
	return "/usr/bin/" + file, nil
}

func (m *mockRunner) names() []string {
	out := make([]string, len(m.cmds))
	for i, c := range m.cmds {
		out[i] = c.name
	}
	return out
}

func TestPartitionDevicePath(t *testing.T) {
	tests := []struct {
		dev  string
		idx  int
		want string
	}{
		{"/dev/loop0", 1, "/dev/loop0p1"},
		{"/dev/mapper/loop0", 2, "/dev/mapper/loop0p2"},
		{"/dev/nvme0n1", 3, "/dev/nvme0n1p3"},
		{"/dev/vda", 1, "/dev/vda1"},
		{"/dev/sda", 2, "/dev/sda2"},
	}
	for _, tc := range tests {
		if got := PartitionDevicePath(tc.dev, tc.idx); got != tc.want {
			t.Errorf("PartitionDevicePath(%q, %d) = %q, want %q", tc.dev, tc.idx, got, tc.want)
		}
	}
}

func TestLoopbackAttachDirectAndKpartxFallback(t *testing.T) {
	t.Run("direct partscan node exists", func(t *testing.T) {
		mr := &mockRunner{
			handlers: map[string]func(CmdSpec) ([]byte, error){
				"losetup": func(s CmdSpec) ([]byte, error) {
					if len(s.Args) > 0 && s.Args[0] == "--find" {
						return []byte("/dev/loop7\n"), nil
					}
					return nil, nil
				},
			},
		}
		probeOK := func(string) error { return nil }
		dev, err := attachLoopbackWithProbe(context.Background(), mr, "/tmp/test.img", 1, probeOK, 0, nil)
		if err != nil {
			t.Fatalf("attach failed: %v", err)
		}
		if dev.PartitionPath(2) != "/dev/loop7p2" {
			t.Fatalf("PartitionPath(2) = %q, want /dev/loop7p2", dev.PartitionPath(2))
		}
		if err := dev.Detach(context.Background()); err != nil {
			t.Fatalf("detach failed: %v", err)
		}
		want := []string{"losetup", "udevadm", "losetup"}
		if !reflect.DeepEqual(mr.names(), want) {
			t.Fatalf("commands = %v, want %v", mr.names(), want)
		}
	})

	t.Run("fallback to kpartx when partscan node missing", func(t *testing.T) {
		mr := &mockRunner{
			handlers: map[string]func(CmdSpec) ([]byte, error){
				"losetup": func(s CmdSpec) ([]byte, error) {
					if len(s.Args) > 0 && s.Args[0] == "--find" {
						return []byte("/dev/loop3\n"), nil
					}
					return nil, nil
				},
			},
		}
		probeMissing := func(string) error { return os.ErrNotExist }
		dev, err := attachLoopbackWithProbe(context.Background(), mr, "/tmp/test.img", 1, probeMissing, 0, nil)
		if err != nil {
			t.Fatalf("attach failed: %v", err)
		}
		if dev.PartitionPath(2) != "/dev/mapper/loop3p2" {
			t.Fatalf("PartitionPath(2) = %q, want /dev/mapper/loop3p2", dev.PartitionPath(2))
		}
		if err := dev.Detach(context.Background()); err != nil {
			t.Fatalf("detach failed: %v", err)
		}
		want := []string{"losetup", "udevadm", "partprobe", "udevadm", "kpartx", "udevadm", "kpartx", "losetup"}
		if !reflect.DeepEqual(mr.names(), want) {
			t.Fatalf("commands = %v, want %v", mr.names(), want)
		}
	})
}

func TestIsGPTImageAndResize(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "gpt.img")
	buf := make([]byte, 2048)
	copy(buf[512:], []byte("EFI PART"))
	if err := os.WriteFile(img, buf, 0o644); err != nil {
		t.Fatal(err)
	}

	gpt, err := IsGPTImage(img)
	if err != nil || !gpt {
		t.Fatalf("IsGPTImage = %v, %v; want true, nil", gpt, err)
	}

	grew, err := GrowImageFile(img, 4096, nil)
	if err != nil || !grew {
		t.Fatalf("GrowImageFile = %v, %v; want true, nil", grew, err)
	}
	info, err := os.Stat(img)
	if err != nil || info.Size() != 4096 {
		t.Fatalf("file size after grow = %d, err = %v", info.Size(), err)
	}

	mr := &mockRunner{}
	if err := ExpandPartition(context.Background(), mr, img, 2, true, nil); err != nil {
		t.Fatalf("ExpandPartition failed: %v", err)
	}
	want := []string{"sgdisk", "parted"}
	if !reflect.DeepEqual(mr.names(), want) {
		t.Fatalf("GPT expand cmds = %v, want %v", mr.names(), want)
	}
}

func TestProvisionFileAndShell(t *testing.T) {
	baseDir := t.TempDir()
	rootDir := t.TempDir()

	srcFile := filepath.Join(baseDir, "hello.txt")
	if err := os.WriteFile(srcFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	scriptFile := filepath.Join(baseDir, "setup.sh")
	if err := os.WriteFile(scriptFile, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var chrootArgs []string
	mr := &mockRunner{
		handlers: map[string]func(CmdSpec) ([]byte, error){
			"chroot": func(s CmdSpec) ([]byte, error) {
				chrootArgs = append([]string(nil), s.Args...)
				// Verify temp script exists during chroot invocation.
				guestScript := s.Args[len(s.Args)-1]
				if _, err := os.Stat(filepath.Join(rootDir, guestScript)); err != nil {
					t.Errorf("temp script missing during chroot: %v", err)
				}
				return nil, nil
			},
		},
	}

	steps := []ProvisionStep{
		{Type: "file", Source: "hello.txt", Destination: "/etc/hello.txt", Mode: "0600"},
		{Type: "shell", Script: "setup.sh", Env: map[string]string{"B": "2", "A": "1"}},
	}

	if err := RunProvision(context.Background(), mr, steps, baseDir, rootDir, []string{"DEBIAN_FRONTEND=noninteractive"}, nil, nil); err != nil {
		t.Fatalf("RunProvision failed: %v", err)
	}

	dst := filepath.Join(rootDir, "etc", "hello.txt")
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hi" {
		t.Fatalf("copied file = %q, err = %v", got, err)
	}
	fi, err := os.Stat(dst)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o, want 0600", fi.Mode().Perm())
	}

	// Verify env vars passed in deterministic sorted order.
	joined := strings.Join(chrootArgs, " ")
	if !strings.Contains(joined, "DEBIAN_FRONTEND=noninteractive A=1 B=2 /tmp/imgbuild-provision-") {
		t.Fatalf("unexpected chroot args: %v", chrootArgs)
	}

	// Temp script should be cleaned up after shell provisioner exits.
	tmpEntries, _ := os.ReadDir(filepath.Join(rootDir, "tmp"))
	if len(tmpEntries) != 0 {
		t.Fatalf("expected temp scripts to be removed, found %d", len(tmpEntries))
	}
}

func TestPackageOutputGzipAndChecksum(t *testing.T) {
	dir := t.TempDir()
	raw := filepath.Join(dir, "disk.img")
	payload := []byte("customized-disk-image-bytes")
	if err := os.WriteFile(raw, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := PackageOutput(context.Background(), nil, raw, OutputConfig{
		Compress: "gz",
		Checksum: "sha256",
		KeepRaw:  false,
	}, nil)
	if err != nil {
		t.Fatalf("PackageOutput failed: %v", err)
	}

	if res.ImagePath != "" {
		t.Errorf("ImagePath = %q, want empty when KeepRaw=false", res.ImagePath)
	}
	if _, err := os.Stat(raw); !os.IsNotExist(err) {
		t.Errorf("expected raw image %s to be deleted", raw)
	}
	if res.OutputPath != raw+".gz" {
		t.Fatalf("OutputPath = %q, want %q", res.OutputPath, raw+".gz")
	}

	// Decompress and verify contents match payload.
	f, err := os.Open(res.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	got, err := io.ReadAll(gr)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("decompressed = %q, err = %v", got, err)
	}

	ckData, err := os.ReadFile(res.ChecksumPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(ckData), res.Checksum+"  disk.img.gz") {
		t.Fatalf("unexpected checksum file: %q", string(ckData))
	}
}

func TestPackageOutputXZAndZstd(t *testing.T) {
	payload := []byte("customized-disk-image-bytes-for-xz-and-zst")

	for _, algo := range []string{"xz", "zst"} {
		t.Run(algo, func(t *testing.T) {
			dir := t.TempDir()
			raw := filepath.Join(dir, "disk.img")
			if err := os.WriteFile(raw, payload, 0o644); err != nil {
				t.Fatal(err)
			}

			res, err := PackageOutput(context.Background(), nil, raw, OutputConfig{
				Compress: algo,
				Checksum: "sha256",
				KeepRaw:  false,
			}, nil)
			if err != nil {
				t.Fatalf("PackageOutput(%s) failed: %v", algo, err)
			}

			roundTrip := filepath.Join(dir, "roundtrip.img")
			if err := ExtractImage(context.Background(), res.OutputPath, roundTrip, nil, nil, nil); err != nil {
				t.Fatalf("ExtractImage(%s) failed: %v", algo, err)
			}
			got, err := os.ReadFile(roundTrip)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("roundtrip = %q, err = %v", got, err)
			}
		})
	}
}

func TestRunLinuxPipelineDirectDeviceEndToEnd(t *testing.T) {
	rootMount := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootMount, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootMount, "bin", "sh"), makeMinimalELF(elf.EM_AARCH64), 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake /dev/vda file on disk so IsGPTImage can read it.
	fakeDev := filepath.Join(t.TempDir(), "vda")
	devBytes := make([]byte, 2048)
	copy(devBytes[512:], []byte("EFI PART"))
	if err := os.WriteFile(fakeDev, devBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// Fake /proc/mounts listing mounted chroot paths so UnmountChroot unmounts them.
	procMounts := filepath.Join(t.TempDir(), "mounts")
	var mountLines []string
	for _, m := range DefaultChrootMounts() {
		mountLines = append(mountLines, m.Source+" "+filepath.Join(rootMount, m.Destination)+" "+m.Type+" rw 0 0")
	}
	if err := os.WriteFile(procMounts, []byte(strings.Join(mountLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mr := &mockRunner{}
	cfg := &Config{
		Image: ImageConfig{
			Path:      "out.img",
			Size:      "4G",
			SizeBytes: 4 * 1024 * 1024 * 1024,
			MountPath: rootMount,
			Partitions: []Partition{
				{Index: 1, Mountpoint: "/boot/firmware"},
				{Index: 2, Mountpoint: "/", Expand: true},
			},
		},
		Chroot: ChrootConfig{
			Mounts:     DefaultChrootMounts(),
			ResolvConf: true,
		},
		Provision: []ProvisionStep{
			{Type: "shell", Inline: []string{"echo hello"}},
		},
	}

	err := RunLinuxPipeline(context.Background(), cfg, LinuxPipelineOptions{
		DirectDevice:   fakeDev,
		GrowApplied:    true,
		hostArch:       "arm64",
		procMountsPath: procMounts,
		Runner:         mr,
	})
	if err != nil {
		t.Fatalf("RunLinuxPipeline failed: %v", err)
	}

	// Verify key command sequence: GPT fix -> parted -> partprobe -> e2fsck -> resize2fs -> mount... -> chroot -> fuser -> umount... -> sync -> umount...
	names := mr.names()
	joined := strings.Join(names, ",")
	for _, expected := range []string{"sgdisk,parted,partprobe,e2fsck,resize2fs,mount", "chroot,fuser,umount", "sync,umount"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("expected sequence %q in commands: %s", expected, joined)
		}
	}
}

type fakeBackend struct {
	preflightCalled bool
	preflightErr    error
	called          bool
	gotImg          string
}

func (f *fakeBackend) Preflight(_ context.Context, _ *Config, _ BuildOptions) error {
	f.preflightCalled = true
	return f.preflightErr
}

func (f *fakeBackend) Customize(_ context.Context, _ *Config, input CustomizeInput, _ BuildOptions) error {
	f.called = true
	f.gotImg = input.ImagePath
	return nil
}

func TestBuildOrchestratorWithMockBackend(t *testing.T) {
	dir := t.TempDir()
	srcImg := filepath.Join(dir, "base.img")
	if err := os.WriteFile(srcImg, []byte("base-image-content"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{
		BaseDir: dir,
		Source: SourceConfig{
			URLs:         []string{"base.img"},
			ChecksumType: "none",
		},
		Image: ImageConfig{
			Path:       "custom.img",
			Partitions: []Partition{{Index: 1, Mountpoint: "/"}},
		},
		Output: OutputConfig{
			Compress: "gz",
			Checksum: "md5",
		},
	}

	fb := &fakeBackend{}
	var logs bytes.Buffer
	res, err := Build(context.Background(), cfg, BuildOptions{
		CacheDir: t.TempDir(),
		Backend:  fb,
		Stdout:   &logs,
		Stderr:   &logs,
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if !fb.called {
		t.Fatal("expected Backend.Customize to be called")
	}
	if fb.gotImg != filepath.Join(dir, "custom.img") {
		t.Fatalf("gotImg = %q", fb.gotImg)
	}
	if res.OutputPath != filepath.Join(dir, "custom.img.gz") {
		t.Fatalf("OutputPath = %q", res.OutputPath)
	}
	if res.ChecksumPath != res.OutputPath+".md5" {
		t.Fatalf("ChecksumPath = %q", res.ChecksumPath)
	}
}
