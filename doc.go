// Package main implements the imgbuild command-line tool for customizing flashable Linux disk images.
//
// Use imgbuild build to download or create an OS disk image, resize and customize it inside a Linux chroot
// (natively on Linux, inside a rootless KVM microVM on Linux, or inside a Virtualization.framework microVM on macOS),
// and save the flashable result.
// Use imgbuild validate to check a configuration file and variable overlays without modifying disk.
// Use imgbuild cache to inspect, list, measure, or clear cached images, microVM bundles, QEMU runners, and Alpine packages.
// Run any subcommand with -help for its complete flag reference.
package main
