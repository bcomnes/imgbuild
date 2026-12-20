# Examples

Minimal, generic `imgbuild` configurations showing how to customize existing cloud/disk images and assemble flashable ARM images from upstream rootfs tarballs.
For a complete real-world repository using `imgbuild` with multi-host profiles, `etckeeper`, first-boot resize/hostname helpers, and GitHub Actions artifact builds, see [bcomnes/brets-os-images](https://github.com/bcomnes/brets-os-images).

## Available Examples

- **[alpine-arm64](./alpine-arm64)**: Downloads the official Alpine Linux `arm64` `.qcow2` image, converts it in pure Go, expands the GPT root partition, and installs `openssh`/`sudo` with an admin user.
- **[archlinux-x86_64](./archlinux-x86_64)**: Downloads the official `Arch-Linux-x86_64-basic.qcow2` image, converts it in pure Go, mounts its btrfs root, upgrades packages, and configures `sshd` and an admin user.
- **[archlinux-arm-rpi5](./archlinux-arm-rpi5)**: Assembles a flashable Raspberry Pi 5 / CM5 disk image from the upstream Arch Linux ARM `aarch64` rootfs tarball (`image.method: "new"`), swaps in `linux-rpi-16k` and the official Raspberry Pi bootloader, and includes a sample `-var-file` override in [hosts/cm5.json](./archlinux-arm-rpi5/hosts/cm5.json).

## Usage

Validate any example without root or disk changes:

```console
imgbuild validate examples/alpine-arm64/imgbuild.json
imgbuild validate examples/archlinux-x86_64/imgbuild.json
imgbuild validate -var-file examples/archlinux-arm-rpi5/hosts/cm5.json examples/archlinux-arm-rpi5/imgbuild.json
```

Override defaults at build time with `-var` or `-var-file` (for example, to inject SSH keys from GitHub and set a custom hostname):

```console
imgbuild build \
  -var hostname=my-pi5 \
  -var username=alice \
  -var ssh_keys_url=https://github.com/alice.keys \
  examples/archlinux-arm-rpi5/imgbuild.json
```
