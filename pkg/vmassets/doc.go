// Package vmassets manages the embedded Linux microVM kernel and initramfs bundle
// used by the macOS Virtualization.framework backend.
//
// Build with -tags embedassets (via "make assets && make build") to embed the
// prebuilt vmlinuz and initramfs.cpio.gz payloads directly into the darwin binary.
package vmassets
