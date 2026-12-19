# Plan: Standalone Device Image Customizer (`imgbuild`)

## 1. Scope & Goals

`imgbuild` is a standalone Go CLI (`package main` at the module root, so `go install github.com/bcomnes/imgbuild@latest` installs the binary directly) built as a thin frontend over a clean, importable Go library API in `pkg/` (`package imgbuild`, plus public subpackages — no `internal/`).
It downloads existing flashable OS disk images (`x86_64`/`amd64`, `arm64`, and `armv7`/`arm` — such as Raspberry Pi OS, Ubuntu, Debian, Armbian, or custom `.img`/`.raw` builds), customizes them offline inside a Linux chroot, and saves ready-to-flash copies with optional compression and checksums.
It works on both **Linux** (natively) and **macOS** (via a self-contained Linux microVM powered by Apple's `Virtualization.framework`, with no Docker, Lima, Homebrew QEMU, or `sudo` required on macOS).

### Locked-In Design Decisions

- **Library-first architecture (following `goversion`)**: Implement all functionality behind a clean public Go library API under `pkg/` (`package imgbuild` and public subpackages, with no `internal/`), and keep the root `package main` CLI (`main.go`, `build_cli.go`, `validate_cli.go`, `version_cli.go`) strictly as a thin flag-parsing and I/O frontend over the library API.
- **Customize existing images only**: Drop brand-new image creation (`sfdisk`/`sgdisk` from scratch, `mkfs.*`, rootfs tarball assembly, and container rootfs tarball output).
- **First-class `x86_64` and ARM support**: Support customizing `x86_64` (`amd64`), `arm64` (`aarch64`), and `arm` (`armv7`) disk images on both `amd64` and `arm64` hosts, including both MBR (`dos`) and UEFI/GPT partition tables.
- **Native speed when arch matches, seamless emulation when cross-arch**: Skip emulation automatically whenever image arch matches the Linux host or macOS microVM (native `amd64` on `x86_64` Linux / Intel Mac; native `arm64` on Apple Silicon Mac / `arm64` Linux), and use `binfmt_misc` + QEMU user-mode (or optional Rosetta 2 for Linux on Apple Silicon when customizing `x86_64` images) when architectures differ.
- **Optional image resizing**: Support growing an existing `.img`/`.raw` file, repairing GPT backup headers when needed (`sgdisk -e`), expanding a target partition, and resizing its `ext*` filesystem before mounting and provisioning.
- **macOS execution model**: Self-contained ephemeral Linux microVM using Apple `Virtualization.framework` (`darwin`-only build tag), attaching the working `.img` directly as a VirtIO block device (`/dev/vda`) and sharing provisioning files read-only via VirtioFS.
- **Linux execution model**: Native execution in v1 using `losetup --partscan` (with automatic `kpartx` fallback in containers), `mount`, `chroot`, and `binfmt_misc` + QEMU user-mode emulation; the `Backend` interface keeps an opt-in Linux `/dev/kvm` microVM backend easy to add later without architectural changes.
- **Embedded runtime assets (`//go:embed`)**: Embed the Linux microVM `vmlinuz` + `initramfs.cpio.gz` (containing `parted`, `sgdisk`, `e2fsprogs`, `xz`, `qemu-*-static`, and the Linux guest `imgbuild`) directly into the macOS binary via `pkg/vmassets`, and embed compressed static `qemu-*-static` binaries directly into the Linux binary via `pkg/qemuassets` for offline cross-arch builds with automatic `binfmt_misc` registration (`:F` flag).
- **Output packaging**: Always save a cleanly synced and unmounted raw `.img`, plus optional post-unmount compression (`.img.gz`, `.img.xz`, or sparse `.img.tar.gz`) and checksum files (`.sha256` or `.md5`).
- **Config format**: Plain JSON with base config + `-var-file` overlay files + `-var key=value` CLI overrides and strict `${var}` interpolation.
- **Minimal dependencies**: Pure Go standard library on Linux (`CGO_ENABLED=0`); on macOS (`//go:build darwin`), use `github.com/Code-Hex/vz/v3` for `Virtualization.framework` bindings.

---

## 2. End-to-End Architecture

```mermaid
flowchart TD
    A["1. Load & validate JSON config + -var-file / -var overrides"] --> B["2. Download & verify base image (cache + checksum, or local file)"]
    B --> C["3. Decompress/extract working copy of raw .img"]
    C --> D{"Host OS / Backend"}

    D -- "Linux (native)" --> L1["4L. Optional grow .img + parted resizepart"]
    L1 --> L2["5L. Map loop device (losetup --partscan / kpartx fallback)"]
    L2 --> L3["6L. Optional e2fsck + resize2fs on expanded partition"]
    L3 --> L4["7L. Mount partitions, chroot virtual FSs, auto-detect arch/QEMU"]
    L4 --> L5["8L. Run provisioners (file copy, shell scripts/inline in chroot)"]
    L5 --> L6["9L. LIFO cleanup: remove QEMU -> fuser/umount chroot -> sync/umount -> detach loop"]

    D -- "macOS (Virtualization.framework microVM)" --> M1["4M. Materialize embedded kernel + initramfs to cache dir (offline)"]
    M1 --> M2["5M. Optional grow sparse .img via os.Truncate"]
    M2 --> M3["6M. Boot ephemeral Linux microVM: .img as /dev/vda, workspace via VirtioFS, NAT net"]
    M3 --> M4["7M. Guest imgbuild runs steps 4L-9L directly on /dev/vda (no losetup needed!)"]
    M4 --> M5["8M. Guest syncs, unmounts & powers off cleanly"]

    L6 --> P["10. Optional post-unmount compression (.img.gz / .img.xz / .img.tar.gz) & checksum"]
    M5 --> P
```

### Why Attaching the `.img` as `/dev/vda` on macOS Works So Well

- **Near-native disk I/O**: Passing the working `.img` directly through `VZVirtioBlockDeviceConfiguration` exposes `/dev/vda`, `/dev/vda1`, `/dev/vda2`, etc. straight to the guest Linux kernel without loop devices or copying the image across VirtioFS.
- **Native ARM64 speed on Apple Silicon**: An Apple Silicon Mac boots an `arm64` Linux microVM, so customizing 64-bit Raspberry Pi / ARM64 images runs directly on the host CPU with zero QEMU emulation overhead.
- **No `sudo` on macOS**: `Virtualization.framework` runs as a regular unprivileged user process on macOS (only requiring an ad-hoc `com.apple.security.virtualization` code-signature entitlement on the `imgbuild` binary).
- **Shared Go implementation**: Inside the microVM, the guest init runs `imgbuild --internal-guest` from the exact same Go codebase, sharing the partition mounting, resizing, chroot, QEMU/binfmt, and provisioning logic with native Linux.

---

## 3. Core Pipeline Details (Extracted & Simplified from `packer-plugin-builder-arm`)

1. **Download, Cache & Extract**
   - Supports `http://`, `https://` (with mirror fallback and optional `user_agent`), and local file paths.
   - Verifies checksums via stdlib `crypto/sha256`, `crypto/sha512`, or `crypto/md5`, supporting inline checksums (`sha256:<hex>`), remote checksum files (`checksum_url`), or `none` (with warning).
   - Caches downloaded base images under `<cache-dir>/images/` (resolved via `-cache-dir` -> `IMGBUILD_CACHE_DIR` -> `os.UserCacheDir()/imgbuild`, i.e., `~/Library/Caches/imgbuild/` on macOS and `$XDG_CACHE_HOME/imgbuild/` on Linux) using atomic `.part` writes and lockfiles; deletes and fails on checksum mismatch.
   - Extracts raw `.img`/`.raw` files from raw images (direct copy), `.gz` (stdlib `compress/gzip`), `.zip` (stdlib `archive/zip`), `.xz` / `.zst` (host `xz`/`zstd`, microVM `xz` on macOS when absent on host, or custom `unarchive_cmd`), verifying that extraction yields a single image file.
2. **Optional Resize & Expand**
   - Triggered when `image.size` is set and larger than the current image file.
   - Grows the raw image file via `os.Truncate` (no `qemu-img` dependency required).
   - For GPT images (common on UEFI `x86_64` and `arm64` images), relocates the backup GPT header to the new end of the disk (`sgdisk -e`) so `parted` runs cleanly without interactive `"Fix/Ignore?"` prompts.
   - Expands the partition marked `"expand": true` via `parted <device_or_img> ---pretend-input-tty resizepart <index> 100%` (validating that at most one partition is marked expandable).
   - After block device partition nodes exist (`/dev/loopNpX` on Linux or `/dev/vdaX` inside the macOS microVM), runs `e2fsck -f -p` (tolerating exit codes 0 and 1) followed by `resize2fs -f`.
3. **Block Device Mapping (Linux Native vs MicroVM Guest)**
   - **Linux host**: `losetup --find --partscan --show <image>`; prefers kernel `/dev/loopNpX` when present and falls back to `kpartx -av` (`/dev/mapper/loopNpX`) in container environments where udev does not populate `/dev/loopNp*`.
   - **macOS microVM guest**: Operates directly on `/dev/vda` (`partdev` = `/dev/vda<index>`), using `partprobe /dev/vda` after `parted` so partition sizes refresh immediately.
4. **Mount Partitions & Chroot Virtual Filesystems**
   - Sorts configured partitions in ascending `mountpoint` order (`/` before `/boot` or `/boot/firmware`), creates mount directories, and mounts each partition.
   - Mounts chroot virtual filesystems in ascending path order (defaults: `/proc`, `/sys`, `/dev`, `/dev/pts`, `/proc/sys/fs/binfmt_misc`, plus any `additional_chroot_mounts`).
   - Teardown runs in strict LIFO order even on error or `SIGINT`/`SIGTERM`: removes copied QEMU binary -> runs best-effort `fuser -k <mountpoint>` -> parses `/proc/mounts` and unmounts virtual FSs in reverse order with retries -> runs `sync` -> unmounts image partitions in reverse order -> detaches loop device (Linux) or powers off VM (macOS).
5. **Automatic Architecture Detection & Emulation Setup**
   - Inspects the ELF header (`e_machine`) of `<mountpoint>/bin/sh` (following relative symlinks inside the rootfs) to detect target architecture (`amd64`, `arm64`, `arm`, `riscv64`).
   - Compares detected architecture to the Linux execution environment's `runtime.GOARCH`:
     - **Same arch**: Skips emulation completely (runs natively — e.g., `x86_64` images on `x86_64` Linux/Intel Mac, `arm64` images on Apple Silicon/ARM64 Linux).
     - **Different arch**: Checks `/proc/sys/fs/binfmt_misc` for a matching registered interpreter (`qemu-x86_64-static`, `qemu-aarch64-static`, `qemu-arm-static`, or Apple Rosetta inside an Apple Silicon microVM for `x86_64`); if none is registered on Linux, materializes the embedded static `qemu-<arch>-static` binary to `<cache-dir>/qemu/<hash>/` and registers it in `/proc/sys/fs/binfmt_misc/register` with the `:F` (fix-binary) flag automatically; copies the interpreter binary into `<mountpoint>` only when an existing non-`F` registration is used.
   - Supports explicit `qemu.binary` override or `-no-qemu` flag.
6. **Provisioning**
   - Optional pre-chroot `host` commands (`$MOUNTPOINT`, `$IMAGE_PATH` substituted).
   - `file`: Direct host/guest copy of a file or directory into `<mountpoint>/<destination>` with optional octal `mode` and automatic parent directory creation.
   - `shell`: Executes either a `script` file or `inline` command list inside `chroot <mountpoint>` with sorted `env` variables, live stdout/stderr streaming, and automatic cleanup of the temporary script file.
7. **Post-Unmount Packaging**
   - Runs on the host after the image is completely unmounted and flushed.
   - Supports `output.compress`: `""` (raw `.img`), `"gz"` (pure Go `compress/gzip` -> `<path>.gz`), `"xz"` (`xz -T0` -> `<path>.xz`), or `"tar.gz"` (`tar --sparse -czf` -> `<path>.tar.gz`).
   - Supports `output.checksum`: `""`, `"sha256"`, or `"md5"` (written in standard `<hex>  <filename>` format via Go stdlib).
   - Supports `output.keep_raw`: whether to retain or delete the uncompressed `.img` when compression is enabled.

---

## 4. Simplified Configuration Format

Because `imgbuild` only customizes existing images, configs require no partition table types, start sectors, or filesystem creation options.
Base configs are standard JSON with `vars` and `${var}` interpolation, and flat JSON `-var-file` overlays override defaults cleanly.

### Example Config (`imgbuild.json`)

```json
{
  "vars": {
    "hostname": "my-pi",
    "username": "bret",
    "github_keys": "https://github.com/bcomnes.keys",
    "size": "4G",
    "img_url": "https://downloads.raspberrypi.com/raspios_lite_arm64/images/raspios_lite_arm64-2025-05-13/2025-05-13-raspios-bookworm-arm64-lite.img.xz",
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
    { "type": "file", "source": "files/firstboot.service", "destination": "/etc/systemd/system/firstboot.service" },
    { "type": "file", "source": "files/firstboot.sh", "destination": "/usr/local/sbin/firstboot.sh", "mode": "0755" },
    {
      "type": "shell",
      "script": "customize.sh",
      "env": {
        "HOSTNAME": "${hostname}",
        "USERNAME": "${username}",
        "GITHUB_KEYS": "${github_keys}"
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

### Example Host Override (`hosts/pi5.json`)

```json
{
  "hostname": "pi5-node-01",
  "img_name": "pi5-node-01.img",
  "size": "6G"
}
```

### CLI Usage

```console
# Validate config and inspect resolved plan (works without root on macOS & Linux)
imgbuild validate -var-file hosts/pi5.json imgbuild.json

# Build on macOS (no sudo needed; boots self-contained Virtualization.framework microVM)
imgbuild build -var-file hosts/pi5.json imgbuild.json

# Build on Linux (native losetup + mount + chroot)
sudo imgbuild build -var-file hosts/pi5.json imgbuild.json

# Print version
imgbuild version
```

---

## 5. Package & Repo Layout

Modeled after `goversion`: root `package main` is the thin CLI frontend (with `run(args, stdout, stderr) int` for clean CLI testing), and all reusable functionality lives in public subpackages under `pkg/` with no `internal/` directory.

```text
imgbuild/
├── main.go                      # package main — thin CLI dispatcher: run(args, stdout, stderr) int
├── doc.go                       # package main doc comment
├── version.go                   # package main — var Version = "dev"
├── build_cli.go                 # build subcommand flags -> calls imgbuild.LoadConfig + imgbuild.Build
├── validate_cli.go              # validate subcommand flags -> calls imgbuild.LoadConfig + imgbuild.Validate
├── version_cli.go               # version subcommand
├── guest_cli.go                 # hidden guest entrypoint -> calls imgbuild.RunGuest
├── main_test.go                 # CLI entrypoint & subcommand unit tests
├── entitlements.plist           # com.apple.security.virtualization for macOS ad-hoc codesign
├── pkg/                         # package imgbuild — primary public library API
│   ├── doc.go                   # package imgbuild doc comment
│   ├── config.go                # Config types, LoadConfig, var-file/var merging, ${var} expansion, Validate
│   ├── size.go                  # ParseSize for human-readable byte sizes (256M, 4G, 512MiB)
│   ├── exec.go                  # CommandRunner interface + default os/exec implementation
│   ├── runner.go                # Step runner with LIFO cleanup and signal/context cancellation
│   ├── download.go              # HTTP/local download, checksum verification, caching, archive extraction
│   ├── blockdev.go              # BlockDevice abstraction: loopback (Linux host) & /dev/vda (microVM guest)
│   ├── resize.go                # Sparse image grow, GPT backup header fix (sgdisk -e), parted, e2fsck/resize2fs
│   ├── mount.go                 # Partition mount/unmount with sync
│   ├── chroot.go                # Virtual FS mounts, /proc/mounts parsing, retry umount + fuser cleanup
│   ├── arch.go                  # ELF e_machine inspection of rootfs /bin/sh + QEMU/binfmt_misc setup
│   ├── provision.go             # Host hooks, file/dir copy, chroot shell script/inline runner
│   ├── output.go                # Post-unmount compression (.img.gz, .img.xz, .img.tar.gz) & checksums
│   ├── backend.go               # Backend interface (Linux native vs macOS microVM)
│   ├── backend_linux.go         # //go:build linux — native Linux backend
│   ├── backend_darwin.go        # //go:build darwin — Virtualization.framework microVM backend
│   ├── guest.go                 # RunGuest: guest-side execution on /dev/vda + VirtioFS job file
│   ├── build.go                 # Build(ctx, cfg, opts) (BuildResult, error) public orchestrator
│   ├── example_test.go          # Runnable library API examples for pkg.go.dev
│   ├── *_test.go                # Unit tests (run on both macOS and Linux via mock CommandRunner)
│   ├── vmassets/                # package vmassets (//go:build darwin) — //go:embed vmlinuz + initramfs (-tags embedassets)
│   ├── qemuassets/              # package qemuassets (//go:build linux) — //go:embed qemu-*-static (-tags embedassets)
│   └── assetbuilder/            # package assetbuilder — pure-Go Alpine APK + newc CPIO asset builder (no Docker)
└── vm/
    ├── buildassets/main.go      # CLI runner for pkg/assetbuilder (invoked by make assets)
    └── init                     # Tiny PID 1 init: mount /proc /sys /dev, binfmt_misc, run guest imgbuild, poweroff
```

### Library API Surface (`github.com/bcomnes/imgbuild/pkg`)

The root CLI calls only exported library types and functions in `pkg` (`package imgbuild`):

- `LoadConfig(path string, opts LoadOptions) (*Config, error)` — reads base JSON, merges `VarFiles` and `Vars`, expands `${var}` placeholders, and resolves relative paths.
- `Validate(cfg *Config) error` — checks config schema, partition/resize invariants, and source/output settings without requiring root or modifying disk.
- `Build(ctx context.Context, cfg *Config, opts BuildOptions) (*BuildResult, error)` — orchestrates download, extraction, platform `Backend` customization, and post-unmount packaging, returning output paths and checksums.
- `RunGuest(ctx context.Context, jobPath string, opts GuestOptions) error` — executes the Linux customization pipeline directly against `/dev/vda` inside the macOS microVM.
- Exported interfaces (`Backend`, `CommandRunner`) allow callers and tests to plug in custom backends or mock OS commands cleanly.

---

## 6. Embedded Runtime Assets & Cache Layout

To keep both macOS and Linux builds self-contained and offline-capable without committing binary blobs to git:

- **Embedded macOS microVM bundle (`pkg/vmassets`, `//go:build darwin && embedassets`)**:
  - Embeds per-arch `vmlinuz` (Alpine `linux-virt` kernel with VirtIO, `ext4`, `vfat`, and `binfmt_misc`) and `initramfs.cpio.gz` (Alpine rootfs containing Linux `imgbuild`, `parted`, `gptfdisk`, `e2fsprogs`, `dosfstools`, `util-linux`, `psmisc`, `xz`, `qemu-arm` / `qemu-aarch64` / `qemu-x86_64` static binaries, and `/init`) — ~25–35 MB compressed.
  - Because `VZLinuxBootLoader` requires filesystem paths, `imgbuild` extracts the embedded files once into `<cache-dir>/vm/<sha256>/` on first run (completely offline, instant on subsequent runs).
  - Guest `/init` mounts `/proc`, `/sys`, `/dev`, `/proc/sys/fs/binfmt_misc`, registers QEMU `binfmt_misc` entries with the `:F` flag (and optionally Rosetta 2 for `x86_64` when available on Apple Silicon), brings up `eth0` via DHCP over `VZNATNetworkDeviceAttachment`, mounts the VirtioFS share at `/mnt/host`, runs `imgbuild --internal-guest /mnt/host/.imgbuild-job.json`, forwards exit status, syncs, and powers off cleanly.
- **Embedded Linux QEMU binaries (`pkg/qemuassets`, `//go:build linux && embedassets`)**:
  - `linux/amd64` embeds compressed `qemu-aarch64-static` + `qemu-arm-static`; `linux/arm64` embeds compressed `qemu-x86_64-static` + `qemu-arm-static` (~5–8 MB compressed).
  - When a cross-arch image is customized on Linux and no `binfmt_misc` entry exists, `imgbuild` extracts the embedded binary to `<cache-dir>/qemu/<sha256>/` and registers it in `/proc/sys/fs/binfmt_misc/register` with the `:F` flag automatically.
- **Build & Git Hygiene (`-tags embedassets`)**:
  - `pkg/vmassets/assets/` and `pkg/qemuassets/assets/` are `.gitignore`d so binary blobs never enter git history.
  - `make assets` builds the reproducible assets in pure Go via `pkg/assetbuilder` (zero Docker required); `make build-embedded` compiles the root package with `-tags embedassets` (and on macOS runs ad-hoc `codesign --entitlements entitlements.plist --force -s -`).
  - Plain `go test ./...` compiles cleanly without `-tags embedassets` on any fresh checkout (and `-vm-kernel` / `-vm-initramfs` / `qemu.binary` remain available as overrides).
- **Cache directory resolution (`os.UserCacheDir()`)**:
  - Priority: `-cache-dir` flag -> `IMGBUILD_CACHE_DIR` env var -> OS default (`~/Library/Caches/imgbuild/` on macOS, `$XDG_CACHE_HOME/imgbuild/` on Linux).
  - Layout: `<cache-dir>/images/` (downloaded base OS images), `<cache-dir>/vm/<hash>/` (materialized embedded kernel/initramfs), `<cache-dir>/qemu/<hash>/` (materialized embedded static QEMU binaries).
- **Third-party licensing**:
  - Because the embedded Linux kernel, QEMU, `parted`, and `e2fsprogs` are GPLv2, include `THIRD_PARTY_LICENSES.md` and release notes documenting exact upstream Alpine/QEMU versions and source-offer links whenever distributing embedded release binaries.

---

## 7. Phased Implementation Plan

### Phase 1: Library Core (`pkg`), Config, Download & Root CLI Frontend
- Switch root package (`version.go`, `doc.go`, `main.go`) to `package main` with thin CLI subcommands (`build_cli.go`, `validate_cli.go`, `version_cli.go`, `guest_cli.go`) calling `github.com/bcomnes/imgbuild/pkg`.
- Implement `pkg/config.go` (`Config` types, `LoadConfig`, `-var-file`/`-var` merging, strict `${var}` interpolation, `Validate`), `pkg/size.go`, `pkg/exec.go`, and `pkg/runner.go`.
- Implement `pkg/download.go` (HTTP/local fetch, `md5`/`sha256`/`sha512` checksum & `checksum_url` verification, cache locking, `.img`/`.raw`/`.gz`/`.zip`/`.xz`/`.zst` extraction).
- Add unit tests in `pkg/` and root CLI tests (`main_test.go`) covering config, size parsing, download/cache/checksum flows, and CLI dispatch.

### Phase 2: Linux Image Customization Pipeline (`pkg`)
- Implement `pkg/blockdev.go` (`losetup --partscan` + automatic `kpartx` fallback, plus direct `/dev/vda` mode for microVM guest).
- Implement `pkg/resize.go` (`os.Truncate`, `sgdisk -e`, `parted resizepart`, `e2fsck -f -p`, `resize2fs -f`).
- Implement `pkg/mount.go`, `pkg/chroot.go`, `pkg/arch.go` (ELF arch detection + `binfmt_misc` / `F`-flag / QEMU copy & cleanup), and `pkg/provision.go` (`file`, `shell`, optional `host`).
- Implement `pkg/output.go` (post-unmount `.img.gz`, `.img.xz`, `.img.tar.gz`, and `.sha256`/`.md5` checksum generation).
- Implement `pkg/backend.go`, `pkg/backend_linux.go`, and `pkg/build.go` (`Build`, `BuildOptions`, `BuildResult`).
- Add comprehensive unit tests with a mock `CommandRunner` verifying command order, failure paths, and LIFO cleanup on both macOS and Linux.

### Phase 3: Embedded Assets & macOS Self-Contained MicroVM Backend (`Virtualization.framework`)
- Implement `pkg/guest.go` (`RunGuest` operating directly on `/dev/vda` with VirtioFS workspace).
- Create `pkg/assetbuilder`, `vm/buildassets`, `vm/init`, and `Makefile` `assets` target to build the reproducible Linux kernel + initramfs bundle (`arm64` and `amd64`) and static `qemu-*-static` binaries in pure Go without Docker.
- Implement `pkg/vmassets` (`//go:build darwin && embedassets`) and `pkg/qemuassets` (`//go:build linux && embedassets`) with hash-keyed offline materialization into `<cache-dir>/vm/<hash>/` and `<cache-dir>/qemu/<hash>/`, plus automatic Linux `binfmt_misc` registration (`:F` flag).
- Implement `pkg/backend_darwin.go` using `github.com/Code-Hex/vz/v3`:
  - Materialize embedded `vmlinuz` + `initramfs.cpio.gz` (with `-vm-kernel` / `-vm-initramfs` overrides for development).
  - Configure `VZLinuxBootLoader`, `VZVirtioBlockDeviceConfiguration` (working `.img`), `VZVirtioFileSystemDeviceConfiguration` (workspace), `VZNATNetworkDeviceAttachment`, optional `VZLinuxRosettaDirectoryShare` (on Apple Silicon), and serial console streaming + `SIGINT`/`SIGTERM` forwarding.
- Add `entitlements.plist`, `THIRD_PARTY_LICENSES.md`, and macOS ad-hoc `codesign` step in [Makefile](../Makefile).

### Phase 4: Integration Tests & Release Automation
- Add opt-in Linux privileged integration test (`//go:build integration`) in GitHub Actions (`ubuntu-latest`) that customizes a small test `.img` end-to-end (including resize, chroot provisioning, and compressed output).
- Add macOS integration verification (`macos-latest` / Apple Silicon) exercising the self-contained `Virtualization.framework` microVM on real `arm64` and `x86_64` `.img` files.
- Update release workflow to run `make assets` and publish self-contained `imgbuild` binaries (`darwin/arm64`, `darwin/amd64`, `linux/arm64`, `linux/amd64`) built with `-tags embedassets`.
