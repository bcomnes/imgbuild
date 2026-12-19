package assetbuilder

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// BuildOptions configures pure-Go embedded asset generation.
type BuildOptions struct {
	// RepoRoot is the imgbuild repository root containing go.mod and vm/init.
	RepoRoot string
	// Arch is the target Go architecture ("arm64" or "amd64").
	Arch string
	// OutputDir is the destination directory for generated files.
	OutputDir string
	// CacheDir optionally caches downloaded Alpine .apk packages across runs.
	CacheDir string
	// AlpineMirror overrides DefaultAlpineMirror.
	AlpineMirror string
	// AlpineVersion overrides DefaultAlpineVersion.
	AlpineVersion string
	// HTTPClient optionally overrides the HTTP client.
	HTTPClient *http.Client
	// Log receives progress messages.
	Log io.Writer
}

func (o *BuildOptions) defaults() (mirror, version, alpineArch string, err error) {
	mirror = o.AlpineMirror
	if mirror == "" {
		mirror = DefaultAlpineMirror
	}
	version = o.AlpineVersion
	if version == "" {
		version = DefaultAlpineVersion
	}
	switch o.Arch {
	case "arm64":
		alpineArch = "aarch64"
	case "amd64":
		alpineArch = "x86_64"
	default:
		return "", "", "", fmt.Errorf("unsupported target arch %q (expected arm64 or amd64)", o.Arch)
	}
	return mirror, version, alpineArch, nil
}

func qemuPackagesForHostArch(goArch string) []string {
	if goArch == "arm64" {
		return []string{"qemu-x86_64", "qemu-arm"}
	}
	return []string{"qemu-aarch64", "qemu-arm"}
}

