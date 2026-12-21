//go:build !embedassets || !linux || (!amd64 && !arm64)

package qemuassets

// Embedded returns the gzip-compressed static QEMU binary for targetArch when built on Linux with -tags embedassets.
func Embedded(_ string) ([]byte, bool) {
	return nil, false
}
