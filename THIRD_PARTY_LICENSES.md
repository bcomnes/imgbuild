# Third-Party Licenses

`imgbuild` itself is licensed under the MIT License (see [LICENSE](./LICENSE)).

When built with `-tags embedassets` (`make assets && make build-embedded`), the standalone release binary embeds open-source Linux runtime components assembled in pure Go by [pkg/assetbuilder](./pkg/assetbuilder):

- **Linux kernel (`linux-virt` from Alpine Linux 3.21)** — GNU General Public License v2.0 (GPL-2.0-only).
  Upstream source packages are published by Alpine Linux at <https://pkgs.alpinelinux.org/package/v3.21/main/x86_64/linux-virt> and <https://kernel.org/>.
- **QEMU user-mode static emulators (`qemu-aarch64`, `qemu-arm`, `qemu-x86_64` from Alpine Linux 3.21)** — GNU General Public License v2.0 (GPL-2.0-only).
  Upstream source packages are published by Alpine Linux at <https://pkgs.alpinelinux.org/packages?name=qemu-*&branch=v3.21> and <https://www.qemu.org/>.
- **GNU Parted, e2fsprogs, BusyBox, gptfdisk, util-linux, psmisc, dosfstools, XZ Utils, Zstandard** (from Alpine Linux 3.21) — GPL-2.0 / GPL-3.0 / BSD / public domain.
  Exact package versions are resolved from the Alpine Linux 3.21 repository in [pkg/assetbuilder](./pkg/assetbuilder) and their corresponding sources are available at <https://pkgs.alpinelinux.org/>.
- **Go dependencies**:
  - `github.com/lima-vm/go-qcow2reader` — Apache License 2.0.
  - `github.com/klauspost/compress` — BSD-3-Clause / Apache License 2.0.
  - `github.com/ulikunitz/xz` — BSD-3-Clause License.
  - `github.com/Code-Hex/vz/v3` (macOS builds only) — MIT License.
  - `github.com/Code-Hex/go-infinity-channel` (macOS builds only) — MIT License.
