// Command buildassets builds embedded Linux microVM bundles and static QEMU binaries
// in pure Go without Docker.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/bcomnes/imgbuild/pkg/assetbuilder"
	"github.com/bcomnes/imgbuild/pkg/cliprogress"
	"github.com/bcomnes/imgbuild/pkg/keysync"
)

func main() {
	var (
		target        = flag.String("target", "vm", "Asset target to build: vm, qemu, qemu-system, or sync-keys")
		arch          = flag.String("arch", "arm64", "Target Go architecture: arm64 or amd64")
		outDir        = flag.String("out", "", "Output directory for generated assets (or keys directory for sync-keys)")
		repoRoot      = flag.String("repo", ".", "Path to imgbuild repository root")
		cacheDir      = flag.String("cache", "", "Optional APK download cache directory")
		alpineVersion = flag.String("alpine-version", "", "Optional Alpine release branch override (defaults to DefaultAlpineVersion)")
		checkOnly     = flag.Bool("check", false, "For sync-keys, check for updates without modifying files (exits 10 if updates are available)")
	)
	flag.Parse()

	if *target != "sync-keys" && *outDir == "" {
		fmt.Fprintln(os.Stderr, "error: -out is required")
		os.Exit(2)
	}

	if *cacheDir == "" {
		if base, err := os.UserCacheDir(); err == nil {
			*cacheDir = filepath.Join(base, "imgbuild", "apk-cache")
		}
	}

	repo := assetbuilder.AlpineRepo{
		CacheDir:         *cacheDir,
		AlpineVersion:    *alpineVersion,
		Log:              os.Stdout,
		DownloadProgress: cliprogress.Reporter(os.Stdout),
	}
	opts := assetbuilder.BuildOptions{
		AlpineRepo: repo,
		RepoRoot:   *repoRoot,
		Arch:       *arch,
		OutputDir:  *outDir,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	switch *target {
	case "vm":
		err = assetbuilder.BuildVMBundle(ctx, opts)
	case "qemu":
		err = assetbuilder.BuildQemuBundle(ctx, opts)
	case "qemu-system":
		err = assetbuilder.BuildQemuSystemBundle(ctx, opts)
	case "sync-keys":
		syncOpts := keysync.Options{
			AlpineRepo: repo,
			RepoRoot:   *repoRoot,
		}
		var changed bool
		if *checkOnly {
			changed, err = keysync.CheckAlpineKeys(ctx, syncOpts, *outDir)
			if err == nil {
				if changed {
					fmt.Println("Static Alpine signing keys or provenance have updates available")
					os.Exit(10)
				}
				fmt.Println("Static Alpine signing keys are up to date")
			}
		} else {
			changed, err = keysync.SyncAlpineKeys(ctx, syncOpts, *outDir)
			if err == nil {
				if changed {
					fmt.Println("Updated static Alpine signing keys and provenance")
				} else {
					fmt.Println("Static Alpine signing keys are already up to date")
				}
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "error: unsupported -target %q (expected vm, qemu, qemu-system, or sync-keys)\n", *target)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "buildassets failed: %v\n", err)
		os.Exit(1)
	}
}
