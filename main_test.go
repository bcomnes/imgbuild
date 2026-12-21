package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"version"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, errOut.String())
	}
	if !strings.Contains(out.String(), "imgbuild "+Version) {
		t.Fatalf("stdout = %q, want version %q", out.String(), Version)
	}
}

func TestRunValidate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "imgbuild.json")
	cfg := `{
		"$schema": "https://example.invalid/schema.json",
		"vars": {"name": "custom.img"},
		"source": {"urls": ["https://example.com/os.img.xz"], "checksum_type": "none"},
		"image": {"path": "${name}", "partitions": [{"index": 1, "mountpoint": "/"}]}
	}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, config, wantError string
		flags                   []string
	}{
		{name: "default accepts schema metadata", config: cfg},
		{name: "bundled schema ignores editor URL", config: cfg, flags: []string{"-schema"}},
		{name: "schema reports invalid shape", config: strings.Replace(cfg, `"index": 1`, `"index": "1"`, 1), flags: []string{"-schema"}, wantError: "against v1 schema"},
		{name: "schema rejects unknown keys", config: strings.Replace(cfg, `"mountpoint"`, `"mount_point"`, 1), flags: []string{"-schema"}, wantError: "mount_point"},
		{name: "still checks variable expansion", config: strings.Replace(cfg, `${name}`, `${missing}`, 1), flags: []string{"-schema"}, wantError: `undefined variable "missing"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(cfgPath, []byte(tc.config), 0o644); err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			args := append([]string{"validate", "-var", "name=override.img"}, tc.flags...)
			code := run(append(args, cfgPath), &out, &errOut)
			if tc.wantError != "" {
				if code != 1 || !strings.Contains(errOut.String(), tc.wantError) {
					t.Fatalf("exit code = %d, stderr = %q, want error containing %q", code, errOut.String(), tc.wantError)
				}
				return
			}
			if code != 0 || !strings.Contains(out.String(), "override.img") {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
			}
		})
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"nope"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}
