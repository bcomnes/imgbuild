// Command imgbuild downloads, resizes, customizes, and packages flashable Linux disk images
// natively on Linux or inside an ephemeral Linux microVM on Linux (KVM) and macOS (Virtualization.framework).
package main

import (
	"fmt"
	"io"
	"os"
)

// main runs the imgbuild CLI and exits with its status code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches CLI arguments to the selected subcommand.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "init":
		return runInitCommand(args[1:], stdout, stderr)
	case "build":
		return runBuildCommand(args[1:], stdout, stderr)
	case "validate":
		return runValidateCommand(args[1:], stdout, stderr)
	case "version", "-v", "--version":
		return runVersionCommand(stdout)
	case "--internal-guest":
		return runGuestCommand(args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: imgbuild <command> [options]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  init       Write a starter configuration file")
	fmt.Fprintln(w, "  build      Download, customize, and package a flashable disk image")
	fmt.Fprintln(w, "  validate   Validate a configuration and print the resolved plan")
	fmt.Fprintln(w, "  version    Print the imgbuild version")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run 'imgbuild <command> -help' for command-specific flags.")
}
