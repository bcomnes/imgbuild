// Package assetbuilder builds embedded Linux microVM bundles (vmlinuz + initramfs.cpio.gz),
// static QEMU user-mode binaries, and musl-bundled QEMU system runners in pure Go without Docker.
//
// It downloads Alpine Linux APKINDEX.tar.gz and .apk packages over HTTPS, verifies RSA signatures
// against the embedded official Alpine release signing keys (SyncAlpineKeys / CheckAlpineKeys),
// verifies per-package control and datahash checksums, resolves transitive shared library
// dependencies, cross-compiles the Linux imgbuild guest binary using the local Go toolchain,
// and writes deterministic SVR4 newc CPIO initramfs and zstd-compressed tar archives.
package assetbuilder
