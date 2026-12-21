package assetbuilder

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rsa"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// BuildOptions configures pure-Go embedded asset generation.
type BuildOptions struct {
	// RepoRoot is the imgbuild repository root containing go.mod and vm/init.
	// Optional when GuestBinary and InitScript are provided directly.
	RepoRoot string
	// Arch is the target Go architecture ("arm64" or "amd64").
	Arch string
	// OutputDir is the destination directory for generated files.
	OutputDir string
	// CacheDir optionally caches downloaded Alpine .apk packages and APKINDEX files across runs.
	CacheDir string
	// AlpineMirror overrides DefaultAlpineMirror.
	AlpineMirror string
	// AlpineVersion overrides DefaultAlpineVersion.
	AlpineVersion string
	// GuestBinary optionally provides the prebuilt Linux imgbuild guest binary,
	// skipping go cross-compilation when non-empty.
	GuestBinary []byte
	// InitScript optionally provides the PID 1 /init script bytes instead of reading vm/init from RepoRoot.
	InitScript []byte
	// Index optionally provides an already-fetched verified APKIndex to avoid redundant fetches.
	Index *APKIndex
	// APKIndexKeys optionally overrides DefaultAlpineKeys for RSA signature verification.
	APKIndexKeys map[string]*rsa.PublicKey
	// APKIndexTTL optionally overrides DefaultAPKIndexTTL for cached APKINDEX revalidation.
	APKIndexTTL time.Duration
	// HTTPClient optionally overrides the HTTP client.
	HTTPClient *http.Client
	// Log receives progress messages.
	Log io.Writer
}