// BuildVMBundle builds vmlinuz and initramfs.cpio.gz in opts.OutputDir for opts.Arch
// entirely in Go without Docker.
func BuildVMBundle(ctx context.Context, opts BuildOptions) error {
	mirror, version, alpineArch, err := opts.defaults()
	if err != nil {
		return err
	}
	if opts.RepoRoot == "" {
		return fmt.Errorf("RepoRoot must be set")
	}
	if opts.OutputDir == "" {
		return fmt.Errorf("OutputDir must be set")
	}

	logf(opts.Log, "Building VM bundle for linux/%s (%s %s)\n", opts.Arch, version, alpineArch)

	// 1. Cross-compile Linux guest imgbuild binary using local Go toolchain.
	guestBin, err := crossCompileGuest(ctx, opts.RepoRoot, opts.Arch, opts.Log)
	if err != nil {
		return err
	}

	// 2. Read PID 1 init script.
	initScript, err := os.ReadFile(filepath.Join(opts.RepoRoot, "vm", "init"))
	if err != nil {
		return fmt.Errorf("read vm/init: %w", err)
	}

	// 3. Fetch Alpine APKINDEX and resolve dependencies.
	logf(opts.Log, "Fetching Alpine %s APKINDEX (%s)\n", version, alpineArch)
	idx, err := FetchAPKIndex(ctx, opts.HTTPClient, mirror, version, alpineArch, []string{"main", "community"}, opts.CacheDir)
	if err != nil {
		return err
	}

	rootPkgs := append([]string{
		"linux-virt",
		"busybox-static",
		"ca-certificates-bundle",
		"dosfstools",
		"e2fsprogs",
		"e2fsprogs-extra",
		"sgdisk",
		"sfdisk",
		"libarchive-tools",
		"iproute2-minimal",
		"kmod",
		"mount",
		"parted",
		"psmisc",
		"umount",
		"util-linux-misc",
		"xz",
		"zstd",
	}, qemuPackagesForHostArch(opts.Arch)...)

	pkgs, err := idx.ResolveDependencies(rootPkgs)
	if err != nil {
		return fmt.Errorf("resolve Alpine dependencies: %w", err)
	}
	logf(opts.Log, "Resolved %d Alpine packages\n", len(pkgs))

	// 4. Download packages and populate in-memory CPIO initramfs + extract vmlinuz.
	cpio := NewCPIOBuilder()
	for _, dir := range []string{"bin", "sbin", "usr/bin", "usr/sbin", "usr/local/bin", "etc", "proc", "sys", "dev", "tmp", "run", "mnt/host", "mnt/rosetta", "lib/modules"} {
		cpio.AddDir(dir, 0o755)
	}

	var kernelBytes []byte
	for _, pkg := range pkgs {
		logf(opts.Log, "  downloading %s (%s)\n", pkg.Filename(), pkg.Repo)
		apkData, err := DownloadAPK(ctx, opts.HTTPClient, mirror, version, alpineArch, pkg, opts.CacheDir)
		if err != nil {
			return err
		}

		err = ExtractAPK(apkData, func(hdr *tar.Header, data []byte) error {
			name := cleanCPIOName(hdr.Name)
			// Extract kernel separately; do not include /boot inside initramfs.
			if name == "boot/vmlinuz-virt" && hdr.Typeflag == tar.TypeReg {
				kernelBytes = append([]byte(nil), data...)
				return nil
			}
			if strings.HasPrefix(name, "boot/") || strings.HasPrefix(name, "usr/share/doc/") || strings.HasPrefix(name, "usr/share/man/") {
				return nil
			}

			switch hdr.Typeflag {
			case tar.TypeDir:
				cpio.AddDir(name, uint32(hdr.Mode))
			case tar.TypeReg:
				cpio.AddFile(name, uint32(hdr.Mode), data)
			case tar.TypeSymlink:
				cpio.AddSymlink(name, hdr.Linkname)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("extract %s: %w", pkg.Filename(), err)
		}
	}

	if len(kernelBytes) == 0 {
		return fmt.Errorf("boot/vmlinuz-virt not found in linux-virt package")
	}

	// Apple Virtualization.framework on arm64 expects an uncompressed raw ARM64 Linux Image.
	if opts.Arch == "arm64" {
		unwrapped, err := unwrapARM64Kernel(kernelBytes)
		if err != nil {
			return fmt.Errorf("unwrap arm64 vmlinuz: %w", err)
		}
		kernelBytes = unwrapped
	}

	// Wire busybox.static -> /bin/busybox and /bin/sh so /init can run and install all applets.
	if cpio.Has("bin/busybox.static") {
		cpio.AddSymlink("bin/busybox", "busybox.static")
		cpio.AddSymlink("bin/sh", "busybox.static")
	}

	// Symlink Alpine qemu-<arch> binaries to qemu-<arch>-static expected by vm/init.
	for _, q := range []string{"x86_64", "aarch64", "arm"} {
		if cpio.Has("usr/bin/qemu-" + q) {
			cpio.AddSymlink("usr/bin/qemu-"+q+"-static", "qemu-"+q)
		}
	}

	// Add udhcpc DHCP hook script so eth0 receives an IP and DNS via NAT.
	udhcpcScript := `#!/bin/sh
case "$1" in
  bound|renew)
    ip addr flush dev "$interface"
    ip addr add "$ip/$mask" dev "$interface"
    [ -n "$router" ] && ip route replace default via "$router" dev "$interface"
    : > /etc/resolv.conf
    for d in $dns; do echo "nameserver $d" >> /etc/resolv.conf; done
    ;;
esac
`
	cpio.AddFile("usr/share/udhcpc/default.script", 0o755, []byte(udhcpcScript))

	// Add guest imgbuild binary and PID 1 /init script.
	cpio.AddFile("usr/local/bin/imgbuild", 0o755, guestBin)
	cpio.AddFile("init", 0o755, initScript)

	// 5. Write vmlinuz and initramfs.cpio.gz.
	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return err
	}

	kernelOut := filepath.Join(opts.OutputDir, "vmlinuz")
	if err := os.WriteFile(kernelOut, kernelBytes, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", kernelOut, err)
	}

	initramfsOut := filepath.Join(opts.OutputDir, "initramfs.cpio.gz")
	logf(opts.Log, "Writing compressed initramfs %s\n", initramfsOut)
	if err := writeCPIOFileGZ(cpio, initramfsOut); err != nil {
		return fmt.Errorf("write %s: %w", initramfsOut, err)
	}

	logf(opts.Log, "Built VM bundle in %s\n", opts.OutputDir)
	return nil
}

// BuildQemuBundle downloads Alpine static QEMU user-mode binaries for host opts.Arch
// and writes gzip-compressed qemu-*-static.gz files into opts.OutputDir without Docker.
func BuildQemuBundle(ctx context.Context, opts BuildOptions) error {
	mirror, version, alpineArch, err := opts.defaults()
	if err != nil {
		return err
	}
	if opts.OutputDir == "" {
		return fmt.Errorf("OutputDir must be set")
	}

	logf(opts.Log, "Building QEMU bundle for linux/%s (%s %s)\n", opts.Arch, version, alpineArch)
	idx, err := FetchAPKIndex(ctx, opts.HTTPClient, mirror, version, alpineArch, []string{"main", "community"}, opts.CacheDir)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return err
	}

	for _, pkgName := range qemuPackagesForHostArch(opts.Arch) {
		pkg, ok := idx.ByName[pkgName]
		if !ok {
			return fmt.Errorf("package %q not found in Alpine %s (%s)", pkgName, version, alpineArch)
		}
		logf(opts.Log, "  downloading %s (%s)\n", pkg.Filename(), pkg.Repo)
		apkData, err := DownloadAPK(ctx, opts.HTTPClient, mirror, version, alpineArch, pkg, opts.CacheDir)
		if err != nil {
			return err
		}

		wantFile := "usr/bin/" + pkgName
		var binData []byte
		err = ExtractAPK(apkData, func(hdr *tar.Header, data []byte) error {
			if cleanCPIOName(hdr.Name) == wantFile && hdr.Typeflag == tar.TypeReg {
				binData = append([]byte(nil), data...)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("extract %s: %w", pkg.Filename(), err)
		}
		if len(binData) == 0 {
			return fmt.Errorf("%s not found in %s", wantFile, pkg.Filename())
		}

		outPath := filepath.Join(opts.OutputDir, pkgName+"-static.gz")
		if err := writeGZFile(outPath, binData); err != nil {
			return fmt.Errorf("write %s: %w", outPath, err)
		}
		logf(opts.Log, "  wrote %s\n", outPath)
	}
	return nil
}

func crossCompileGuest(ctx context.Context, repoRoot, goArch string, log io.Writer) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "imgbuild-guest-build-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outBin := filepath.Join(tmpDir, "imgbuild")
	logf(log, "Cross-compiling Linux guest binary (GOOS=linux GOARCH=%s)\n", goArch)
	cmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w", "-o", outBin, ".")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+goArch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("cross-compile guest imgbuild: %w: %s", err, bytes.TrimSpace(out))
	}
	return os.ReadFile(outBin)
}

