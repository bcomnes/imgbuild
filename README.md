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

## Lineage

`imgbuild` was extracted from [mkaczanowski/packer-plugin-builder-arm](https://github.com/mkaczanowski/packer-plugin-builder-arm) and [bcomnes/raspi-packer](https://github.com/bcomnes/raspi-packer) to replace HashiCorp Packer and Docker-based workflows with a single standalone Go binary and library.
Its core image preparation pipeline—downloading and verifying upstream images, attaching loop devices, resizing partitions, mounting chroot virtual filesystems, registering cross-architecture `binfmt_misc`/QEMU interpreters, and running file and shell provisioners—is modeled on `packer-plugin-builder-arm`.
Its configuration layering (`-var-file` host overlays), example bootstrap scripts, and first-boot utilities (`resizerootfs`, `mac-host`) originate from `raspi-packer`, expanded to support `x86_64`, `arm64`, and `armv7` images across both native Linux and an unprivileged macOS `Virtualization.framework` microVM.

## License

MIT (see [LICENSE](./LICENSE) and [THIRD_PARTY_LICENSES.md](./THIRD_PARTY_LICENSES.md) for embedded runtime components).

## Mascot

![imgbuild courier gopher carrying a microSD card](assets/imgbuild-gopher-courier.webp)
