// Package main implements the imgbuild command-line tool for customizing flashable Linux disk images.
//
// Use imgbuild build to download an existing OS disk image, resize and customize it inside a Linux chroot (natively on Linux or inside a self-contained Virtualization.framework microVM on macOS), and save the flashable result.
// Use imgbuild validate to check a configuration file and variable overlays without modifying disk.
// Run any subcommand with -help for its complete flag reference.
package main
