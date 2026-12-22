//go:build linux && arm64 && embedassets

//go:generate go run ../../vm/buildassets -target qemu -arch arm64 -repo ../.. -out assets/linux-arm64
//go:generate go run ../../vm/buildassets -target qemu-system -arch arm64 -repo ../.. -out assets/linux-arm64

package qemuassets

import _ "embed"

//go:embed assets/linux-arm64/qemu-x86_64-static.gz
var qemuX8664GZ []byte

//go:embed assets/linux-arm64/qemu-arm-static.gz
var qemuArmGZ []byte

//go:embed assets/linux-arm64/qemu-system.tar.zst
var embeddedQemuSystem []byte

// Embedded returns the embedded gzip-compressed static QEMU binary for targetArch on linux/arm64.
func Embedded(targetArch string) ([]byte, bool) {
	switch targetArch {
	case "amd64":
		return qemuX8664GZ, len(qemuX8664GZ) > 0
	case "arm":
		return qemuArmGZ, len(qemuArmGZ) > 0
	default:
		return nil, false
	}
}

// EmbeddedSystem returns the embedded Alpine musl QEMU system runner bundle for linux/arm64.
func EmbeddedSystem() ([]byte, bool) {
	return embeddedQemuSystem, len(embeddedQemuSystem) > 0
}
