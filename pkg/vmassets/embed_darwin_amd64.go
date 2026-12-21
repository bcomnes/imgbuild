//go:build darwin && amd64 && embedassets

//go:generate go run ../../vm/buildassets -target vm -arch amd64 -repo ../.. -out assets/amd64

package vmassets

import _ "embed"

//go:embed assets/amd64/vmlinuz
var embeddedKernel []byte

//go:embed assets/amd64/initramfs.cpio.gz
var embeddedInitramfs []byte

// Embedded returns the embedded amd64 Linux microVM kernel and initramfs.
func Embedded() (kernel, initramfs []byte, ok bool) {
	return embeddedKernel, embeddedInitramfs, len(embeddedKernel) > 0 && len(embeddedInitramfs) > 0
}

// EmbeddedQemuSystem returns nil on macOS because Virtualization.framework is used instead of QEMU.
func EmbeddedQemuSystem() ([]byte, bool) {
	return nil, false
}
