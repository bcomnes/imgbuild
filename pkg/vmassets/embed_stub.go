//go:build !embedassets || (!darwin && !linux) || (!amd64 && !arm64)

package vmassets

// Embedded returns the embedded kernel and initramfs bytes when built with -tags embedassets.
func Embedded() (kernel, initramfs []byte, ok bool) {
	return nil, nil, false
}

// EmbeddedQemuSystem returns the embedded Alpine QEMU system runner bundle when built on Linux with -tags embedassets.
func EmbeddedQemuSystem() ([]byte, bool) {
	return nil, false
}
