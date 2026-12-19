package main

import (
	"fmt"
	"io"
)

func runVersionCommand(stdout io.Writer) int {
	fmt.Fprintf(stdout, "imgbuild %s\n", Version)
	return 0
}
