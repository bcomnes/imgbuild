package imgbuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandVars(t *testing.T) {
	vars := map[string]string{
		"host": "pi5",
		"size": "4G",
	}

	got, err := ExpandVars("${host}-${size}-$$literal-$MOUNTPOINT", vars)
	if err != nil {
		t.Fatalf("ExpandVars unexpected error: %v", err)
	}
	want := "pi5-4G-$literal-$MOUNTPOINT"
	if got != want {
		t.Fatalf("ExpandVars = %q, want %q", got, want)
	}

	for _, bad := range []string{"${missing}", "${unclosed", "${}"} {
		if _, err := ExpandVars(bad, vars); err == nil {
			t.Errorf("ExpandVars(%q) expected error, got nil", bad)
		}
	}
}

func TestLoadConfigAndOverrides(t *testing.T) {
	dir := t.TempDir()

	baseCfg := `{
		"vars": {
			"hostname": "default-host",
			"size": "4G",
			"img_url": "https://example.com/base.img.xz",
			"img_name": "out.img"
		},
		"source": {
			"urls": ["${img_url}"],
			"checksum_url": "${img_url}.sha256",
			"checksum_type": "SHA256"
		},
		"image": {
			"path": "${img_name}",
			"size": "${size}",
			"partitions": [
				{"index": 1, "mountpoint": "/boot/firmware"},
				{"index": 2, "mountpoint": "/", "expand": true}
			]
		},
		"provision": [
			{"type": "file", "source": "a.txt", "destination": "/tmp/a.txt", "mode": "0644"},
			{"type": "shell", "inline": ["echo ${hostname}"], "env": {"HOSTNAME": "${hostname}"}}
		],
		"output": {
			"compress": "XZ",
			"checksum": "SHA256"
		}
	}`

	varFile := `{
		"hostname": "pi5-node",
		"img_name": "pi5.img"
	}`

	cfgPath := filepath.Join(dir, "imgbuild.json")
	vfPath := filepath.Join(dir, "host.json")
	if err := os.WriteFile(cfgPath, []byte(baseCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vfPath, []byte(varFile), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(cfgPath, LoadOptions{
		VarFiles: []string{vfPath},
		Vars:     map[string]string{"size": "6G"},
	})
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.Image.Path != "pi5.img" {
		t.Errorf("Image.Path = %q, want pi5.img", cfg.Image.Path)
	}
	if cfg.Image.SizeBytes != 6*1024*1024*1024 {
		t.Errorf("Image.SizeBytes = %d, want 6GiB", cfg.Image.SizeBytes)
	}
	if cfg.Provision[1].Env["HOSTNAME"] != "pi5-node" {
		t.Errorf("HOSTNAME = %q, want pi5-node", cfg.Provision[1].Env["HOSTNAME"])
	}
	if cfg.Output.Compress != "xz" || cfg.Output.Checksum != "sha256" {
		t.Errorf("normalized output = %+v", cfg.Output)
	}
	if len(cfg.Chroot.Mounts) != len(DefaultChrootMounts()) {
		t.Errorf("Chroot.Mounts count = %d, want %d", len(cfg.Chroot.Mounts), len(DefaultChrootMounts()))
	}
	if cfg.BaseDir != dir {
		t.Errorf("BaseDir = %q, want %q", cfg.BaseDir, dir)
	}
}

func TestLoadConfigUnknownFieldRejected(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(cfgPath, []byte(`{"unknown_key": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(cfgPath, LoadOptions{}); err == nil {
		t.Fatal("expected error for unknown JSON field")
	}
}

func TestValidateErrors(t *testing.T) {
	base := func() *Config {
		return &Config{
			Source: SourceConfig{
				URLs:         []string{"https://example.com/a.img"},
				ChecksumType: "none",
			},
			Image: ImageConfig{
				Path: "out.img",
				Partitions: []Partition{
					{Index: 1, Mountpoint: "/"},
				},
			},
		}
	}

	if err := Validate(base()); err != nil {
		t.Fatalf("base config should be valid, got: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
		substr string
	}{
		{
			name:   "missing urls",
			mutate: func(c *Config) { c.Source.URLs = nil },
			substr: "source.urls",
		},
		{
			name:   "missing checksum",
			mutate: func(c *Config) { c.Source.ChecksumType = "" },
			substr: "source.checksum",
		},
		{
			name:   "missing root partition",
			mutate: func(c *Config) { c.Image.Partitions = []Partition{{Index: 1, Mountpoint: "/boot"}} },
			substr: "mounted at \"/\"",
		},
		{
			name: "duplicate partition index",
			mutate: func(c *Config) {
				c.Image.Partitions = []Partition{
					{Index: 1, Mountpoint: "/"},
					{Index: 1, Mountpoint: "/boot"},
				}
			},
			substr: "duplicate partition index",
		},
		{
			name: "expand without size",
			mutate: func(c *Config) {
				c.Image.Partitions[0].Expand = true
			},
			substr: "image.size must be set",
		},
		{
			name: "multiple expand partitions",
			mutate: func(c *Config) {
				c.Image.Size = "4G"
				c.Image.Partitions = []Partition{
					{Index: 1, Mountpoint: "/boot", Expand: true},
					{Index: 2, Mountpoint: "/", Expand: true},
				}
			},
			substr: "at most one partition",
		},
		{
			name: "invalid shell provisioner both script and inline",
			mutate: func(c *Config) {
				c.Provision = []ProvisionStep{{Type: "shell", Script: "a.sh", Inline: []string{"echo hi"}}}
			},
			substr: "exactly one of script or inline",
		},
		{
			name: "invalid file mode",
			mutate: func(c *Config) {
				c.Provision = []ProvisionStep{{Type: "file", Source: "a", Destination: "/b", Mode: "999"}}
			},
			substr: "invalid octal mode",
		},
		{
			name:   "invalid compress",
			mutate: func(c *Config) { c.Output.Compress = "rar" },
			substr: "unsupported output.compress",
		},
		{
			name:   "invalid output checksum",
			mutate: func(c *Config) { c.Output.Checksum = "crc32" },
			substr: "unsupported output.checksum",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			tc.mutate(c)
			err := Validate(c)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.substr)
			}
			if !strings.Contains(err.Error(), tc.substr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.substr)
			}
		})
	}
}

func TestResolveCacheDir(t *testing.T) {
	dir := t.TempDir()
	got, err := ResolveCacheDir(dir)
	if err != nil {
		t.Fatalf("ResolveCacheDir override error: %v", err)
	}
	if got != dir {
		t.Fatalf("got %q, want %q", got, dir)
	}

	envDir := t.TempDir()
	t.Setenv("IMGBUILD_CACHE_DIR", envDir)
	got, err = ResolveCacheDir("")
	if err != nil {
		t.Fatalf("ResolveCacheDir env error: %v", err)
	}
	if got != envDir {
		t.Fatalf("got %q, want %q", got, envDir)
	}
}
