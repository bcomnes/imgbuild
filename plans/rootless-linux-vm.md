# Plan: Rootless Linux VM backend

## Progress

Implemented on branch `plan-rootless-linux-vm` (PR #2) with `linux/amd64` rootless KVM, `linux/arm64` build/asset verification, native Linux integration, and macOS VM smoke testing passing.
Remaining before merging/changing defaults:
- [ ] Verify live `linux/arm64` KVM execution on a bare-metal ARM64 Linux host or self-hosted ARM64 runner (GitHub-hosted `ubuntu-24.04-arm` lacks `/dev/kvm`; keep `-backend=native` as the Linux default until verified).
- [x] Add a direct `./imgbuild-plain build -backend=vm` CLI smoke step in `scripts/ci-integration-kvm-linux.sh` running outside the repo without `go` on `PATH` to exercise static `os.Executable()` reuse end-to-end.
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
- [x] Run a direct `./imgbuild-plain build -backend=vm` CLI smoke step in CI (outside the repo and without `go` on `PATH`) to exercise static `os.Executable()` reuse end-to-end.
- [ ] Run live `linux/arm64` KVM validation on a bare-metal ARM64 Linux host or self-hosted ARM64 runner before changing the Linux default backend.

## 5. Domain boundaries and architecture cleanup

Audit of the 7 domains (CLI & presentation, config & schema, host image I/O, Linux disk/chroot engine, host–guest microVM protocol, execution backends & hypervisors, and the Alpine VM/QEMU asset supply chain) identified the following boundary leaks to clean up:

- [x] Extract shared low-level primitives into `pkg/fsutil` and `pkg/arch`:
  - Atomic file writing is duplicated across `pkg/download.go` (`writeReaderAtomic`/`copyFileAtomic`), `pkg/assetbuilder/apk.go` (`writeFileAtomic`), and `pkg/vmassets/materialize.go` (`ensureFile`).
  - Generic file helpers (`copyFile`) live in `pkg/download.go` and are borrowed by `pkg/guest.go`, `pkg/vm_lifecycle.go`, `pkg/arch.go`, and `pkg/provision.go`.
  - `cleanCPIOName` in `pkg/assetbuilder/cpio.go` leaks across `apk.go`, `verify.go`, `build.go`, and `keys_sync.go` as a generic tar path normalizer.
  - Go-to-Alpine architecture mapping (`amd64` ↔ `x86_64`, `arm64` ↔ `aarch64`) and QEMU system binary naming are duplicated across `pkg/vm_lifecycle.go`, `pkg/vmassets/materialize.go`, `pkg/assetbuilder/build.go`, and `pkg/integration_kvm_linux_test.go`.
- [x] Decouple CLI presentation, error phrasing, and global environment mutation from `pkg`:
  - `pkg/color.go` mixes ANSI terminal styling and `NO_COLOR`/`FORCE_COLOR`/`CI` detection into the core library `pkg`; move it to `pkg/termstyle`.
  - `RunGuest` in `pkg/guest.go` mutates process-wide `os.Setenv`/`os.Unsetenv` (`TERM`, `FORCE_COLOR`, `NO_COLOR`, `CLICOLOR_FORCE`) as an implicit channel to `pkg/color.go` instead of passing explicit color/env state through `LinuxPipelineOptions` and `RunSteps`.
  - `pkg/backend_linux.go`, `pkg/backend_darwin.go`, `pkg/vm_lifecycle.go`, `pkg/qemu_linux_args.go`, and `pkg/vmassets/materialize.go` hardcode CLI flags (`-backend=native`, `-vm-kernel`, `-vm-initramfs`) inside Go library errors.
  - `build_cli.go` duplicates the backend name validation switch from `pkg/build.go` (`ResolveBackend`).
  - Root `doc.go` has an outdated macOS-only package comment that collides with the package comment in `main.go`.
- [x] Separate VM session management from on-demand asset building, toolchain introspection, and QEMU CLI escaping:
  - `pkg/vm_lifecycle.go` mixes per-build VM sessions (`prepareVMSession`, `stageIsolatedSourceArchive`, `verifyGuestStatus`) with on-demand Alpine bundle building (`ensureAutoCachedVMBundle`, `resolveQemuSystemRunner` importing `pkg/assetbuilder` and `vm`), Go-toolchain/ELF/repo-root introspection (`resolveAutoGuestBinary`, `isStaticLinuxELF`, `findImgbuildRepoRoot`), and QEMU option escaping (`formatQemuOptValue`, used only by `pkg/qemu_linux_args.go`).
  - Extract on-demand VM/QEMU asset resolution and guest binary introspection into `pkg/vmbundle`, and move `formatQemuOptValue` into `pkg/qemu_linux_args.go`.
- [x] Separate repo key-sync maintenance from `pkg/assetbuilder` and split archive extraction from HTTP downloading:
  - `pkg/assetbuilder/keys_sync.go` mixes repo-mutating key maintenance (`pkg/assetbuilder/keys/` + `provenance.json`) into the asset builder package; extract it to `pkg/keysync` consumed by `vm/buildassets`.
  - `pkg/download.go` (731 lines) combines HTTP downloading, checksum verification, cache path resolution, and base disk archive extraction (`ExtractImage`); split archive extraction into `pkg/extract.go`.
- [x] Make internal handoffs explicit across `Build()`, `Backend.Customize`, `GuestJob`, and `RunLinuxPipeline`, and unexport test-only hooks:
  - `BuildOptions.SourceArchivePath` in `pkg/build.go` leaks an internal `Build()` → `Backend.Customize` handoff onto a public options struct; replace it with `CustomizeInput{ImagePath, SourceArchivePath}` on `Backend.Customize`.
  - `stageGuestJob` in `pkg/guest.go` encodes host pre-grow state by mutating cloned `Config.Image` (`Expand`, `Size`, `SizeBytes`) while `GuestJob.GrowApplied` is serialized and ignored by `RunGuest`; stop mutating `guestCfg.Image` and pass `GrowApplied: job.GrowApplied` explicitly into `LinuxPipelineOptions`.
  - Unexport test-only fields (`LinuxBackend.SkipRootCheck`, `LinuxVMBackend.KVMPath`, `FetchAPKIndexOptions.Now`, and `LinuxPipelineOptions.{HostArch,BinfmtDir,ProcMountsPath}`) so public structs stay focused on real caller APIs.
- [x] Deduplicate remaining atomic temp-file writers into `pkg/fsutil`:
  - Add `fsutil.WriteAtomicFunc` so `pkg/output.go` (`compressGzip`, `compressXZ`, `compressZstd`), `pkg/qcow2.go` (`ExtractQCOW2`), and `pkg/assetbuilder/build.go` (`BuildQemuSystemBundle`, `writeCPIOFileGZ`) share one atomic temp-file helper.
  - Update `pkg/qemuassets/materialize.go` to reuse `fsutil.FileNonEmpty` and `fsutil.WriteReaderAtomic`.
- [x] Consolidate all embedded QEMU assets (user-mode and system-mode) into `pkg/qemuassets`:
  - Move `QemuSystemBundle` (`SystemBundle`), `MaterializeQemuSystem` (`MaterializeSystem`), `EmbeddedQemuSystem` (`EmbeddedSystem`), and `extractTarZst` from `pkg/vmassets` into `pkg/qemuassets`, leaving `pkg/vmassets` dedicated strictly to guest microVM kernel + initramfs assets.
  - Collapse `pkg/vmassets/embed_{darwin,linux}_{amd64,arm64}.go` into platform-agnostic `pkg/vmassets/embed_{amd64,arm64}.go`, and update `Makefile` and `scripts/ci-integration-kvm-linux.sh` to store `qemu-system.tar.zst` under `pkg/qemuassets/assets/linux-<arch>/`.
- Architectural trade-offs retained intentionally:
  - `pkg` keeps both host `Build` and guest `RunGuest` so plain `go build .` on Linux can reuse static `os.Executable()` directly inside the initramfs without requiring a second guest binary or `go` on `PATH` at runtime.
  - Live bare-metal `linux/arm64` KVM validation and post-release `bcomnes/homebrew-tap` updates are deferred for later.

## 6. Context propagation and cancellation

- [x] Make long-running streaming I/O cancellable via `fsutil.ContextReader`:
  - Add `fsutil.ContextReader(ctx, r)` in `pkg/fsutil/fsutil.go` and thread `ctx` into `ExtractImage` (`.img`/`.raw`, `.qcow2`, `.gz`, `.zip`, `.xz`, `.zst`), `PackageOutput` (`gz`, `xz`, `zst`, `HashFileContext`), `FetchSource` local/cache hashing, and `pkg/assetbuilder` package loops.
- [x] Replace unbounded `context.Background()` in teardown with bounded detached cleanup contexts:
  - Pass a `context.Context` into `Step.Cleanup` created via `context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)` in `pkg/runner.go`, and use bounded detached cleanup contexts in `pkg/pipeline.go` and `pkg/blockdev.go`.
- [x] Fix remaining context handling gaps:
  - Check `ctx.Err()` after `waitForBlockNode` in `pkg/blockdev.go` instead of falling back to `kpartx` on cancellation.
  - Wire `ctx` into `SetupEmulation` and `RegisterBinfmt` in `pkg/arch.go` (using `exec.CommandContext`) and check `ctx.Err()` between host phases in `pkg/build.go`.
  - Wire `signal.NotifyContext` (`SIGINT`, `SIGTERM`) in `vm/buildassets/main.go`.
- [x] Terminate child process groups cleanly on cancellation in `OSCommandRunner.Run`:
  - Configure `Setpgid: true`, process-group `Cancel` signaling, and `WaitDelay` on Unix in `pkg/exec_unix.go` so cancelling `chroot` provisioners or `unarchive_cmd` terminates grandchildren and does not hang on open pipes.

## 7. Struct composition and embedding

- [x] Extract `VMConfig` and embed it in `DarwinBackend`, `LinuxVMBackend`, and `qemuRunConfig`:
  - Consolidate `CPUs`, `MemoryBytes`, `KernelPath`, and `InitramfsPath` along with `effectiveCPUs`, `effectiveMemoryBytes`, `preflight`, and `resolveAssets` onto `VMConfig` in `pkg/vm_lifecycle.go`, removing duplicated VM sizing and asset-resolution logic across `pkg/backend_darwin.go`, `pkg/backend_linux_vm.go`, and `pkg/qemu_linux_args.go`.
- [x] Extract `AlpineRepo` from `assetbuilder.BuildOptions` and embed it across `pkg/assetbuilder` and `pkg/keysync`:
  - Pull Alpine mirror, version, cache, signing keys, TTL, HTTP client, and logger plus `FetchIndex` / `DownloadAPK` methods into `assetbuilder.AlpineRepo`, embed it in `assetbuilder.BuildOptions`, and give `pkg/keysync` its own `Options` struct embedding `assetbuilder.AlpineRepo` instead of accepting VM-only `BuildOptions`.
- [x] Embed `CustomizeInput` in `LinuxPipelineOptions`:
  - Eliminate manual `ImagePath` / `SourceArchivePath` field copying in `pkg/backend_linux.go` while preserving promoted field access on `LinuxPipelineOptions`.
