package imgbuild

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
)

// CmdSpec describes an external command invocation.
type CmdSpec struct {
	// Name is the executable name or path.
	Name string
	// Args are the arguments passed to Name.
	Args []string
	// Dir optionally sets the command's working directory.
	Dir string
	// Env optionally overrides the command environment (in KEY=VALUE form).
	Env []string
	// Stdin optionally provides standard input.
	Stdin io.Reader
	// Stdout optionally receives streamed standard output.
	Stdout io.Writer
	// Stderr optionally receives streamed standard error.
	Stderr io.Writer
}

// CommandRunner executes external OS commands on behalf of the build pipeline.
//
// It is consumed by BuildOptions, GuestOptions, LinuxPipelineOptions, and disk/chroot helpers,
// defaulting to OSCommandRunner when nil. Abstracting command execution allows unit tests and
// callers to intercept or mock external Linux tools without root privileges.
type CommandRunner interface {
	// Run executes spec respecting ctx cancellation and returns an error if the command fails.
	// When both spec.Stdout and spec.Stderr are nil, Run captures and returns combined output;
	// when either writer is set, that stream is forwarded directly instead of being buffered.
	Run(ctx context.Context, spec CmdSpec) ([]byte, error)
	// LookPath searches PATH for an executable named file and returns its resolved path,
	// or an error if the executable cannot be found.
	LookPath(file string) (string, error)
}

// OSCommandRunner executes commands directly using os/exec.
type OSCommandRunner struct{}

// Run executes spec via exec.CommandContext.
func (OSCommandRunner) Run(ctx context.Context, spec CmdSpec) ([]byte, error) {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	configureCommandProcessGroup(cmd)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	cmd.Stdin = spec.Stdin

	if spec.Stdout == nil && spec.Stderr == nil {
		out, err := cmd.CombinedOutput()
		if err != nil {
			return out, fmt.Errorf("command %s %v failed: %w: %s", spec.Name, spec.Args, err, bytes.TrimSpace(out))
		}
		return out, nil
	}

	var buf bytes.Buffer
	if spec.Stdout != nil {
		cmd.Stdout = spec.Stdout
	} else {
		cmd.Stdout = &buf
	}
	if spec.Stderr != nil {
		cmd.Stderr = spec.Stderr
	} else {
		cmd.Stderr = &buf
	}

	if err := cmd.Run(); err != nil {
		if buf.Len() > 0 {
			return buf.Bytes(), fmt.Errorf("command %s %v failed: %w: %s", spec.Name, spec.Args, err, bytes.TrimSpace(buf.Bytes()))
		}
		return nil, fmt.Errorf("command %s %v failed: %w", spec.Name, spec.Args, err)
	}
	return buf.Bytes(), nil
}

// LookPath resolves file using exec.LookPath.
func (OSCommandRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}
