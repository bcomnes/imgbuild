// Package assetbuilder builds embedded Linux microVM bundles (vmlinuz + initramfs.cpio.gz)
// and static QEMU user-mode binaries in pure Go with zero Docker dependency.
//
// It downloads Alpine Linux APK packages over HTTPS, resolves shared library dependencies
// from APKINDEX, cross-compiles the Linux imgbuild guest binary using the local Go toolchain,
// and writes deterministic SVR4 newc CPIO initramfs archives.
package assetbuilder
