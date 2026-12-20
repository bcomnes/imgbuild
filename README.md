![imgbuild — Ready-to-flash Linux images](assets/imgbuild-opengraph.webp)

# imgbuild
[![Actions Status][action-img]][action-url]
[![PkgGoDev][pkg-go-dev-img]][pkg-go-dev-url]

[action-img]: https://github.com/bcomnes/imgbuild/actions/workflows/test.yml/badge.svg
[action-url]: https://github.com/bcomnes/imgbuild/actions/workflows/test.yml
[pkg-go-dev-img]: https://pkg.go.dev/badge/github.com/bcomnes/imgbuild/pkg
[pkg-go-dev-url]: https://pkg.go.dev/github.com/bcomnes/imgbuild/pkg

Standalone Go CLI and library for downloading existing flashable Linux disk images (`x86_64`, `arm64`, and `armv7`), customizing them offline inside a Linux chroot, and saving ready-to-flash copies with optional compression and checksums.
Works natively on **Linux** and inside a self-contained **macOS** Linux microVM powered by Apple `Virtualization.framework` (no Docker, Lima, Homebrew QEMU, or `sudo` needed on macOS).

## Install

### Homebrew (macOS & Linux)

```console
brew install bcomnes/tap/imgbuild
```

The Homebrew formula builds from the tagged source archive with embedded platform assets (the macOS microVM or Linux static QEMU interpreters) and applies the macOS `Virtualization.framework` entitlements automatically.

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

To build a fully self-contained binary with embedded macOS microVM (`vmlinuz` + `initramfs`) and Linux static QEMU assets:

```console
make assets
make build-embedded
```

## CLI Usage

```console
# Validate a config and variable overrides without modifying disk
imgbuild validate -var-file hosts/pi5.json imgbuild.json

# Customize an image on macOS (unprivileged, boots embedded Linux microVM)
imgbuild build -var-file hosts/pi5.json imgbuild.json

# Customize an image on Linux (native losetup + mount + chroot)
sudo imgbuild build -var-file hosts/pi5.json imgbuild.json

# Print version
imgbuild version
```

See [examples/](./examples) for minimal configurations for Arch Linux (`x86_64`), Arch Linux ARM for Raspberry Pi 5 / CM5 (`arm64`), and Alpine Linux ARM (`arm64`).
For a full real-world image repository with host profiles, first-boot helpers, and GitHub Actions artifact builds, see [bcomnes/brets-os-images](https://github.com/bcomnes/brets-os-images).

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

On Linux, `imgbuild` runs the customization pipeline directly on the host (requiring `sudo` or `CAP_SYS_ADMIN` for loop devices, mounts, and `chroot`).
First, it downloads and caches the upstream image, verifies its checksum, and extracts `.gz`, `.xz`, `.zst`, `.zip`, or `.qcow2` inputs into a raw `.img` file in pure Go (or creates a sparse `.img` file when `image.method` is `"new"`).
Next, it attaches the raw image with `losetup --find --partscan --show`, waits for `udevadm settle` and openable partition nodes (falling back to `partprobe` and `kpartx` when loop partition nodes are unavailable, such as in containers), and either resizes an existing partition (`sgdisk -e`, `parted`, `e2fsck`, `resize2fs`) or partitions and formats a new disk (`sfdisk`/`sgdisk`, `mkfs.*`).
It then mounts the target partitions, bind-mounts `/dev`, `/dev/pts`, `/proc`, `binfmt_misc`, and `/sys`, temporarily installs the host's `/etc/resolv.conf` (preserving symlinks), and inspects an ELF binary in the rootfs to detect the target architecture.
If the image architecture differs from the host, `imgbuild` checks `/proc/sys/fs/binfmt_misc` (mounting it if needed) and automatically extracts and registers its embedded static `qemu-*-static` interpreter with the kernel `:F` flag so chroot execution works without copying QEMU into the target image.
Finally, it copies provisioned files and runs each shell script inside `chroot`, tears everything down in strict LIFO order even on failure or `SIGINT`, and optionally compresses and hashes the finished image.

### macOS

On macOS, `imgbuild` requires no `sudo`, Docker, Lima, or Homebrew QEMU.
It performs the same host-side download, checksum verification, pure-Go extraction, and optional file growth, then stages the resolved job JSON and referenced provision files into a temporary directory shared over VirtioFS.
Using Apple's `Virtualization.framework` (via `github.com/Code-Hex/vz/v3` and the `com.apple.security.virtualization` entitlement), `imgbuild` materializes its embedded Alpine Linux kernel and `initramfs` into the cache directory and boots a minimal, ephemeral Linux microVM with the raw `.img` attached directly as a VirtIO block device (`/dev/vda`), VirtIO NAT networking, VirtIO entropy, and a live serial console (`hvc0`).
Inside the microVM, PID 1 (`vm/init`) loads filesystem modules (`ext4`, `btrfs`, `xfs`, `vfat`), brings up DHCP networking, registers Apple Rosetta 2 for `x86_64` guests on Apple Silicon (falling back to embedded static QEMU for `armv7` or Intel hosts), and runs the exact same Linux `imgbuild` pipeline directly against `/dev/vda`.
When provisioning finishes, the guest syncs, unmounts everything cleanly, writes its structured result status to VirtioFS, and powers off immediately, after which the macOS host compresses and checksums the customized image.

## Lineage

`imgbuild` was extracted from [mkaczanowski/packer-plugin-builder-arm](https://github.com/mkaczanowski/packer-plugin-builder-arm) and [bcomnes/raspi-packer](https://github.com/bcomnes/raspi-packer) to replace HashiCorp Packer and Docker-based workflows with a single standalone Go binary and library.
Its core image preparation pipeline—downloading and verifying upstream images, attaching loop devices, resizing partitions, mounting chroot virtual filesystems, registering cross-architecture `binfmt_misc`/QEMU interpreters, and running file and shell provisioners—is modeled on `packer-plugin-builder-arm`.
Its configuration layering (`-var-file` host overlays), example bootstrap scripts, and first-boot utilities (`resizerootfs`, `mac-host`) originate from `raspi-packer`, expanded to support `x86_64`, `arm64`, and `armv7` images across both native Linux and an unprivileged macOS `Virtualization.framework` microVM.

## License

MIT (see [LICENSE](./LICENSE) and [THIRD_PARTY_LICENSES.md](./THIRD_PARTY_LICENSES.md) for embedded runtime components).

## Mascot

![imgbuild courier gopher carrying a microSD card](assets/imgbuild-gopher-courier.webp)
