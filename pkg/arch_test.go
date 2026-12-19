package imgbuild

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeMinimalELF creates a valid 64-byte ELF64 header with the given e_machine.
func makeMinimalELF(machine elf.Machine) []byte {
	var hdr elf.Header64
	copy(hdr.Ident[:4], elf.ELFMAG)
	hdr.Ident[elf.EI_CLASS] = byte(elf.ELFCLASS64)
	hdr.Ident[elf.EI_DATA] = byte(elf.ELFDATA2LSB)
	hdr.Ident[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	hdr.Type = uint16(elf.ET_EXEC)
	hdr.Machine = uint16(machine)
	hdr.Version = uint32(elf.EV_CURRENT)
	hdr.Ehsize = 64

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, &hdr)
	return buf.Bytes()
}

func TestDetectRootfsArchAndSymlinks(t *testing.T) {
	cases := []struct {
		name    string
		machine elf.Machine
		want    string
	}{
		{"x86_64", elf.EM_X86_64, "amd64"},
		{"arm64", elf.EM_AARCH64, "arm64"},
		{"arm", elf.EM_ARM, "arm"},
		{"riscv64", elf.EM_RISCV, "riscv64"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "usr", "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			dash := filepath.Join(root, "usr", "bin", "dash")
			if err := os.WriteFile(dash, makeMinimalELF(tc.machine), 0o755); err != nil {
				t.Fatal(err)
			}
			// Absolute symlink inside rootfs (just like Debian/Ubuntu /bin/sh -> /usr/bin/dash).
			if err := os.Symlink("/usr/bin/dash", filepath.Join(root, "bin", "sh")); err != nil {
				t.Fatal(err)
			}

			got, err := DetectRootfsArch(root)
			if err != nil {
				t.Fatalf("DetectRootfsArch failed: %v", err)
			}
			if got != tc.want {
				t.Fatalf("DetectRootfsArch = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSetupEmulationModes(t *testing.T) {
	makeRoot := func(t *testing.T, machine elf.Machine) string {
		t.Helper()
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "bin", "sh"), makeMinimalELF(machine), 0o755); err != nil {
			t.Fatal(err)
		}
		return root
	}

	t.Run("same arch skips emulation", func(t *testing.T) {
		root := makeRoot(t, elf.EM_AARCH64)
		cleanup, err := SetupEmulation(context.Background(), QemuConfig{}, root, "arm64", t.TempDir(), t.TempDir(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cleanup != nil {
			t.Fatalf("expected nil cleanup for native arch")
		}
	})

	t.Run("F-flag binfmt entry skips copying into chroot", func(t *testing.T) {
		root := makeRoot(t, elf.EM_X86_64)
		binfmtDir := t.TempDir()
		entry := "enabled\ninterpreter /usr/bin/qemu-x86_64-static\nflags: OCF\n"
		if err := os.WriteFile(filepath.Join(binfmtDir, "qemu-x86_64"), []byte(entry), 0o644); err != nil {
			t.Fatal(err)
		}

		cleanup, err := SetupEmulation(context.Background(), QemuConfig{}, root, "arm64", binfmtDir, t.TempDir(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cleanup != nil {
			t.Fatalf("expected nil cleanup when F flag is set")
		}
	})

	t.Run("non-F binfmt entry copies binary into chroot and cleans up", func(t *testing.T) {
		root := makeRoot(t, elf.EM_AARCH64)
		binfmtDir := t.TempDir()
		hostQemu := filepath.Join(t.TempDir(), "qemu-aarch64-static")
		if err := os.WriteFile(hostQemu, []byte("fake-qemu-bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		entry := "enabled\ninterpreter " + hostQemu + "\nflags: OC\n"
		if err := os.WriteFile(filepath.Join(binfmtDir, "qemu-aarch64"), []byte(entry), 0o644); err != nil {
			t.Fatal(err)
		}

		cleanup, err := SetupEmulation(context.Background(), QemuConfig{Destination: "/usr/bin/qemu-aarch64-static"}, root, "amd64", binfmtDir, t.TempDir(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cleanup == nil {
			t.Fatal("expected cleanup function for copied QEMU binary")
		}
		copied := filepath.Join(root, "usr", "bin", "qemu-aarch64-static")
		if _, err := os.Stat(copied); err != nil {
			t.Fatalf("expected copied qemu binary at %s: %v", copied, err)
		}
		if err := cleanup(); err != nil {
			t.Fatalf("cleanup failed: %v", err)
		}
		if _, err := os.Stat(copied); !os.IsNotExist(err) {
			t.Fatalf("expected qemu binary to be removed after cleanup")
		}
	})

	t.Run("embedded provider auto-registers binfmt_misc with :F", func(t *testing.T) {
		root := makeRoot(t, elf.EM_ARM)
		binfmtDir := t.TempDir()
		regPath := filepath.Join(binfmtDir, "register")
		if err := os.WriteFile(regPath, nil, 0o644); err != nil {
			t.Fatal(err)
		}

		provider := func(targetArch, cacheDir string) (string, error) {
			return "/cache/qemu/qemu-" + targetArch + "-static", nil
		}

		cleanup, err := SetupEmulation(context.Background(), QemuConfig{}, root, "amd64", binfmtDir, t.TempDir(), provider, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cleanup != nil {
			t.Fatalf("expected nil cleanup for :F registration")
		}
		regData, err := os.ReadFile(regPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(regData), ":qemu-arm:") || !strings.HasSuffix(string(regData), ":F") {
			t.Fatalf("unexpected binfmt registration: %q", string(regData))
		}
	})
}
