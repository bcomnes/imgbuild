//go:build darwin && !arm64

package imgbuild

import "github.com/Code-Hex/vz/v3"

// newRosettaVirtioFSDevice returns nil on non-arm64 macOS hosts where Rosetta 2 Linux
// translation is not applicable.
func newRosettaVirtioFSDevice() *vz.VirtioFileSystemDeviceConfiguration {
	return nil
}
