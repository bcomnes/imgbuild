//go:build !embedassets || !darwin

package vmassets

// Embedded returns the embedded kernel and initramfs bytes when built on darwin with -tags embedassets.
func Embedded() (kernel, initramfs []byte, ok bool) {
	return nil, nil, false
}
