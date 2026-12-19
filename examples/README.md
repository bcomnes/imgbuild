# Examples

Ready-to-use `imgbuild` configurations for customizing Arch Linux (`x86_64`), Arch Linux ARM for Raspberry Pi 5 / CM5 (`arm64`), and Alpine Linux ARM (`arm64`) with personal SSH keys, user setup, mDNS, and first-boot helpers.

## Available Examples

- **[archlinux-arm-rpi5](./archlinux-arm-rpi5)**: Builds a flashable Raspberry Pi 5 / CM5 image from the upstream Arch Linux ARM `aarch64` rootfs tarball (`image.method: "new"`), installing `linux-rpi-16k`, `raspberrypi-bootloader`, `etckeeper`, `resizerootfs`, `mac-host`, and `throttle.sh`.
- **[archlinux-x86_64](./archlinux-x86_64)**: Downloads the official `Arch-Linux-x86_64-basic.qcow2` image, converts it in pure Go, expands the GPT root partition, and customizes it with `pacman`, `etckeeper`, mDNS, and SSH keys.
- **[alpine-arm64](./alpine-arm64)**: Downloads the official `nocloud_alpine-3.21.7-aarch64-uefi-tiny-r0.qcow2` image, converts it in pure Go, expands the GPT root partition, and customizes it with `apk`, `etckeeper`, OpenRC `resizerootfs`/`mac-host` first-boot services, OpenSSH key-only auth, `doas`/`sudo`, and Avahi mDNS.

## Quick Usage

Validate any example without root or disk changes:

```console
imgbuild validate examples/archlinux-x86_64/imgbuild.json
imgbuild validate -var-file examples/alpine-arm64/hosts/alpine-arm64.json examples/alpine-arm64/imgbuild.json
imgbuild validate -var-file examples/archlinux-arm-rpi5/hosts/raspi5-aarch64.json examples/archlinux-arm-rpi5/imgbuild.json
```

Build on macOS (unprivileged, using the embedded microVM binary from `make assets-vm-arm64 && make build-embedded`) or Linux (with `sudo`):

```console
imgbuild build -var-file examples/archlinux-arm-rpi5/hosts/raspi5-aarch64.json examples/archlinux-arm-rpi5/imgbuild.json
imgbuild build examples/archlinux-x86_64/imgbuild.json
imgbuild build -var-file examples/alpine-arm64/hosts/alpine-arm64.json examples/alpine-arm64/imgbuild.json
```
