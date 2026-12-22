//go:build linux && amd64 && embedassets

//go:generate go run ../../vm/buildassets -target qemu -arch amd64 -repo ../.. -out assets/linux-amd64
//go:generate go run ../../vm/buildassets -target qemu-system -arch amd64 -repo ../.. -out assets/linux-amd64

package qemuassets

import _ "embed"

//go:embed assets/linux-amd64/qemu-aarch64-static.gz
var qemuAarch64GZ []byte

//go:embed assets/linux-amd64/qemu-arm-static.gz
var qemuArmGZ []byte

//go:embed assets/linux-amd64/qemu-system.tar.zst
var embeddedQemuSystem []byte

// Embedded returns the embedded gzip-compressed static QEMU binary for targetArch on linux/amd64.
func Embedded(targetArch string) ([]byte, bool) {
	switch targetArch {
	case "arm64":
		return qemuAarch64GZ, len(qemuAarch64GZ) > 0
	case "arm":
		return qemuArmGZ, len(qemuArmGZ) > 0
	default:
		return nil, false
	}
}

// EmbeddedSystem returns the embedded Alpine musl QEMU system runner bundle for linux/amd64.
func EmbeddedSystem() ([]byte, bool) {
	return embeddedQemuSystem, len(embeddedQemuSystem) > 0
}
