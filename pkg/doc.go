// Package imgbuild downloads, resizes, customizes, and packages flashable Linux disk images.
//
// Use LoadConfig and Validate to parse JSON build configurations with variable overlays.
// Use Build to download a base OS image, customize it inside a Linux chroot (natively on Linux or inside a self-contained Virtualization.framework microVM on macOS), and save the customized flashable copy.
// Use RunGuest as the guest-side entrypoint when running inside the macOS microVM against /dev/vda.
package imgbuild
