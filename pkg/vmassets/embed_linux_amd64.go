//go:build linux && amd64 && embedassets

//go:generate go run ../../vm/buildassets -target vm -arch amd64 -repo ../.. -out assets/amd64
//go:generate go run ../../vm/buildassets -target qemu-system -arch amd64 -repo ../.. -out assets/linux-amd64

package vmassets

import _ "embed"

//go:embed assets/amd64/vmlinuz
var embeddedKernel []byte

//go:embed assets/amd64/initramfs.cpio.gz
var embeddedInitramfs []byte

//go:embed assets/linux-amd64/qemu-system.tar.zst
var embeddedQemuSystem []byte

// Embedded returns the embedded amd64 Linux microVM kernel and initramfs.
func Embedded() (kernel, initramfs []byte, ok bool) {
	return embeddedKernel, embeddedInitramfs, len(embeddedKernel) > 0 && len(embeddedInitramfs) > 0
}

// EmbeddedQemuSystem returns the embedded Alpine musl QEMU system runner bundle for linux/amd64.
func EmbeddedQemuSystem() ([]byte, bool) {
	return embeddedQemuSystem, len(embeddedQemuSystem) > 0
}
