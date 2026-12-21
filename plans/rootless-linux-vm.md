# Plan: Rootless Linux VM backend

## Progress

Implemented on branch `plan-rootless-linux-vm` (PR #2) with `linux/amd64` rootless KVM, `linux/arm64` build/asset verification, native Linux integration, and macOS VM smoke testing passing.
Remaining before merging/changing defaults:
- [ ] Verify live `linux/arm64` KVM execution on a bare-metal ARM64 Linux host or self-hosted ARM64 runner (GitHub-hosted `ubuntu-24.04-arm` lacks `/dev/kvm`; keep `-backend=native` as the Linux default until verified).
- [ ] Optional: add an explicit CLI smoke step in `scripts/ci-integration-kvm-linux.sh` invoking `./imgbuild-plain build -backend=vm` directly (to exercise static `os.Executable()` reuse and cache-key refresh on upgrade end-to-end, in addition to `go test -tags kvmintegration`).
- [ ] Follow-up after merge/release: update the external `bcomnes/homebrew-tap` formula so Linux Homebrew builds use `go generate -tags embedassets ./...`.

## Goal

Let a Linux user with access to `/dev/kvm` customize a disk image without `sudo`, host loop devices, host mounts, or external runtime dependencies such as host QEMU, `virtiofsd`, or Docker.
Keep the entire build inside the standard Go toolchain (`go generate` + `go build`) with no external C/Rust build steps or manual pre-build downloads.
Reuse the macOS VM's guest provisioning pipeline so the same config works with either backend.
Keep native Linux builds as the default until the VM backend has been exercised on both `amd64` and `arm64`.

## Proposed interface

- [x] `imgbuild build -backend=vm imgbuild.json` selects a KVM-backed guest on Linux (using the bundled or cached Alpine QEMU runner) or the existing `Virtualization.framework` VM on macOS.
- [x] `-backend=native` explicitly selects the existing Linux path and is rejected on macOS.
- [x] Omitting `-backend` preserves existing defaults (`native` on Linux, `vm` on macOS).
- [x] Go callers can continue selecting a backend through `BuildOptions.Backend` or resolve a named backend through `ResolveBackend` in `pkg`.
- [x] Generalize `-vm-kernel` and `-vm-initramfs` (and `BuildOptions.VMKernel` / `VMInitramfs`) to apply to both macOS and Linux VM backends, and reject them when `-backend=native` is explicitly selected.
- [x] Add `Preflight(ctx context.Context, cfg *Config, opts BuildOptions) error` directly to `Backend` and invoke it in `Build` before `FetchSource` or image creation/extraction.
- [x] Pre-flight checks report unsupported platforms or architectures, invalid flag combinations, and inaccessible KVM before downloading or modifying an image.
- [x] Check KVM access by opening `/dev/kvm` with `O_RDWR` (not just `os.Stat`) so missing `/dev/kvm` is distinguished from permission denied (`EACCES`/`EPERM`).
- [x] Never change host permissions, invoke `sudo`, or fall back silently to software virtualization.

## 1. Bundle Alpine QEMU in pure Go and prove the Linux VM guest

- [x] Extend `pkg/assetbuilder` (`BuildQemuSystemBundle`) to assemble a self-contained, distro-independent Alpine QEMU system bundle (`qemu-system-x86_64` for `amd64`, `qemu-system-aarch64` for `arm64`) in pure Go from the pinned Alpine release branch:
  - Resolve `qemu-system-<arch>` and its transitive Alpine musl `.so` dependencies (including `musl`, `libslirp` for `-netdev user`, and core runtime libraries) plus the minimal `share/qemu` BIOS/firmware files needed for direct kernel boot.
  - Strip unneeded docs, manpages, keymaps, and unused ROMs, and pack the bundle as `qemu-system.tar.zst` (~16 MB on `amd64`).
  - Invoke QEMU through its own bundled musl dynamic loader (`<dir>/lib/ld-musl-<arch>.so.1 --library-path <dir>/lib:<dir>/usr/lib <dir>/usr/bin/qemu-system-<arch> -L <dir>/usr/share/qemu ...`) so it runs identically on any glibc or musl Linux distro without host QEMU.
- [x] Verify the Alpine guest kernel and initramfs boot cleanly under KVM with the bundled QEMU on `linux/amd64` (measured ~3s per VM boot, 92 MB self-contained embedded Linux binary, zero host QEMU):
  - Writable raw disk attached with explicit `format=raw,cache=writeback` as `/dev/vda`.
  - `virtio-serial` + `virtconsole` (`console=hvc0`) with `-nodefaults -display none -monitor none` and pipe stdin so QEMU never alters host TTY state or traps `Ctrl-C`.
  - Unprivileged user-mode networking (`-netdev user` via bundled `libslirp`) with no inbound port forwarding and verified guest DNS (`nslookup`).
  - Virtio-9p transport (`-fsdev local,security_model=none,...` with `readonly=on` for `/mnt/source`), avoiding `virtiofsd` and `tmpfs` xattr issues.
  - Updated `vm/init` to load `9p`, `9pnet`, and `9pnet_virtio`, select `virtiofs` (macOS default) vs `9p` (`msize=1048576`) via `imgbuild.fs=<transport>` on `/proc/cmdline`, and trap `EXIT` to sync/unmount/`poweroff -f` cleanly.
  - Boot QEMU with `-no-reboot` and `panic=-1`, keeping `/mnt/host`, `/mnt/source`, and `GuestJob` unchanged.
- [ ] Verify live KVM boot on a bare-metal `linux/arm64` KVM host (build, asset generation, unit tests, and missing-KVM preflight are verified on `ubuntu-24.04-arm`, which lacks `/dev/kvm`).

## 2. Wire backend selection, shared VM lifecycle, and process supervision

- [x] Implement `LinuxVMBackend` behind `Backend` in `pkg/build.go` while keeping downloading, extraction, and final packaging on the host.
- [x] Extract shared VM lifecycle helpers (`pkg/vm_lifecycle.go`) used by both `DarwinBackend` and `LinuxVMBackend`: asset resolution, image growth before boot, staging with `StageGuestJob`, isolated read-only source archive staging, and reading `GuestStatus` after shutdown.
- [x] Share only a private per-build staging directory (`0700`) and, for `image.method="new"`, an isolated read-only source directory containing just the selected archive (resolving symlinks, preferring a same-filesystem hardlink, and falling back to copying on `EXDEV` or unwritable directories) on both Linux and macOS.
- [x] Supervise QEMU through `linuxProcessSupervisor` with `Setpgid: true`, Linux `Pdeathsig: SIGKILL`, graceful `SIGTERM` → `SIGKILL` process-group termination on cancellation before staging cleanup, and mandatory `GuestStatus` verification.
- [x] Document host-tool and native-vs-VM behavioral differences in `README.md`.

## 3. Go toolchain integration (`go generate`, `embedassets`, and auto-cache on first run)

- [x] Self-contained offline binary (`go generate -tags embedassets ./... && go build -tags embedassets .`):
  - Wired `//go:generate` directives under `-tags embedassets` so normal `go generate ./...` / `make all` stays fast and offline.
  - Extended `pkg/vmassets` `embedassets` builds to Linux `amd64` and `arm64`, embedding both the guest bundle and `qemu-system.tar.zst`.
  - Compressed the embedded `arm64` kernel (`36 MB` → `11 MB`) with transparent decompression in `vmassets.Materialize`.
  - Updated `Makefile` and `scripts/ci-integration-linux.sh` to generate assets through `go generate -tags embedassets ./...`.
- [x] Plain `go build .` / `go install` / `go tool` (zero pre-build steps, auto-cache on first run):
  - Automatically assembles and caches the Alpine guest bundle and QEMU runner bundle under `<cacheDir>` on first run when embedded assets are absent.
  - Keys cached bundles by the signed `APKINDEX` digest, `vm/init` content hash, and guest `imgbuild` binary hash.
  - Inspects `os.Executable()` via `debug/elf` on Linux to reuse a static binary directly (skipping `.test` binaries), falling back to `go build` when dynamically linked and `go` is on `PATH`.

## 4. Upstream dependency integrity and automated updates

- [x] Bundle official Alpine release RSA public keys for `x86_64` and `aarch64` as raw `.rsa.pub` files in `pkg/assetbuilder/keys/` embedded via `//go:embed` without hard-pinning transient `-rN` `.apk` filenames.
- [x] Verify the RSA signature stream on every fetched `APKINDEX.tar.gz` and verify every downloaded `.apk` against the signed `C:` control checksum and `.PKGINFO` SHA-256 `datahash`.
- [x] Revalidate cached `APKINDEX.tar.gz` files after a 24h TTL using conditional HTTP requests (`If-None-Match` / `If-Modified-Since`), falling back to the previously verified cached index when offline.
- [x] Add a scheduled weekly GitHub Action (`.github/workflows/update-alpine.yml` + `scripts/ci-update-alpine.sh` + `SyncAlpineKeys`) that checks for newer Alpine stable branches and signing key updates from the verified `alpine-keys` package, validates tests and embedded builds, and opens or replaces any existing `chore/alpine-*` PR.
- [x] Update `THIRD_PARTY_LICENSES.md` for Alpine 3.25 and `qemu-system-*` + runtime libraries, and document `/dev/kvm` permissions in `README.md`.
- [ ] Follow-up: expanding Linux support beyond `amd64`/`arm64`, automatic backend selection, software virtualization, and updating `bcomnes/homebrew-tap` after release.

## Validation and acceptance

- [x] Unit-test flag selection, `Backend.Preflight`, isolated archive staging (hardlink, symlink resolution, `EXDEV` copy fallback), `vm/init` transport parsing, Alpine `APKINDEX` RSA signature, `.apk` checksum verification, cache TTL/conditional revalidation (including offline fallback), `SyncAlpineKeys`, QEMU argument construction, and process-group cancellation cleanup without requiring KVM.
- [x] Run the `linux/amd64` KVM integration suite in GitHub Actions on `ubuntu-latest` (non-root, no host QEMU) covering both `go generate -tags embedassets && go build -tags embedassets` and plain `go build` auto-cache across `image.method="new"`, `image.method="existing"` with resize, foreign-arch `arm64` target on `amd64`, guest DNS, output compression/checksums, and provisioner failure.
- [x] Run native Linux integration (`integration-linux`), `linux/arm64` builds/assets/unit tests/missing-KVM preflight (`verify-linux-arm64` on `ubuntu-24.04-arm`), and a local Apple Silicon macOS `Virtualization.framework` smoke test.
- [ ] Run a direct `./imgbuild-plain build -backend=vm` CLI smoke step in CI to exercise static `os.Executable()` reuse and cache invalidation on binary upgrade.
- [ ] Run live `linux/arm64` KVM validation on a bare-metal ARM64 Linux host or self-hosted ARM64 runner before changing the Linux default backend.
