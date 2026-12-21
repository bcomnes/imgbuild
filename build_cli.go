package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
)

func runBuildCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var varFiles stringSliceFlag
	var vars varMapFlag
	var cacheDir string
	var noQemu bool
	var backendName string
	var vmKernel string
	var vmInitramfs string

	fs.Var(&varFiles, "var-file", "JSON file of variable overrides (repeatable)")
	fs.Var(&vars, "var", "Variable override in key=value format (repeatable)")
	fs.StringVar(&cacheDir, "cache-dir", "", "Override cache directory (default: $IMGBUILD_CACHE_DIR or OS user cache dir)")
	fs.BoolVar(&noQemu, "no-qemu", false, "Disable cross-architecture QEMU/binfmt setup")
	fs.StringVar(&backendName, "backend", "", "Execution backend: native (Linux default) or vm (macOS default, rootless KVM on Linux)")
	fs.StringVar(&vmKernel, "vm-kernel", "", "Override embedded microVM kernel path")
	fs.StringVar(&vmInitramfs, "vm-initramfs", "", "Override embedded microVM initramfs path")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild build [flags] <config.json>")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, imgbuild.StyleError(stderr, "error: expected exactly one config file argument"))
		fs.Usage()
		return 2
	}

	trimmedBackend := strings.ToLower(strings.TrimSpace(backendName))
	switch trimmedBackend {
	case "", "native", "vm":
	default:
		fmt.Fprintln(stderr, imgbuild.StyleError(stderr, fmt.Sprintf("error: unsupported -backend %q (supported: native, vm)", backendName)))
		fs.Usage()
		return 2
	}

	backend, err := imgbuild.ResolveBackend(trimmedBackend)
	if err != nil {
		fmt.Fprintln(stderr, imgbuild.StyleError(stderr, fmt.Sprintf("backend error: %v", err)))
		return 1
	}

	cfg, err := imgbuild.LoadConfig(fs.Arg(0), imgbuild.LoadOptions{
		VarFiles: varFiles,
		Vars:     vars,
	})
	if err != nil {
		fmt.Fprintln(stderr, imgbuild.StyleError(stderr, fmt.Sprintf("config error: %v", err)))
		return 1
	}

	if os.Getenv("IMGBUILD_NO_QEMU") == "1" {
		noQemu = true
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	res, err := imgbuild.Build(ctx, cfg, imgbuild.BuildOptions{
		CacheDir:    cacheDir,
		NoQemu:      noQemu,
		VMKernel:    vmKernel,
		VMInitramfs: vmInitramfs,
		Backend:     backend,
		Stdout:      stdout,
		Stderr:      stderr,
	})
	if err != nil {
		fmt.Fprintln(stderr, imgbuild.StyleError(stderr, fmt.Sprintf("build failed: %v", err)))
		return 1
	}

	fmt.Fprintln(stdout, imgbuild.StyleSuccess(stdout, fmt.Sprintf("Build complete: %s", res.OutputPath)))
	if res.ChecksumPath != "" {
		fmt.Fprintf(stdout, "Checksum file:  %s (%s)\n", res.ChecksumPath, res.Checksum)
	}
	return 0
}
