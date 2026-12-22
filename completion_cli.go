package main

import (
	_ "embed"
	"fmt"
	"io"
)

func runCompletionCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: imgbuild completion <bash|zsh>"
	if len(args) == 1 {
		switch args[0] {
		case "bash":
			fmt.Fprint(stdout, bashCompletion)
			return 0
		case "zsh":
			fmt.Fprint(stdout, zshCompletion)
			return 0
		case "-h", "-help", "--help":
			fmt.Fprintln(stdout, usage)
			return 0
		}
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

//go:embed completions/imgbuild.bash
var bashCompletion string

//go:embed completions/imgbuild.zsh
var zshCompletion string
