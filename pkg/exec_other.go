//go:build !unix

package imgbuild

import "os/exec"

func configureCommandProcessGroup(_ *exec.Cmd) {}
