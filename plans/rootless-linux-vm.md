# Plan: Rootless Linux VM backend

## Goal

Let a Linux user with access to `/dev/kvm` customize a disk image without `sudo`, host loop devices, host mounts, or external runtime dependencies such as host QEMU, `virtiofsd`, or Docker.
Keep the entire build inside the standard Go toolchain (`go generate` + `go build`) with no external C/Rust build steps or manual pre-build downloads.
Reuse the macOS VM's guest provisioning pipeline so the same config works with either backend.
Keep native Linux builds as the default until the VM backend has been exercised on both `amd64` and `arm64`.

## Proposed interface

- `imgbuild build -backend=vm imgbuild.json` selects a KVM-backed guest on Linux (using the bundled or cached Alpine QEMU runner) or the existing `Virtualization.framework` VM on macOS.
- `-backend=native` explicitly selects the existing Linux path and is rejected on macOS.
- Omitting `-backend` preserves existing defaults (`native` on Linux, `vm` on macOS).
- Go callers can continue selecting a backend through `BuildOptions.Backend` or resolve a named backend through an exported helper in `pkg`.
- Generalize `-vm-kernel` and `-vm-initramfs` (and `BuildOptions.VMKernel` / `VMInitramfs`) to apply to both macOS and Linux VM backends, and reject them when `-backend=native` is explicitly selected.
- Because `imgbuild` is in `v0`, add `Preflight(ctx context.Context, cfg *Config, opts BuildOptions) error` directly to `Backend` and invoke it in `Build` before `FetchSource` or image creation/extraction.
- Pre-flight checks must report unsupported platforms or architectures, invalid flag combinations, and inaccessible KVM before downloading or modifying an image.
- Check KVM access by opening `/dev/kvm` with `O_RDWR` (not just `os.Stat`) so missing `/dev/kvm` is distinguished from permission denied (`EACCES`/`EPERM`).
- Never change host permissions, invoke `sudo`, or fall back silently to software virtualization.

## 1. Bundle Alpine QEMU in pure Go and prove the Linux VM guest

Extend `pkg/assetbuilder` to assemble a self-contained, distro-independent Alpine QEMU system bundle (`qemu-system-x86_64` for `amd64`, `qemu-system-aarch64` for `arm64`) in pure Go from the same pinned Alpine release branch already used for the guest VM and user-mode QEMU:
- Resolve `qemu-system-<arch>` and its transitive Alpine musl `.so` dependencies (including `musl`, `libslirp` for `-netdev user`, and core runtime libraries) plus the minimal `share/qemu` BIOS/firmware files needed for direct kernel boot.
- Strip unneeded docs, manpages, keymaps, and unused ROMs, and pack the bundle as a compressed archive.
- Invoke QEMU through its own bundled musl dynamic loader (`<dir>/lib/ld-musl-<arch>.so.1 --library-path <dir>/lib <dir>/bin/qemu-system-<arch> -L <dir>/share/qemu ...`) so it runs identically on any glibc or musl Linux distro without touching host libraries or requiring host QEMU.