func (o *BuildOptions) defaults() (mirror, version, alpineArch string, err error) {
	mirror = cmp.Or(o.AlpineMirror, DefaultAlpineMirror)
	version = cmp.Or(o.AlpineVersion, DefaultAlpineVersion)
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

func (o *BuildOptions) fetchIndex(ctx context.Context, mirror, version, alpineArch string) (*APKIndex, error) {
	if o.Index != nil {
		return o.Index, nil
	}
	return FetchAPKIndexWithOptions(ctx, mirror, version, alpineArch, []string{"main", "community"}, FetchAPKIndexOptions{
		HTTPClient: o.HTTPClient,
		CacheDir:   o.CacheDir,
		Keys:       o.APKIndexKeys,
		TTL:        o.APKIndexTTL,
		Log:        o.Log,
	})
}

func qemuPackagesForHostArch(goArch string) []string {
	if goArch == "arm64" {
		return []string{"qemu-x86_64", "qemu-arm"}
	}
	return []string{"qemu-aarch64", "qemu-arm"}
}

func qemuSystemBinaryForHostArch(goArch string) (string, error) {
	switch goArch {
	case "amd64":
		return "qemu-system-x86_64", nil
	case "arm64":
		return "qemu-system-aarch64", nil
	default:
		return "", fmt.Errorf("unsupported target arch %q (expected arm64 or amd64)", goArch)
	}
}

// BuildVMBundle builds vmlinuz and initramfs.cpio.gz in opts.OutputDir for opts.Arch
// entirely in Go without Docker.
// On arm64, vmlinuz is stored as a gzip-compressed raw ARM64 Linux Image (unwrapped from EFI zboot)
// so embedded binaries stay compact and vmassets.Materialize can decompress it cleanly on disk.
func BuildVMBundle(ctx context.Context, opts BuildOptions) error {
	mirror, version, alpineArch, err := opts.defaults()
	if err != nil {
		return err
	}
	if opts.OutputDir == "" {
		return fmt.Errorf("OutputDir must be set")
	}

	logf(opts.Log, "Building VM bundle for linux/%s (%s %s)\n", opts.Arch, version, alpineArch)

	// 1. Obtain Linux guest imgbuild binary.
	guestBin := opts.GuestBinary
	if len(guestBin) == 0 {
		if opts.RepoRoot == "" {
			return fmt.Errorf("RepoRoot or GuestBinary must be set")
		}
		guestBin, err = crossCompileGuest(ctx, opts.RepoRoot, opts.Arch, opts.Log)
		if err != nil {
			return err
		}
	}

	// 2. Obtain PID 1 init script.
	initScript := opts.InitScript
	if len(initScript) == 0 {
		if opts.RepoRoot == "" {
			return fmt.Errorf("RepoRoot or InitScript must be set")
		}
		initScript, err = os.ReadFile(filepath.Join(opts.RepoRoot, "vm", "init"))
		if err != nil {
			return fmt.Errorf("read vm/init: %w", err)
		}
	}

	// 3. Fetch verified Alpine APKINDEX and resolve dependencies.
	logf(opts.Log, "Fetching Alpine %s APKINDEX (%s)\n", version, alpineArch)
	idx, err := opts.fetchIndex(ctx, mirror, version, alpineArch)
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
	for _, dir := range []string{"bin", "sbin", "usr/bin", "usr/sbin", "usr/local/bin", "etc", "proc", "sys", "dev", "tmp", "run", "mnt/host", "mnt/source", "mnt/rosetta", "lib/modules"} {
		cpio.AddDir(dir, 0o755)
	}

	var kernelBytes []byte
	type pkgFile struct {
		mode uint32
		data []byte
	}
	type pkgHardLink struct {
		name   string
		target string
	}
	for _, pkg := range pkgs {
		logf(opts.Log, "  downloading %s (%s)\n", pkg.Filename(), pkg.Repo)
		apkData, err := DownloadAPK(ctx, opts.HTTPClient, mirror, version, alpineArch, pkg, opts.CacheDir)
		if err != nil {
			return err
		}

		pkgFiles := make(map[string]pkgFile)
		var hardLinks []pkgHardLink

		err = ExtractAPK(apkData, func(hdr *tar.Header, data []byte) error {
			name := cleanCPIOName(hdr.Name)
			// Extract kernel separately; do not include /boot inside initramfs.
			if name == "boot/vmlinuz-virt" && hdr.Typeflag == tar.TypeReg {
				kernelBytes = append([]byte(nil), data...)
				return nil
			}
			if hdr.Typeflag == tar.TypeReg {
				pkgFiles[name] = pkgFile{mode: uint32(hdr.Mode), data: data}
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
			case tar.TypeLink:
				hardLinks = append(hardLinks, pkgHardLink{name: name, target: cleanCPIOName(hdr.Linkname)})
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("extract %s: %w", pkg.Filename(), err)
		}
		for _, hl := range hardLinks {
			if target, ok := pkgFiles[hl.target]; ok {
				cpio.AddFile(hl.name, target.mode, target.data)
			}
		}
	}

	if len(kernelBytes) == 0 {
		return fmt.Errorf("boot/vmlinuz-virt not found in linux-virt package")
	}

	// Unwrap Alpine's arm64 EFI zboot container to a raw ARM64 Linux Image, then gzip-compress
	// the raw Image so embedded binaries stay compact (vmassets.Materialize decompresses it).
	if opts.Arch == "arm64" {
		unwrapped, err := unwrapARM64Kernel(kernelBytes)
		if err != nil {
			return fmt.Errorf("unwrap arm64 vmlinuz: %w", err)
		}
		compressed, err := gzipBytes(unwrapped)
		if err != nil {
			return fmt.Errorf("compress arm64 vmlinuz: %w", err)
		}
		kernelBytes = compressed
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
	if err := writeFileAtomic(kernelOut, kernelBytes, 0o644); err != nil {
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
	idx, err := opts.fetchIndex(ctx, mirror, version, alpineArch)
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

// BuildQemuSystemBundle downloads Alpine's qemu-system-<arch> binary together with its
// musl dynamic loader, transitive shared libraries, and minimal BIOS/firmware ROMs,
// packing them into qemu-system.tar.zst inside opts.OutputDir for distro-independent
// execution via ld-musl --library-path.
func BuildQemuSystemBundle(ctx context.Context, opts BuildOptions) error {
	mirror, version, alpineArch, err := opts.defaults()
	if err != nil {
		return err
	}
	if opts.OutputDir == "" {
		return fmt.Errorf("OutputDir must be set")
	}
	qemuBin, err := qemuSystemBinaryForHostArch(opts.Arch)
	if err != nil {
		return err
	}

	logf(opts.Log, "Building QEMU system runner bundle for linux/%s (%s %s)\n", opts.Arch, version, alpineArch)
	idx, err := opts.fetchIndex(ctx, mirror, version, alpineArch)
	if err != nil {
		return err
	}

	rootPkgs := []string{qemuBin}
	if opts.Arch == "amd64" {
		if _, ok := idx.ByName["seabios"]; ok {
			rootPkgs = append(rootPkgs, "seabios")
		}
	}

	pkgs, err := idx.ResolveDependencies(rootPkgs)
	if err != nil {
		return fmt.Errorf("resolve Alpine QEMU system dependencies: %w", err)
	}
	logf(opts.Log, "Resolved %d Alpine packages for %s\n", len(pkgs), qemuBin)

	type tarEntry struct {
		hdr  tar.Header
		data []byte
	}
	var entries []tarEntry
	seen := make(map[string]int)

	addEntry := func(name string, hdr tar.Header, data []byte) {
		hdr.Name = name
		hdr.Uid = 0
		hdr.Gid = 0
		hdr.Uname = ""
		hdr.Gname = ""
		hdr.ModTime = time.Unix(0, 0).UTC()
		if idx, exists := seen[name]; exists {
			entries[idx] = tarEntry{hdr: hdr, data: data}
			return
		}
		seen[name] = len(entries)
		entries = append(entries, tarEntry{hdr: hdr, data: data})
	}

	hasQemuBin := false
	hasMuslLoader := false
	wantLoader := fmt.Sprintf("lib/ld-musl-%s.so.1", alpineArch)

	type qemuPkgFile struct {
		mode int64
		data []byte
	}
	type qemuHardLink struct {
		name   string
		target string
	}

	for _, pkg := range pkgs {
		logf(opts.Log, "  downloading %s (%s)\n", pkg.Filename(), pkg.Repo)
		apkData, err := DownloadAPK(ctx, opts.HTTPClient, mirror, version, alpineArch, pkg, opts.CacheDir)
		if err != nil {
			return err
		}

		pkgFiles := make(map[string]qemuPkgFile)
		var hardLinks []qemuHardLink

		err = ExtractAPK(apkData, func(hdr *tar.Header, data []byte) error {
			name := cleanCPIOName(hdr.Name)
			if hdr.Typeflag == tar.TypeReg {
				pkgFiles[name] = qemuPkgFile{mode: hdr.Mode & 0o777, data: data}
			}
			if !shouldIncludeQemuSystemFile(name, qemuBin) {
				return nil
			}
			switch hdr.Typeflag {
			case tar.TypeDir:
				addEntry(name, tar.Header{
					Typeflag: tar.TypeDir,
					Mode:     hdr.Mode & 0o777,
				}, nil)
			case tar.TypeReg:
				if name == "usr/bin/"+qemuBin {
					hasQemuBin = true
				}
				if name == wantLoader {
					hasMuslLoader = true
				}
				copied := append([]byte(nil), data...)
				addEntry(name, tar.Header{
					Typeflag: tar.TypeReg,
					Mode:     hdr.Mode & 0o777,
					Size:     int64(len(copied)),
				}, copied)
			case tar.TypeSymlink:
				linkname, normErr := normalizeBundleSymlink(name, hdr.Linkname)
				if normErr != nil {
					return normErr
				}
				if name == wantLoader {
					hasMuslLoader = true
				}
				addEntry(name, tar.Header{
					Typeflag: tar.TypeSymlink,
					Mode:     0o777,
					Linkname: linkname,
				}, nil)
			case tar.TypeLink:
				hardLinks = append(hardLinks, qemuHardLink{name: name, target: cleanCPIOName(hdr.Linkname)})
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("extract %s: %w", pkg.Filename(), err)
		}
		for _, hl := range hardLinks {
			target, ok := pkgFiles[hl.target]
			if !ok {
				continue
			}
			if hl.name == "usr/bin/"+qemuBin {
				hasQemuBin = true
			}
			if hl.name == wantLoader {
				hasMuslLoader = true
			}
			copied := append([]byte(nil), target.data...)
			addEntry(hl.name, tar.Header{
				Typeflag: tar.TypeReg,
				Mode:     target.mode,
				Size:     int64(len(copied)),
			}, copied)
		}
	}

	if !hasQemuBin {
		return fmt.Errorf("usr/bin/%s not found in resolved Alpine packages", qemuBin)
	}
	if !hasMuslLoader {
		return fmt.Errorf("%s not found in resolved Alpine packages", wantLoader)
	}

	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return err
	}

	outPath := filepath.Join(opts.OutputDir, "qemu-system.tar.zst")
	logf(opts.Log, "Writing compressed QEMU system bundle %s (%d entries)\n", outPath, len(entries))

	tmp, err := os.CreateTemp(opts.OutputDir, ".qemu-system-*.tar.zst")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	zw, err := zstd.NewWriter(tmp, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		_ = tmp.Close()
		return err
	}
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := tw.WriteHeader(&e.hdr); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			_ = tmp.Close()
			return err
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				_ = tw.Close()
				_ = zw.Close()
				_ = tmp.Close()
				return err
			}
		}
	}
	if err := tw.Close(); err != nil {
		_ = zw.Close()
		_ = tmp.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return err
	}
	cleanup = false

	logf(opts.Log, "Built QEMU system bundle in %s\n", outPath)
	return nil
}

func shouldIncludeQemuSystemFile(name, qemuBin string) bool {
	if name == "" {
		return false
	}
	if name == "usr/bin" || name == "usr/bin/"+qemuBin {
		return true
	}
	if name == "lib" || strings.HasPrefix(name, "lib/") || name == "usr/lib" || strings.HasPrefix(name, "usr/lib/") {
		// Exclude static archives, build metadata, and unrelated scripting/introspection files.
		if strings.HasSuffix(name, ".a") || strings.HasSuffix(name, ".la") {
			return false
		}
		for _, skip := range []string{
			"usr/lib/pkgconfig/",
			"usr/lib/cmake/",
			"usr/lib/girepository-",
			"usr/lib/python",
			"usr/lib/perl",
			"usr/lib/gio/modules/",
			"usr/lib/systemd/",
		} {
			if strings.HasPrefix(name, skip) {
				return false
			}
		}
		return true
	}
	if name == "usr/share/seabios" || strings.HasPrefix(name, "usr/share/seabios/") {
		return true
	}
	if name == "usr/share/qemu" || strings.HasPrefix(name, "usr/share/qemu/") {
		if strings.HasPrefix(name, "usr/share/qemu/keymaps") ||
			strings.HasPrefix(name, "usr/share/qemu/firmware") ||
			strings.HasPrefix(name, "usr/share/qemu/dtb") ||
			strings.HasPrefix(name, "usr/share/qemu/edk2-") {
			return false
		}
		base := filepath.Base(name)
		if name == "usr/share/qemu" {
			return true
		}
		// Keep BIOS, Linux direct-boot, and VirtIO option ROMs needed by x86_64/aarch64 KVM guests.
		for _, keepPrefix := range []string{
			"bios",
			"linuxboot",
			"kvmvapic",
			"qboot",
			"pvh",
			"efi-virtio",
			"pxe-virtio",
			"vgabios",
		} {
			if strings.HasPrefix(base, keepPrefix) {
				return true
			}
		}
		return false
	}
	return false
}

// normalizeBundleSymlink converts absolute symlink targets inside an Alpine package into
// clean relative paths within the bundle root and rejects targets that escape or point at root.
func normalizeBundleSymlink(entryPath, linkname string) (string, error) {
	if linkname == "" {
		return "", fmt.Errorf("symlink %q has empty target", entryPath)
	}
	var resolved string
	if path.IsAbs(linkname) {
		resolved = strings.TrimPrefix(path.Clean(linkname), "/")
	} else {
		resolved = path.Clean(path.Join(path.Dir(entryPath), linkname))
	}
	if resolved == "" || resolved == "." || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return "", fmt.Errorf("symlink %q target %q escapes bundle root", entryPath, linkname)
	}
	if path.IsAbs(linkname) {
		rel, err := filepath.Rel(filepath.FromSlash(path.Dir(entryPath)), filepath.FromSlash(resolved))
		if err != nil {
			return "", fmt.Errorf("resolve relative symlink for %q -> %q: %w", entryPath, linkname, err)
		}
		return filepath.ToSlash(rel), nil
	}
	return linkname, nil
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

func gzipBytes(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gw.Write(data); err != nil {
		_ = gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCPIOFileGZ(cpio *CPIOBuilder, dst string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".initramfs-*.cpio.gz")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	gw, err := gzip.NewWriterLevel(tmp, gzip.BestCompression)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := cpio.WriteTo(gw); err != nil {
		_ = gw.Close()
		_ = tmp.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeGZFile(dst string, data []byte) error {
	compressed, err := gzipBytes(data)
	if err != nil {
		return err
	}
	return writeFileAtomic(dst, compressed, 0o644)
}

func logf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, format, args...)
}

// unwrapARM64Kernel converts an Alpine arm64 vmlinuz (plain gzip or Linux EFI zboot "zimg")
// into a raw uncompressed ARM64 Linux Image required by Apple Virtualization.framework and QEMU.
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
