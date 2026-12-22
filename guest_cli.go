package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"syscall"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

func runGuestCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("internal-guest", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var device string
	fs.StringVar(&device, "device", "/dev/vda", "Guest VirtIO block device path")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "error: expected job JSON path")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The guest serial console may be forwarded to a non-terminal host writer.
	if err := imgbuild.RunGuest(ctx, fs.Arg(0), imgbuild.GuestOptions{
		Device:       device,
		Stdout:       stdout,
		StepReporter: stepReporter(stdout, termstyle.New(false)),
		Stderr:       stderr,
	}); err != nil {
		fmt.Fprintf(stderr, "guest execution failed: %v\n", err)
		return 1
	}
	return 0
}
