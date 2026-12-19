//go:build !embedassets || !linux

package qemuassets

// Embedded returns the gzip-compressed static QEMU binary for targetArch when built on Linux with -tags embedassets.
func Embedded(_ string) ([]byte, bool) {
	return nil, false
}
