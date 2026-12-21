# Third-Party Licenses

`imgbuild` itself is licensed under the MIT License (see [LICENSE](./LICENSE)).

When built with `-tags embedassets` (`go generate -tags embedassets ./... && go build -tags embedassets .`) or when auto-caching Alpine runtime assets on first run, `imgbuild` assembles open-source Linux runtime components in pure Go via [pkg/assetbuilder](./pkg/assetbuilder) from Alpine Linux 3.25:

- **Linux kernel (`linux-virt` from Alpine Linux 3.25)** — GNU General Public License v2.0 (GPL-2.0-only).
  Upstream source packages are published by Alpine Linux at <https://pkgs.alpinelinux.org/package/v3.25/main/x86_64/linux-virt> and <https://kernel.org/>.
- **QEMU user-mode static emulators (`qemu-aarch64`, `qemu-arm`, `qemu-x86_64` from Alpine Linux 3.25)** — GNU General Public License v2.0 (GPL-2.0-only) and LGPL-2.1-only.
  Upstream source packages are published by Alpine Linux at <https://pkgs.alpinelinux.org/packages?name=qemu-*&branch=v3.25> and <https://www.qemu.org/>.
- **QEMU system emulators and runtime dependencies (`qemu-system-x86_64`, `qemu-system-aarch64`, `seabios`, `musl`, `libslirp`, `glib`, and transitive Alpine libraries from Alpine Linux 3.25)** — GPL-2.0-only / LGPL-2.1-only / LGPL-3.0-or-later / MIT / BSD-3-Clause.
  Upstream source packages are published by Alpine Linux at <https://pkgs.alpinelinux.org/packages?name=qemu-system-*&branch=v3.25> and <https://www.qemu.org/>.
- **GNU Parted, e2fsprogs, BusyBox, gptfdisk, util-linux, psmisc, dosfstools, libarchive, XZ Utils, Zstandard** (from Alpine Linux 3.25) — GPL-2.0 / GPL-3.0 / BSD / public domain.
  Exact package versions are resolved from the signed Alpine Linux 3.25 repository in [pkg/assetbuilder](./pkg/assetbuilder) and their corresponding sources are available at <https://pkgs.alpinelinux.org/>.
- **Go dependencies**:
  - `github.com/lima-vm/go-qcow2reader` — Apache License 2.0.
  - `github.com/klauspost/compress` — BSD-3-Clause / Apache License 2.0.
  - `github.com/santhosh-tekuri/jsonschema/v6` — Apache License 2.0.
  - `github.com/ulikunitz/xz` — BSD-3-Clause License.
  - `github.com/Code-Hex/vz/v3` (macOS builds only) — MIT License.
  - `github.com/Code-Hex/go-infinity-channel` (macOS builds only) — MIT License.
