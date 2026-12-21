// Command buildassets builds embedded Linux microVM bundles and static QEMU binaries
// in pure Go without Docker.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
)

func main() {
	var (
		target   = flag.String("target", "vm", "Asset target to build: vm, qemu, or qemu-system")
		arch     = flag.String("arch", "arm64", "Target Go architecture: arm64 or amd64")
		outDir   = flag.String("out", "", "Output directory for generated assets")
		repoRoot = flag.String("repo", ".", "Path to imgbuild repository root")
		cacheDir = flag.String("cache", "", "Optional APK download cache directory")
	)
	flag.Parse()

	if *outDir == "" {
		fmt.Fprintln(os.Stderr, "error: -out is required")
		os.Exit(2)
	}

	if *cacheDir == "" {
		if base, err := os.UserCacheDir(); err == nil {
			*cacheDir = filepath.Join(base, "imgbuild", "apk-cache")
		}
	}

	opts := assetbuilder.BuildOptions{
		RepoRoot:  *repoRoot,
		Arch:      *arch,
		OutputDir: *outDir,
		CacheDir:  *cacheDir,
		Log:       os.Stdout,
	}

	ctx := context.Background()
	var err error
	switch *target {
	case "vm":
		err = assetbuilder.BuildVMBundle(ctx, opts)
	case "qemu":
		err = assetbuilder.BuildQemuBundle(ctx, opts)
	case "qemu-system":
		err = assetbuilder.BuildQemuSystemBundle(ctx, opts)
	default:
		fmt.Fprintf(os.Stderr, "error: unsupported -target %q (expected vm, qemu, or qemu-system)\n", *target)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "buildassets failed: %v\n", err)
		os.Exit(1)
	}
}
