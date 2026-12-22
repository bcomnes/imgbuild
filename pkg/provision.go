package imgbuild

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bcomnes/imgbuild/pkg/fsutil"
)

// RunHostSetup executes pre-chroot host commands with $MOUNTPOINT and $IMAGE_PATH substituted.
func RunHostSetup(ctx context.Context, runner CommandRunner, cmds [][]string, mountpoint, imagePath string, log io.Writer) error {
	if len(cmds) == 0 {
		return nil
	}
	if runner == nil {
		runner = OSCommandRunner{}
	}

	vars := map[string]string{
		"$MOUNTPOINT": mountpoint,
		"$IMAGE_PATH": imagePath,
	}

	for _, rawCmd := range cmds {
		cmd := interpolateCommand(rawCmd, vars)
		logf(log, "Running host setup: %v\n", cmd)
		if _, err := runner.Run(ctx, CmdSpec{Name: cmd[0], Args: cmd[1:]}); err != nil {
			return fmt.Errorf("host setup %v: %w", cmd, err)
		}
	}
	return nil
}

// RunProvision executes ordered file-copy and chroot shell provisioning steps against rootDir.
func RunProvision(
	ctx context.Context,
	runner CommandRunner,
	steps []ProvisionStep,
	baseDir, rootDir string,
	chrootEnv []string,
	stdout, stderr io.Writer,
) error {
	if runner == nil {
		runner = OSCommandRunner{}
	}

	for i, step := range steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch step.Type {
		case "file":
			if err := runFileProvision(step, baseDir, rootDir, stdout); err != nil {
				return fmt.Errorf("provision[%d] (file %s -> %s): %w", i, step.Source, step.Destination, err)
			}
		case "shell":
			if err := runShellProvision(ctx, runner, step, baseDir, rootDir, chrootEnv, stdout, stderr); err != nil {
				return fmt.Errorf("provision[%d] (shell): %w", i, err)
			}
		default:
			return fmt.Errorf("provision[%d]: unsupported type %q", i, step.Type)
		}
	}
	return nil
}

func safeJoinRoot(rootDir, guestDest string) (string, error) {
	cleanRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	rel := strings.TrimPrefix(filepath.Clean("/"+guestDest), "/")
	target := filepath.Join(cleanRoot, rel)
	if target != cleanRoot && !strings.HasPrefix(target, cleanRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("destination %q escapes chroot root", guestDest)
	}
	return target, nil
}

func runFileProvision(step ProvisionStep, baseDir, rootDir string, log io.Writer) error {
	srcPath := ResolvePath(baseDir, step.Source)
	info, err := os.Stat(srcPath)
	if err != nil {
		return fmt.Errorf("stat source %s: %w", srcPath, err)
	}

	dstPath, err := safeJoinRoot(rootDir, step.Destination)
	if err != nil {
		return err
	}

	var modeOverride os.FileMode
	hasMode := false
	if step.Mode != "" {
		parsed, err := strconv.ParseUint(step.Mode, 8, 32)
		if err != nil {
			return fmt.Errorf("invalid mode %q: %w", step.Mode, err)
		}
		modeOverride = os.FileMode(parsed)
		hasMode = true
	}

	if !info.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if hasMode {
			mode = modeOverride
		}
		logf(log, "Copying file %s -> %s\n", srcPath, step.Destination)
		return fsutil.CopyFile(srcPath, dstPath, mode)
	}

	logf(log, "Copying directory %s -> %s\n", srcPath, step.Destination)
	return filepath.WalkDir(srcPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcPath, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstPath, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		mode := fi.Mode().Perm()
		if hasMode {
			mode = modeOverride
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return fsutil.CopyFile(path, target, mode)
	})
}

func runShellProvision(
	ctx context.Context,
	runner CommandRunner,
	step ProvisionStep,
	baseDir, rootDir string,
	chrootEnv []string,
	stdout, stderr io.Writer,
) error {
	var scriptBytes []byte
	var label string

	if step.Script != "" {
		scriptPath := ResolvePath(baseDir, step.Script)
		var err error
		scriptBytes, err = os.ReadFile(scriptPath)
		if err != nil {
			return fmt.Errorf("read script %s: %w", scriptPath, err)
		}
		label = step.Script
	} else {
		var b strings.Builder
		b.WriteString("#!/bin/sh\nset -e\n")
		for _, line := range step.Inline {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		scriptBytes = []byte(b.String())
		label = "inline"
	}

	tmpDir := filepath.Join(rootDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o1777); err != nil {
		return fmt.Errorf("create chroot /tmp: %w", err)
	}

	tmpFile, err := os.CreateTemp(tmpDir, "imgbuild-provision-*.sh")
	if err != nil {
		return fmt.Errorf("create temp provision script: %w", err)
	}
	hostScriptPath := tmpFile.Name()
	defer os.Remove(hostScriptPath)

	if _, err := tmpFile.Write(scriptBytes); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	guestScriptPath := "/tmp/" + filepath.Base(hostScriptPath)

	args := []string{rootDir, "/usr/bin/env"}
	args = append(args, chrootEnv...)
	if len(step.Env) > 0 {
		keys := make([]string, 0, len(step.Env))
		for k := range step.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			args = append(args, fmt.Sprintf("%s=%s", k, step.Env[k]))
		}
	}
	args = append(args, guestScriptPath)

	logf(stdout, "Running chroot shell provisioner (%s)\n", label)
	_, err = runner.Run(ctx, CmdSpec{
		Name:   "chroot",
		Args:   args,
		Stdout: stdout,
		Stderr: stderr,
	})
	return err
}
