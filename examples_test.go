package main

import (
	"path/filepath"
	"testing"

	imgbuild "github.com/bcomnes/imgbuild/pkg"
)

func TestExamplesValid(t *testing.T) {
	cases := []struct {
		name     string
		config   string
		varFiles []string
	}{
		{
			name:   "alpine-arm64",
			config: filepath.Join("examples", "alpine-arm64", "imgbuild.json"),
		},
		{
			name:   "archlinux-x86_64",
			config: filepath.Join("examples", "archlinux-x86_64", "imgbuild.json"),
		},
		{
			name:   "archlinux-arm-rpi5",
			config: filepath.Join("examples", "archlinux-arm-rpi5", "imgbuild.json"),
		},
		{
			name:     "archlinux-arm-rpi5-cm5",
			config:   filepath.Join("examples", "archlinux-arm-rpi5", "imgbuild.json"),
			varFiles: []string{filepath.Join("examples", "archlinux-arm-rpi5", "hosts", "cm5.json")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := imgbuild.LoadConfig(tc.config, imgbuild.LoadOptions{
				VarFiles:    tc.varFiles,
				CheckSchema: true,
			}); err != nil {
				t.Fatalf("LoadConfig(%s) failed: %v", tc.config, err)
			}
		})
	}
}
