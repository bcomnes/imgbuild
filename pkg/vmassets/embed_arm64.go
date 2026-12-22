//go:build (darwin || linux) && arm64 && embedassets

//go:generate go run ../../vm/buildassets -target vm -arch arm64 -repo ../.. -out assets/arm64

package vmassets

import _ "embed"

//go:embed assets/arm64/vmlinuz
var embeddedKernel []byte

//go:embed assets/arm64/initramfs.cpio.gz
var embeddedInitramfs []byte

// Embedded returns the embedded arm64 Linux microVM kernel and initramfs.
func Embedded() (kernel, initramfs []byte, ok bool) {
	return embeddedKernel, embeddedInitramfs, len(embeddedKernel) > 0 && len(embeddedInitramfs) > 0
}
