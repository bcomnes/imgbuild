package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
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

	t.Run("uses config in current directory", func(t *testing.T) {
		t.Chdir(dir)
		var out, errOut bytes.Buffer
		if code := run([]string{"validate"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Configuration is valid: imgbuild.json") {
			t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
		}
	})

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

func TestRunBuildBackendFlags(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "imgbuild.json")
	cfg := `{
		"source": {"urls": ["missing.img"], "checksum_type": "none"},
		"image": {"path": "out.img", "partitions": [{"index": 1, "mountpoint": "/"}]}
	}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("rejects unknown backend name", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"build", "-backend=docker", cfgPath}, &out, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), "unsupported -backend") {
			t.Fatalf("exit=%d stderr=%q, want exit 2 and unsupported -backend", code, errOut.String())
		}
	})

	t.Run("loads default config before checking paired VM flags", func(t *testing.T) {
		t.Chdir(dir)
		var out, errOut bytes.Buffer
		code := run([]string{"build", "-backend=vm", "-vm-kernel=/tmp/only-kernel"}, &out, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "must be specified together") {
			t.Fatalf("exit=%d stderr=%q, want exit 1 and paired-flag error", code, errOut.String())
		}
	})

	if runtime.GOOS == "darwin" {
		t.Run("rejects native backend on macOS", func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run([]string{"build", "-backend=native", cfgPath}, &out, &errOut)
			if code != 1 || !strings.Contains(errOut.String(), "only supported on Linux") {
				t.Fatalf("exit=%d stderr=%q, want exit 1 and Linux-only diagnostic", code, errOut.String())
			}
		})
	}
}
