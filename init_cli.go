package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
)

const starterConfig = `{
  "$schema": "` + imgbuild.ConfigSchemaV1URL + `",
  "vars": {
    "source_url": "",
    "checksum_url": "",
    "image_path": ""
  },
  "source": {
    "urls": ["${source_url}"],
    "checksum_url": "${checksum_url}",
    "checksum_type": "sha256"
  },
  "image": {
    "path": "${image_path}",
    "partitions": [{ "index": 1, "mountpoint": "/" }]
  },
  "provision": []
}
`

func runInitCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild init [config.json]")
		fmt.Fprintln(stderr, "Writes a starter config to imgbuild.json by default; never overwrites an existing file.")
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	path := defaultConfigPath
	switch fs.NArg() {
	case 0:
	case 1:
		path = fs.Arg(0)
	default:
		fs.Usage()
		return 2
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		fmt.Fprintf(stderr, "create config: %v\n", err)
		return 1
	}
	_, writeErr := io.WriteString(f, starterConfig)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		fmt.Fprintf(stderr, "write config %q: %v\n", path, err)
		return 1
	}

	fmt.Fprintf(stdout, "Created %s. Fill in the placeholders before building.\n", path)
	return 0
}