func writeCPIOFileGZ(cpio *CPIOBuilder, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	gw, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		_ = f.Close()
		return err
	}
	if _, err := cpio.WriteTo(gw); err != nil {
		_ = gw.Close()
		_ = f.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func writeGZFile(dst string, data []byte) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	gw, err := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err != nil {
		_ = f.Close()
		return err
	}
	if _, err := gw.Write(data); err != nil {
		_ = gw.Close()
		_ = f.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func logf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, format, args...)
}

// unwrapARM64Kernel converts an Alpine arm64 vmlinuz (plain gzip or Linux EFI zboot "zimg")
// into a raw uncompressed ARM64 Linux Image required by Apple Virtualization.framework.
func unwrapARM64Kernel(data []byte) ([]byte, error) {
	// Case 1: Linux EFI zboot container (header: "MZ\x00\x00zimg", payload offset at [8:12], size at [12:16], algo at [24:32]).
	if len(data) >= 32 && string(data[4:8]) == "zimg" {
		offset := binary.LittleEndian.Uint32(data[8:12])
		size := binary.LittleEndian.Uint32(data[12:16])
		if uint64(offset)+uint64(size) > uint64(len(data)) {
			return nil, fmt.Errorf("invalid zimg payload bounds (offset=%d size=%d len=%d)", offset, size, len(data))
		}
		algo := strings.TrimRight(string(data[24:32]), "\x00")
		payload := data[offset : offset+size]
		switch algo {
		case "gzip":
			gr, err := gzip.NewReader(bytes.NewReader(payload))
			if err != nil {
				return nil, fmt.Errorf("open zimg gzip payload: %w", err)
			}
			out, err := io.ReadAll(gr)
			_ = gr.Close()
			if err != nil {
				return nil, fmt.Errorf("read zimg gzip payload: %w", err)
			}
			return out, nil
		default:
			return nil, fmt.Errorf("unsupported zimg compression %q", algo)
		}
	}

	// Case 2: Raw gzip-compressed Image.
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("open gzip kernel: %w", err)
		}
		out, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil {
			return nil, fmt.Errorf("read gzip kernel: %w", err)
		}
		return out, nil
	}

	// Case 3: Already an uncompressed ARM64 Image.
	return data, nil
}
