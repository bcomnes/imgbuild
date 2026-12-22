// Package vmassets manages the embedded Linux microVM kernel and initramfs
// bundles used by the macOS and Linux VM backends.
//
// Build with "go generate -tags embedassets ./... && go build -tags embedassets ."
// to embed the prebuilt VM assets directly into the host binary.
package vmassets
