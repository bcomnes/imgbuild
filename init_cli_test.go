package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
)

func TestRunInit(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, errOut bytes.Buffer
	if code := run([]string{"init"}, &out, &errOut); code != 0 {
		t.Fatalf("init exit code = %d, stderr = %s", code, errOut.String())
	}

	const path = "imgbuild.json"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(imgbuild.ConfigSchemaV1URL)) {
		t.Fatal("starter config is missing the v1 schema URL")
	}
	if _, err := imgbuild.LoadConfig(path, imgbuild.LoadOptions{CheckSchema: true}); err == nil || !strings.Contains(err.Error(), "source.urls[0] must not be empty") {
		t.Fatalf("unfilled starter config should fail semantic validation, got %v", err)
	}
	if _, err := imgbuild.LoadConfig(path, imgbuild.LoadOptions{
		CheckSchema: true,
		Vars: map[string]string{
			"source_url":   "base.img",
			"checksum_url": "base.img.sha256",
			"image_path":   "custom.img",
		},
	}); err != nil {
		t.Fatalf("validate filled-in starter config: %v", err)
	}

	const existing = "do not overwrite\n"
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"init"}, &out, &errOut); code != 1 {
		t.Fatalf("init on existing file exit code = %d, want 1", code)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != existing {
		t.Fatalf("existing file changed: %q, err = %v", data, err)
	}
}

func TestRunInitCustomPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.json")
	var out, errOut bytes.Buffer
	if code := run([]string{"init", path}, &out, &errOut); code != 0 {
		t.Fatalf("init exit code = %d, stderr = %s", code, errOut.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
