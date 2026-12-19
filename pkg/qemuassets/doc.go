// Package qemuassets manages embedded static QEMU user-mode binaries used on Linux
// for offline cross-architecture image customization with automatic binfmt_misc registration.
//
// Build with -tags embedassets (via "make assets && make build") to embed compressed
// static qemu-*-static binaries directly into the Linux binary.
package qemuassets
