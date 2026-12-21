// Package vm embeds the PID 1 init script used inside the ephemeral Linux microVM.
package vm

import _ "embed"

// InitScript contains the PID 1 /init script placed into the microVM initramfs.
//
//go:embed init
var InitScript []byte
