![imgbuild — Ready-to-flash Linux images](assets/imgbuild-opengraph.webp)

# imgbuild
[![Actions Status][action-img]][action-url]
[![PkgGoDev][pkg-go-dev-img]][pkg-go-dev-url]

[action-img]: https://github.com/bcomnes/imgbuild/actions/workflows/test.yml/badge.svg
[action-url]: https://github.com/bcomnes/imgbuild/actions/workflows/test.yml
[pkg-go-dev-img]: https://pkg.go.dev/badge/github.com/bcomnes/imgbuild/pkg
[pkg-go-dev-url]: https://pkg.go.dev/github.com/bcomnes/imgbuild/pkg

Standalone Go CLI and library for downloading existing flashable Linux disk images (`x86_64`, `arm64`, and `armv7`), customizing them offline inside a Linux chroot, and saving ready-to-flash copies with optional compression and checksums.
Works natively on **Linux** (with `sudo`), rootless on **Linux** inside a KVM microVM (`-backend=vm`), and rootless inside a self-contained **macOS** Linux microVM powered by Apple [`Virtualization.framework`](https://developer.apple.com/documentation/virtualization) (no [Docker](https://www.docker.com/), [Lima](https://lima-vm.io/), or host [QEMU](https://www.qemu.org/) installation required).

## Install

### Prebuilt Binaries ([GitHub Releases](https://github.com/bcomnes/imgbuild/releases))

Download a self-contained tarball for `linux/amd64`, `linux/arm64`, `darwin/arm64`, or `darwin/amd64` from the [GitHub Releases](https://github.com/bcomnes/imgbuild/releases) page, along with `SHA256SUMS.txt` for verification.
Each release binary is built with `-tags embedassets` (including the embedded Linux microVM and static QEMU interpreters), and macOS binaries are ad-hoc signed with the `com.apple.security.virtualization` entitlement.
If your browser quarantines a downloaded macOS archive, clear the quarantine attribute before running `imgbuild`:

```console
xattr -d com.apple.quarantine ./imgbuild
```

### [Homebrew](https://brew.sh/) (macOS & Linux)

```console
brew install bcomnes/tap/imgbuild
```

The [Homebrew formula](https://github.com/bcomnes/homebrew-tap/blob/master/Formula/imgbuild.rb) builds from the tagged source archive with embedded platform assets (the macOS microVM or Linux static QEMU interpreters) and applies the macOS [`Virtualization.framework`](https://developer.apple.com/documentation/virtualization) entitlements automatically.

### Go Tool (Project-Pinned)

Pin `imgbuild` in a Go 1.24+ repository's `go.mod`:

```console
go get -tool github.com/bcomnes/imgbuild@latest
go tool github.com/bcomnes/imgbuild validate imgbuild.json
```

On Linux (native architecture builds or with host `qemu-user-binfmt`), you can also build and invoke the pinned binary directly:

```console
go build -o ./imgbuild github.com/bcomnes/imgbuild
sudo -E ./imgbuild build imgbuild.json
```

For macOS builds, install via Homebrew or build with `make assets && make build-embedded` so the embedded microVM and `Virtualization.framework` entitlements are included.

### From Source (Go)

```console
go install github.com/bcomnes/imgbuild@latest
```

To build a fully self-contained offline binary with embedded microVM and QEMU assets using only the Go toolchain:

```console
go generate -tags embedassets ./...
go build -tags embedassets -o imgbuild .
```

On Linux, plain `go build .` / `go install` / `go tool` also works for `-backend=vm` without running `go generate` first by verifying and caching the Alpine guest and QEMU runner bundles under your cache directory on first run.

## CLI Usage

```console
# Write a starter config, then fill in the placeholders
imgbuild init

# Validate a config and variable overrides without modifying disk
imgbuild validate -var-file hosts/pi5.json

# Customize an image on macOS (unprivileged, boots embedded Linux microVM)
imgbuild build

# Customize an image on Linux (native losetup + mount + chroot)
sudo imgbuild build -var-file hosts/pi5.json

# Customize an image on Linux without sudo (rootless KVM microVM; requires /dev/kvm read/write access)
imgbuild build -backend=vm -var-file hosts/pi5.json

# Print version
imgbuild version
```

`imgbuild init` writes `imgbuild.json` in the current directory, or another file if you pass a path, and refuses to overwrite an existing file.
Fill in the source URL, checksum URL, and output image path under `vars`, and then adjust the partition index to match the source image.

See [examples/](./examples) for minimal configurations for [Arch Linux](https://archlinux.org/) (`x86_64`), [Arch Linux ARM](https://archlinuxarm.org/) for [Raspberry Pi 5 / CM5](https://www.raspberrypi.com/) (`arm64`), and [Alpine Linux](https://www.alpinelinux.org/) ARM (`arm64`).
For a full real-world image repository with host profiles, first-boot helpers, and GitHub Actions artifact builds, see [bcomnes/brets-os-images](https://github.com/bcomnes/brets-os-images).

Both `build` and `validate` use `imgbuild.json` in the current directory unless you pass a different config path.

### Cache management

Use `imgbuild cache` to inspect, list, measure, and prune cached artifacts stored under `-cache-dir`, `IMGBUILD_CACHE_DIR`, or the OS user cache directory (`~/Library/Caches/imgbuild` on macOS and `$XDG_CACHE_HOME/imgbuild` on Linux).
All subcommands manage only the five `imgbuild` subdirectories (`images`, `vm`, `qemu`, `qemu-system`, and `apk-cache`) and never remove unrelated files in the cache directory.

```console
# Print the resolved cache directory
imgbuild cache dir

# Show cache overview or inspect a single entry (with optional SHA-256)
imgbuild cache info
imgbuild cache info -checksum images/<key>-<file>

# Show size and entry statistics by category
imgbuild cache stats

# List cached entries (supports -type, -sort category|name|size|modified, and -json)
imgbuild cache list -sort size

# Preview or remove cached entries by category, age, or entry identifier
imgbuild cache clear -dry-run -older-than 30d
imgbuild cache clear -type images
imgbuild cache clear images/<key>-<file>
```

### Shell completion

Tab completion is available for local config paths and path flags such as `-var-file`.
The [Homebrew formula](https://github.com/bcomnes/homebrew-tap/blob/master/Formula/imgbuild.rb) installs the Bash and Zsh completion files automatically.
If Bash completion or Zsh’s `compinit` is enabled, no `imgbuild`-specific shell setup is needed.

For other installations, add the line for your shell to its startup file:

```bash
# Bash (~/.bashrc)
source <(imgbuild completion bash)
```

```zsh
# Zsh (~/.zshrc), after compinit has run
source <(imgbuild completion zsh)
```


### Example Configuration (`imgbuild.json`)

```json
{
  "vars": {
    "hostname": "my-pi",
    "size": "4G",
    "img_url": "https://downloads.raspberrypi.com/raspios_lite_arm64/images/.../raspios-bookworm-arm64-lite.img.xz",
    "img_name": "raspberry-pi-custom.img"
  },
  "source": {
    "urls": ["${img_url}"],
    "checksum_url": "${img_url}.sha256",
    "checksum_type": "sha256"
  },
  "image": {
    "path": "${img_name}",
    "size": "${size}",
    "partitions": [
      { "index": 1, "mountpoint": "/boot/firmware" },
      { "index": 2, "mountpoint": "/", "expand": true }
    ]
  },
  "provision": [
    { "type": "file", "source": "files/firstboot.sh", "destination": "/usr/local/sbin/firstboot.sh", "mode": "0755" },
    {
      "type": "shell",
      "script": "customize.sh",
      "env": {
        "HOSTNAME": "${hostname}"
      }
    }
  ],
  "output": {
    "compress": "xz",
    "checksum": "sha256",
    "keep_raw": false
  }
}
```

### Editor completion and JSON Schema

Add a top-level `$schema` property to `imgbuild.json` to enable completion and diagnostics in editors that support JSON Schema:

```json
"$schema": "https://raw.githubusercontent.com/bcomnes/imgbuild/v0/pkg/schema/imgbuild-v1.schema.json"
```

This URL serves the [v1 configuration schema](pkg/schema/imgbuild-v1.schema.json) for the `0.x` release line.
To use the schema for a specific `imgbuild` release, replace `v0` in the URL with that release's tag.
The CLI accepts `$schema` as editor metadata and never fetches it.

Use the bundled v1 schema to check the source JSON from the command line, including in CI:

```sh
imgbuild validate -schema imgbuild.json
```

This adds a structural check before the usual variable expansion and semantic validation, without downloading a schema or building an image.
Use `-var` and `-var-file` as usual for the resolved-config checks.
From Go, use `LoadOptions{CheckSchema: true}` when calling `LoadConfig` to opt into the same check.

## Flashing an image

`imgbuild` creates disk images but does not write them to a device.
Open the generated `.img` in one of these tools to write it to an SD card, USB drive, or other target disk:

- [Raspberry Pi Imager](https://github.com/raspberrypi/rpi-imager) (macOS, Linux, Windows): Select **Use custom** to flash your own image to a Raspberry Pi boot drive.
- [balenaEtcher](https://etcher.balena.io/) (macOS, Linux, Windows): Select **Flash from file** for a general-purpose image writer that verifies the write.
- [GNOME Disks](https://apps.gnome.org/DiskUtility/) (Linux): Select the target drive and choose **Restore Disk Image** from the drive menu.

If your flashing tool doesn't support the compressed output format, decompress it first and select the resulting `.img`.
Double-check the destination before flashing because writing a disk image overwrites the target drive.

## Library Usage

The CLI is a thin frontend over the public Go library in `github.com/bcomnes/imgbuild/pkg`.

```go
package main

import (
	"context"
	"fmt"
	"log"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
)

func main() {
	cfg, err := imgbuild.LoadConfig("imgbuild.json", imgbuild.LoadOptions{
		VarFiles: []string{"hosts/pi5.json"},
		Vars:     map[string]string{"hostname": "pi5-node-01"},
	})
	if err != nil {
		log.Fatal(err)
	}

	res, err := imgbuild.Build(context.Background(), cfg, imgbuild.BuildOptions{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Built:", res.OutputPath)
}
```

See full API docs on [PkgGoDev][pkg-go-dev-url].

## How It Works

Every `imgbuild` run starts and finishes on the host in pure Go, while the Linux filesystem manipulation and chroot provisioning happen natively on Linux or inside a short-lived Linux microVM on macOS.

```mermaid
flowchart TD
    A["Load config & -var / -var-file overrides"] --> B["Download & verify source image (cached)"]
    B --> C["Prepare raw disk image in pure Go (.img, .gz, .xz, .zst, .zip, .qcow2, or sparse new disk)"]
    C --> D{"Host OS"}

    D -->|Linux| L1["Attach loop device (losetup --partscan + udevadm settle, kpartx fallback)"]
    L1 --> L2["Grow/expand or partition & format disk"]
    L2 --> L3["Mount partitions & chroot filesystems (/dev, /proc, /sys, /etc/resolv.conf)"]
    L3 --> L4["Detect rootfs ELF arch; register embedded static QEMU via binfmt_misc (:F) if cross-arch"]

    D -->|macOS| M1["Stage provision files & job.json into temp VirtioFS dir"]
    M1 --> M2["Boot unprivileged Virtualization.framework microVM (embedded Alpine kernel + initramfs)"]
    M2 --> M3["Attach raw image as /dev/vda, mount VirtioFS shares, start NAT DHCP"]
    M3 --> M4["Register Apple Rosetta 2 (x86_64 on arm64) or static QEMU via binfmt_misc"]
    M4 --> M5["Run same Linux pipeline inside guest against /dev/vda"]

    L4 --> P["Copy files & run shell provisioners inside chroot"]
    M5 --> P
    P --> U["LIFO cleanup: restore resolv.conf, unmount chroot & partitions, sync, detach/poweroff"]
    U --> O["Optional pure-Go compression (.gz, .xz, .zst) & checksum (.sha256, .sha512, .md5)"]
```

### Linux

On Linux, `imgbuild` supports two backends:

- **`-backend=native` (default):** Customizes the disk image directly on the host using standard kernel features (`sudo` or `CAP_SYS_ADMIN` is required for loop devices, mounts, and `chroot`).
  Useful in CI environments that do not expose `/dev/kvm`.
- **`-backend=vm` (rootless KVM):** Boots the same ephemeral Alpine Linux microVM used on macOS via `/dev/kvm` and a bundled or auto-cached Alpine musl QEMU runner—no `sudo`, host loop devices, host mounts, Docker, or host QEMU installation required.
  Your user only needs read/write access to `/dev/kvm` (typically membership in the `kvm` group, e.g. `sudo usermod -aG kvm "$USER"` followed by a new login session).
  Note that inside `-backend=vm`, `host_setup` commands run inside the guest VM (with `$IMAGE_PATH` set to `/dev/vda`), host-path `chroot.additional_mounts` bind mounts and host `qemu.binary` paths are not exposed into the guest, custom `source.unarchive_cmd` runs on the host for `image.method="existing"` and in the guest for `image.method="new"`, and `output.compress="tar.gz"` still invokes host `tar --sparse`.

1. **Fetch & unpack**: Downloads and caches the source image, verifies its checksum, and extracts `.gz`, `.xz`, `.zst`, `.zip`, or [QCOW2](https://www.qemu.org/docs/master/interop/qcow2.html) files to a raw `.img` in pure Go (or creates a sparse `.img` when `image.method` is `"new"`).
2. **Attach & resize**: Maps the raw image with `losetup --find --partscan --show` and waits for `udevadm settle` so partition nodes are ready (falling back to `partprobe` and `kpartx` inside containers).
   Depending on your config, it either expands an existing partition (`sgdisk`, `parted`, `e2fsck`, `resize2fs`) or partitions and formats a new disk (`sfdisk`/`sgdisk`, `mkfs.*`).
3. **Prepare the chroot**: Mounts the target partitions along with `/dev`, `/dev/pts`, `/proc`, [`binfmt_misc`](https://docs.kernel.org/admin-guide/binfmt-misc.html), and `/sys`, and temporarily wires up the host's `/etc/resolv.conf` (restoring the original file or symlink afterward).
4. **Auto-emulate if cross-arch**: Reads an ELF binary inside the image to detect its architecture.
   If it differs from the host, `imgbuild` automatically extracts and registers its embedded static [QEMU user-mode](https://www.qemu.org/docs/master/user/main.html) binary (`qemu-*-static`) with [`binfmt_misc`](https://docs.kernel.org/admin-guide/binfmt-misc.html) (`:F`), so ARM images build on `x86_64` hosts (and vice versa) with zero host QEMU setup.
5. **Provision & package**: Copies files and runs your shell scripts inside `chroot`, tears down every mount in strict reverse (LIFO) order even on error or `Ctrl-C`, and optionally compresses and checksums the output image.

### macOS

On macOS, `imgbuild` works completely unprivileged—no `sudo`, [Docker](https://www.docker.com/), [Lima](https://lima-vm.io/), or Homebrew [QEMU](https://www.qemu.org/) required.

1. **Prepare on the host**: Runs the same pure-Go download, checksum verification, extraction, and optional image growth directly on macOS, then copies your provision files and job config into a temporary staging folder.
2. **Boot an ephemeral microVM**: Materializes its embedded [Alpine Linux](https://www.alpinelinux.org/) kernel and `initramfs` and boots a tiny Linux microVM via Apple's [`Virtualization.framework`](https://developer.apple.com/documentation/virtualization) (using [`Code-Hex/vz`](https://github.com/Code-Hex/vz) and the [`com.apple.security.virtualization`](https://developer.apple.com/documentation/bundleresources/entitlements/com.apple.security.virtualization) entitlement).
   The raw `.img` is attached directly as `/dev/vda`, your staged files are shared over [VirtioFS](https://virtio-fs.gitlab.io/), and the guest gets VirtIO NAT networking, entropy, and a live serial console.
3. **Run the same Linux pipeline**: Inside the VM, PID 1 loads filesystem drivers (`ext4`, `btrfs`, `xfs`, `vfat`), configures DHCP, and enables [Apple Rosetta 2 for Linux](https://developer.apple.com/documentation/virtualization/running-intel-binaries-in-linux-vms) for `x86_64` images on Apple Silicon (or embedded static QEMU for `armv7` and Intel Macs).
   It then runs the exact same Linux customization pipeline directly against `/dev/vda`.
4. **Power off & package**: Once provisioning finishes, the guest syncs, unmounts cleanly, writes its result status back over [VirtioFS](https://virtio-fs.gitlab.io/), and shuts down immediately.
   Back on macOS, `imgbuild` optionally compresses and checksums the finished image.

## Lineage

`imgbuild` grew out of two earlier projects to replace [HashiCorp Packer](https://developer.hashicorp.com/packer) and [Docker](https://www.docker.com/)-based image builds with a single standalone Go binary and library:

- **[mkaczanowski/packer-plugin-builder-arm](https://github.com/mkaczanowski/packer-plugin-builder-arm)**: Inspired the core Linux customization pipeline—downloading and verifying images, loop-mounting partitions, resizing filesystems, registering `binfmt_misc`/QEMU interpreters, and running file and shell provisioners in a chroot.
- **[bcomnes/raspi-packer](https://github.com/bcomnes/raspi-packer)**: Originated the layered `-var-file` host overlays, bootstrap workflows, and first-boot helpers, expanded here to support `x86_64`, `arm64`, and `armv7` images on both native Linux and an unprivileged macOS microVM.

## License

MIT (see [LICENSE](./LICENSE) and [THIRD_PARTY_LICENSES.md](./THIRD_PARTY_LICENSES.md) for embedded runtime components).

## Mascot

![imgbuild courier gopher carrying a microSD card](assets/imgbuild-gopher-courier.webp)
