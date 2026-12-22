// Package qemuassets manages embedded QEMU binaries on Linux: static QEMU user-mode
// binaries (qemu-*-static) for cross-architecture binfmt_misc execution, and Alpine
// musl-bundled QEMU system runners (qemu-system-*) for rootless KVM microVMs.
//
// Build with "go generate -tags embedassets ./... && go build -tags embedassets ."
// (or "make assets && make build") to embed these bundles directly into the Linux binary.
package qemuassets
