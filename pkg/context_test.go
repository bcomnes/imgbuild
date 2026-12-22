package imgbuild

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestStreamingOperationsRespectContextCancel(t *testing.T) {
	dir := t.TempDir()
	raw := filepath.Join(dir, "disk.img")
	if err := os.WriteFile(raw, []byte("disk-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := HashFileContext(canceledCtx, raw, "sha256"); !errors.Is(err, context.Canceled) {
		t.Fatalf("HashFileContext error = %v, want context.Canceled", err)
	}
	if err := ExtractImage(canceledCtx, raw, filepath.Join(dir, "out.img"), nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("ExtractImage error = %v, want context.Canceled", err)
	}
	if _, err := PackageOutput(canceledCtx, nil, raw, OutputConfig{Compress: "gz", Checksum: "sha256"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("PackageOutput error = %v, want context.Canceled", err)
	}
}

func TestOSCommandRunnerCancelsProcessGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix process group test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := (OSCommandRunner{}).Run(ctx, CmdSpec{
		Name: "/bin/sh",
		Args: []string{"-c", "sleep 30 & wait"},
	})
	if err == nil {
		t.Fatal("expected error on cancelled command")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("OSCommandRunner.Run hung after cancel: %v", elapsed)
	}
}
