// Package arch maps Go architecture names to Alpine Linux and QEMU identifiers.
package arch

import "fmt"

// GoToAlpine converts a supported Go architecture ("amd64" or "arm64")
// to its Alpine Linux repository architecture ("x86_64" or "aarch64").
func GoToAlpine(goArch string) (string, error) {
	switch goArch {
	case "amd64":
		return "x86_64", nil
	case "arm64":
		return "aarch64", nil
	default:
		return "", fmt.Errorf("unsupported VM architecture %q (expected amd64 or arm64)", goArch)
	}
}

// QemuSystemBinary returns the QEMU system emulator binary name for goArch
// ("qemu-system-x86_64" for amd64, "qemu-system-aarch64" for arm64).
func QemuSystemBinary(goArch string) (string, error) {
	switch goArch {
	case "amd64":
		return "qemu-system-x86_64", nil
	case "arm64":
		return "qemu-system-aarch64", nil
	default:
		return "", fmt.Errorf("unsupported Linux VM architecture %q (expected amd64 or arm64)", goArch)
	}
}
