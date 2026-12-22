package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
	"github.com/bcomnes/imgbuild/pkg/termstyle"
)

// stringSliceFlag implements flag.Value for repeatable string flags (such as -var-file).
type stringSliceFlag []string

// String returns the comma-joined list of flag values.
func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

// Set appends v to the flag slice.
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// varMapFlag implements flag.Value for repeatable key=value flags (such as -var).
type varMapFlag map[string]string

// String returns an empty placeholder string for flag usage output.
func (m *varMapFlag) String() string {
	return ""
}

// Set parses a single key=value assignment and stores it in the map.
func (m *varMapFlag) Set(v string) error {
	idx := strings.IndexByte(v, '=')
	if idx <= 0 {
		return fmt.Errorf("invalid -var %q (expected key=value)", v)
	}
	if *m == nil {
		*m = make(map[string]string)
	}
	(*m)[v[:idx]] = v[idx+1:]
	return nil
}

func runValidateCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var varFiles stringSliceFlag
	var vars varMapFlag
	var printJSON, checkSchema bool

	fs.Var(&varFiles, "var-file", "JSON file of variable overrides (repeatable)")
	fs.Var(&vars, "var", "Variable override in key=value format (repeatable)")
	fs.BoolVar(&printJSON, "json", false, "Print resolved configuration as JSON")
	fs.BoolVar(&checkSchema, "schema", false, "Also check the input JSON against the bundled v1 schema")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: imgbuild validate [flags] [config.json] (default: imgbuild.json)")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	errStyle := termstyle.Detect(stderr)
	outStyle := termstyle.Detect(stdout)

	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, errStyle.Error("error: expected at most one config file argument"))
		fs.Usage()
		return 2
	}

	path := configPath(fs.Args())
	cfg, err := imgbuild.LoadConfig(path, imgbuild.LoadOptions{
		VarFiles:    varFiles,
		Vars:        vars,
		CheckSchema: checkSchema,
	})
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Error(fmt.Sprintf("validation failed: %v", err)))
		return 1
	}

	if printJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(cfg); err != nil {
			fmt.Fprintf(stderr, "error encoding config: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintln(stdout, outStyle.Success(fmt.Sprintf("Configuration is valid: %s", path)))
	fmt.Fprintf(stdout, "  Source:     %s\n", cfg.Source.URLs[0])
	fmt.Fprintf(stdout, "  Image:      %s", cfg.Image.Path)
	if cfg.Image.Method == "new" {
		fmt.Fprintf(stdout, " (new %s %s)", cfg.Image.Size, cfg.Image.PartitionTable)
	} else if cfg.Image.Size != "" {
		fmt.Fprintf(stdout, " (resize to %s)", cfg.Image.Size)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "  Partitions: %d\n", len(cfg.Image.Partitions))
	fmt.Fprintf(stdout, "  Provision:  %d step(s)\n", len(cfg.Provision))
	if cfg.Output.Compress != "" {
		fmt.Fprintf(stdout, "  Compress:   %s\n", cfg.Output.Compress)
	}
	if cfg.Output.Checksum != "" {
		fmt.Fprintf(stdout, "  Checksum:   %s\n", cfg.Output.Checksum)
	}
	return 0
}
