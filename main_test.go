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
		"vars": {"name": "custom.img"},
		"source": {"urls": ["https://example.com/os.img.xz"], "checksum_type": "none"},
		"image": {"path": "${name}", "partitions": [{"index": 1, "mountpoint": "/"}]}
	}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	code := run([]string{"validate", "-var", "name=override.img", cfgPath}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "override.img") {
		t.Fatalf("stdout = %q, expected override.img", out.String())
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
