// Package imgbuild downloads, resizes, customizes, and packages flashable Linux disk images.
//
// Use LoadConfig and Validate to parse JSON build configurations with variable overlays.
// Use ResolveBackend to choose an execution backend (native Linux chroot via LinuxBackend,
// rootless Linux KVM microVM via LinuxVMBackend, or macOS Virtualization.framework microVM via DarwinBackend).
// Use Build to download or create a base OS image, customize it via the selected Backend,
// and save the customized flashable copy.
// Use GetCacheInfo, ListCache, InspectCacheEntry, and ClearCache to inspect, measure,
// and prune cached downloads and runtime assets.
// Use RunGuest as the guest-side entrypoint when running inside an ephemeral Linux microVM against /dev/vda.
package imgbuild