Verify the existing Alpine guest kernel and initramfs boot cleanly under KVM with the bundled QEMU on both `amd64` and `arm64`:
- Attach the writable raw disk image with explicit `format=raw` as `/dev/vda` (avoiding `cache=none` / `O_DIRECT` so builds and tests work on `tmpfs`).
- Use `virtio-serial` + `virtconsole` (`console=hvc0`) across both architectures with `-nodefaults -display none -monitor none` and stdin wired to a pipe or `/dev/null` so QEMU never alters host TTY state or intercepts `Ctrl-A`/`Ctrl-C`.
- Use unprivileged user-mode networking (`-netdev user` via bundled `libslirp`) with no inbound port forwarding, and test guest DNS on Linux hosts using `systemd-resolved` (`127.0.0.53`).
- Use QEMU's built-in virtio-9p transport (`-fsdev local,security_model=none,...` with `readonly=on` for `/mnt/source`), avoiding a separate filesystem daemon and avoiding `tmpfs` xattr errors from `mapped-xattr`.
- Update `vm/init` to load `9p`, `9pnet`, and `9pnet_virtio` (already shipped in Alpine's `linux-virt` modules), select `virtiofs` (default, keeping macOS unchanged) vs `9p` explicitly via a kernel command-line flag (such as `imgbuild.fs=9p`) with `trans=virtio,version=9p2000.L,msize=1048576`, and add `trap 'poweroff -f' EXIT` so early init errors power off cleanly instead of hanging on a PID 1 panic.
- Boot QEMU with `-no-reboot` and `panic=-1` so kernel panics exit immediately instead of looping or hanging.
- Keep `/mnt/host`, `/mnt/source`, and the `GuestJob` format unchanged.

Measure the compressed size and startup time of the Alpine QEMU bundle and verify any dynamically loaded QEMU modules or firmware paths work with no host QEMU installed.
If 9p hits an unexpected limitation, compare fixing it against bundling Alpine `virtiofsd` (minding Linux's 108-byte Unix socket path limit).

## 2. Wire backend selection, shared VM lifecycle, and process supervision

Implement the Linux VM runner behind `Backend` in `pkg/build.go` while keeping downloading, extraction, and final packaging on the host.
Extract the common parts of `DarwinBackend.Customize` into shared VM lifecycle helpers: asset resolution, image growth before boot, staging with `StageGuestJob`, isolated read-only source archive staging, and reading `GuestStatus` after shutdown.
Keep hypervisor configuration and transport-specific details in each platform runner.

Share only a private per-build staging directory (`0700`) and, for `image.method="new"`, an isolated read-only source directory containing just the selected archive.
Apply this source isolation to both the Linux VM and `DarwinBackend` so neither exposes the working directory, home directory, or entire download cache.
Resolve host symlinks (`filepath.EvalSymlinks`), prefer creating a private temp directory with a hardlink on the same filesystem to avoid copying large cached archives, and fall back to copying into the staging directory when cross-device linking (`EXDEV`) or an unwritable source directory prevents hardlinking.

Supervise the QEMU process through a dedicated, unit-testable process runner (rather than `OSCommandRunner`):
- Set Linux `Pdeathsig` so QEMU cannot be orphaned if `imgbuild` crashes or is killed.
- On `context.Context` cancellation, terminate QEMU gracefully (`SIGTERM`, then `SIGKILL` after a short grace period) and wait for both the process and console streaming goroutines to exit before removing staging files or returning.
- A clean QEMU exit alone is not success; require a stopped VM and a successful `GuestStatus` before packaging the result.

Document host-tool and native-vs-VM behavioral differences clearly: custom `source.unarchive_cmd` runs on the host for `image.method="existing"` and in the guest for `image.method="new"`, `output.compress="tar.gz"` invokes host `tar --sparse`, and `host_setup`, host-path `chroot.additional_mounts` bind mounts, and host `qemu.binary` paths do not have access to the host filesystem inside a VM.

## 3. Go toolchain integration (`go generate`, `embedassets`, and auto-cache on first run)

Support two seamless Go-toolchain build workflows with no external build tools:
- **Self-contained offline binary (`go generate -tags embedassets ./... && go build -tags embedassets .`)**:
  - Wire `//go:generate` directives under the `embedassets` build tag invoking `vm/buildassets` for the host OS/arch so `go generate ./...` without `embedassets` stays fast and offline for normal `make all` / `go test` runs.
  - Extend `pkg/vmassets` `embedassets` builds from Darwin-only to Linux `amd64` and `arm64`, embedding both the guest bundle (`vmlinuz` + `initramfs.cpio.gz`) and the compressed Alpine QEMU runner bundle.
  - Compress the embedded `arm64` kernel in `pkg/vmassets` and decompress during `vmassets.Materialize` to avoid carrying a ~36 MB uncompressed kernel in both macOS and Linux binaries.
  - Update `Makefile` and `scripts/ci-integration-linux.sh` so Linux `embedassets` builds generate all required assets through `go generate -tags embedassets ./...`.
- **Plain `go build .` / `go install` / `go tool` (zero pre-build steps, auto-cache on first run)**:
  - When embedded VM or QEMU runner assets are not compiled into the binary, automatically assemble and cache them on first run under `<cacheDir>/vm/<hash>/` using `pkg/assetbuilder`.
  - Key the cached guest bundle and QEMU runner bundle by the signed `APKINDEX` digest, `vm/init` content hash, and guest `imgbuild` binary hash so both `imgbuild` upgrades and revalidated Alpine security updates automatically refresh cached assets.
  - On Linux, inspect `os.Executable()` via `debug/elf` and copy the running binary directly into the initramfs as `/usr/local/bin/imgbuild` when statically linked, falling back to `go build` when dynamically linked and `go` is on `PATH` (or returning an actionable error otherwise).

## 4. Upstream dependency integrity and automated updates

Because Alpine CDN mirrors remove superseded `-rN` `.apk` files as packages are rebuilt on a release branch, do not hard-pin transient `.apk` filenames that would 404 for older `imgbuild` releases.
Instead, verify cryptographic integrity directly against Alpine's official signing chain:
- Keep a single pinned Alpine release branch (`DefaultAlpineVersion`) and bundle Alpine's official release RSA public keys for `x86_64` and `aarch64` in `pkg/assetbuilder`.
- Verify the RSA signature stream on every fetched `APKINDEX.tar.gz` before parsing it, and verify every downloaded `.apk` against the `C:` checksum recorded in the signed `APKINDEX`.
- Revalidate cached `APKINDEX.tar.gz` files after a bounded TTL (for example 24 hours) using HTTP conditional requests (`If-Modified-Since` / `ETag`), falling back to the previously verified cached index when offline so mid-branch Alpine security updates are picked up without breaking offline reuse.
- Add a scheduled weekly GitHub Action that checks Alpine's `latest-releases.yaml` for newer stable branches, opens a PR updating `DefaultAlpineVersion`, any rotated Alpine signing keys, and `THIRD_PARTY_LICENSES.md`, and exercises the full asset build against CI before merging.

Update `THIRD_PARTY_LICENSES.md` to match the active Alpine release branch and include `qemu-system-x86_64` / `qemu-system-aarch64` and their bundled Alpine runtime libraries.
Document `/dev/kvm` permission requirements and keep `-backend=native` available for CI environments that lack KVM.
Treat expanding Linux support beyond `amd64` and `arm64`, automatic backend selection, and software virtualization as follow-ups.

## Validation and acceptance

- Unit-test flag selection, `Backend.Preflight` (unsupported platforms/arches, missing `/dev/kvm` vs permission denied, `-vm-kernel`/`-vm-initramfs` with `-backend=native`), isolated archive staging (hardlink, symlink resolution, `EXDEV` copy fallback), `vm/init` transport parsing, Alpine `APKINDEX` RSA signature, `.apk` checksum verification, and cache TTL/conditional revalidation (including offline fallback), QEMU argument construction, and cancellation cleanup without requiring KVM.
- On KVM-capable Linux `amd64` and `arm64` runners, build as a non-root user with no host QEMU or Docker on `PATH` using both `go generate -tags embedassets ./... && go build -tags embedassets .` (offline embedded binary, zero runtime Alpine downloads) and plain `go build .` (zero pre-build steps, auto-cached on first run).
- Use small local fixtures and assert the provisioned marker from the resulting image across an existing image (with partition growth), an image created from a rootfs tarball (`image.method="new"`), and a target whose architecture differs from the guest.
- Verify archive isolation, guest DNS (including hosts using `systemd-resolved` / `127.0.0.53`), host-side output compression and checksums, cache invalidation on `imgbuild` upgrade, clean cancellation, and failure when a provisioner exits unsuccessfully.
- Run the current native Linux integration tests and a macOS VM smoke test after sharing VM lifecycle code.
- In GitHub Actions, run the `linux/amd64` KVM integration suite on `ubuntu-latest` (granting `/dev/kvm` access to the non-root runner user without installing host QEMU).
- Note that GitHub-hosted `ubuntu-24.04-arm` runners do not expose `/dev/kvm`; use them to validate `linux/arm64` builds, asset generation, unit tests, and missing-KVM diagnostics, and exercise live `linux/arm64` KVM execution on a bare-metal ARM64 Linux host or self-hosted ARM64 runner before changing the Linux default backend.
- Keep KVM integration tests separate from the normal `make test` suite and report explicitly when a runner cannot exercise them.
