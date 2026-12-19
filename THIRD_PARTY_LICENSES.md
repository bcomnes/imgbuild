# Third-Party Licenses

`imgbuild` itself is licensed under the MIT License (see [LICENSE](./LICENSE)).

When built with `-tags embedassets` (`make assets && make build-embedded`), the standalone release binary embeds open-source Linux runtime components built from [vm/Dockerfile](./vm/Dockerfile):

- **Linux kernel (`linux-virt` from Alpine Linux 3.21)** — GNU General Public License v2.0 (GPL-2.0-only).
  Upstream source packages are published by Alpine Linux at <https://pkgs.alpinelinux.org/package/v3.21/main/x86_64/linux-virt> and <https://kernel.org/>.
- **QEMU user-mode static emulators (`qemu-user-static` from Ubuntu 24.04)** — GNU General Public License v2.0 (GPL-2.0-only).
  Upstream source packages are published by Ubuntu at <https://packages.ubuntu.com/noble/qemu-user-static> and <https://www.qemu.org/>.
- **GNU Parted, e2fsprogs, BusyBox, gptfdisk, util-linux, psmisc, dosfstools, XZ Utils, Zstandard** (from Alpine Linux 3.21) — GPL-2.0 / GPL-3.0 / BSD / public domain.
  Exact package versions are pinned via the Alpine Linux 3.21 repository in [vm/Dockerfile](./vm/Dockerfile) and their corresponding sources are available at <https://pkgs.alpinelinux.org/>.
- **Go dependencies**:
  - `github.com/Code-Hex/vz/v3` (macOS builds only) — MIT License.
  - `github.com/Code-Hex/go-infinity-channel` (macOS builds only) — MIT License.
