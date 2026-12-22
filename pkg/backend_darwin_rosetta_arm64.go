//go:build darwin && arm64

package imgbuild

import "github.com/Code-Hex/vz/v3"

// newRosettaVirtioFSDevice returns a VirtioFS directory share exposing macOS Rosetta 2
// inside the Linux microVM on Apple Silicon when Rosetta is installed.
func newRosettaVirtioFSDevice() *vz.VirtioFileSystemDeviceConfiguration {
	if vz.LinuxRosettaDirectoryShareAvailability() != vz.LinuxRosettaAvailabilityInstalled {
		return nil
	}
	rosettaShare, err := vz.NewLinuxRosettaDirectoryShare()
	if err != nil {
		return nil
	}
	rosettaFS, err := vz.NewVirtioFileSystemDeviceConfiguration("rosetta")
	if err != nil {
		return nil
	}
	rosettaFS.SetDirectoryShare(rosettaShare)
	return rosettaFS
}
