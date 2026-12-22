package imgbuild

import (
	"context"
	"debug/elf"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageGuestJobAndRunGuest(t *testing.T) {
	baseDir := t.TempDir()
	stageDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(baseDir, "motd"), []byte("hello pi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseDir, "setup.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rootMount := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootMount, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootMount, "bin", "sh"), makeMinimalELF(elf.EM_AARCH64), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{
		BaseDir: baseDir,
		Image: ImageConfig{
			Path:      "out.img",
			Size:      "4G",
			SizeBytes: 4 * 1024 * 1024 * 1024,
			MountPath: rootMount,
			Partitions: []Partition{
				{Index: 1, Mountpoint: "/", Expand: true},
			},
		},
		Chroot: ChrootConfig{
			Mounts: DefaultChrootMounts(),
		},
		Provision: []ProvisionStep{
			{Type: "file", Source: "motd", Destination: "/etc/motd"},
			{Type: "shell", Script: "setup.sh"},
		},
	}

	t.Setenv("FORCE_COLOR", "")
	t.Setenv("NO_COLOR", "")

	colorOn := true
	jobPath, err := stageGuestJob(cfg, stageDir, true, false, "", &colorOn)
	if err != nil {
		t.Fatalf("stageGuestJob failed: %v", err)
	}

	// Verify staged files exist under stageDir/files/...
	if _, err := os.Stat(filepath.Join(stageDir, "files", "step-0", "motd")); err != nil {
		t.Fatalf("staged file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stageDir, "files", "step-1", "setup.sh")); err != nil {
		t.Fatalf("staged script missing: %v", err)
	}

	// Rewrite /mnt/host paths inside job.json to stageDir so RunGuest can run locally in unit tests.
	raw, err := os.ReadFile(jobPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"expand": true`) {
		t.Fatalf("expected stageGuestJob to preserve config Expand flag without mutating Config: %s", raw)
	}
	rewritten := strings.ReplaceAll(string(raw), guestMountRoot, stageDir)
	if err := os.WriteFile(jobPath, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}

	mr := &mockRunner{}
	if err := RunGuest(context.Background(), jobPath, GuestOptions{
		Device: "/dev/vda",
		Runner: mr,
	}); err != nil {
		t.Fatalf("RunGuest failed: %v", err)
	}
	if os.Getenv("FORCE_COLOR") != "" || os.Getenv("NO_COLOR") != "" {
		t.Fatalf("RunGuest must not mutate process-wide color env vars")
	}
	for _, cmd := range mr.names() {
		if cmd == "parted" || cmd == "resize2fs" {
			t.Fatalf("RunGuest unexpectedly ran %s when GrowApplied=false", cmd)
		}
	}

	st, err := ReadGuestStatus(stageDir, "status.json")
	if err != nil {
		t.Fatalf("ReadGuestStatus failed: %v", err)
	}
	if !st.OK {
		t.Fatalf("guest status not OK: %+v", st)
	}
}
