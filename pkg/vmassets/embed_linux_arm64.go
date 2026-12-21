//go:build linux && arm64 && embedassets

//go:generate go run ../../vm/buildassets -target vm -arch arm64 -repo ../.. -out assets/arm64
//go:generate go run ../../vm/buildassets -target qemu-system -arch arm64 -repo ../.. -out assets/linux-arm64

package vmassets

import _ "embed"

//go:embed assets/arm64/vmlinuz
var embeddedKernel []byte

//go:embed assets/arm64/initramfs.cpio.gz
var embeddedInitramfs []byte

//go:embed assets/linux-arm64/qemu-system.tar.zst
var embeddedQemuSystem []byte

// Embedded returns the embedded arm64 Linux microVM kernel and initramfs.
func Embedded() (kernel, initramfs []byte, ok bool) {
	return embeddedKernel, embeddedInitramfs, len(embeddedKernel) > 0 && len(embeddedInitramfs) > 0
}

// EmbeddedQemuSystem returns the embedded Alpine musl QEMU system runner bundle for linux/arm64.
func EmbeddedQemuSystem() ([]byte, bool) {
	return embeddedQemuSystem, len(embeddedQemuSystem) > 0
}
