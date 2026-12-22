package cliprogress

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bcomnes/imgbuild/pkg/progress"
)

func TestReporterNonTTY(t *testing.T) {
	if Reporter(nil) != nil {
		t.Fatal("Reporter(nil) != nil")
	}
	var buf bytes.Buffer
	if Reporter(&buf) != nil {
		t.Fatal("Reporter(&bytes.Buffer{}) != nil")
	}
	t.Setenv("TERM", "dumb")
	if Reporter(os.Stdout) != nil {
		t.Fatal("Reporter(os.Stdout) with TERM=dumb != nil")
	}
}

func TestBarReporterKnownTotalFillsInPlace(t *testing.T) {
	var buf bytes.Buffer
	report := newBarReporter(&buf, func() int { return 80 })

	report(progress.Update{Label: "test.img", Done: 0, Total: 4096})
	report(progress.Update{Label: "test.img", Done: 1024, Total: 4096, Elapsed: time.Second})
	report(progress.Update{Label: "test.img", Done: 2048, Total: 4096, Elapsed: 2 * time.Second})
	report(progress.Update{Label: "test.img", Done: 3072, Total: 4096, Elapsed: 3 * time.Second})
	report(progress.Update{Label: "test.img", Done: 4096, Total: 4096, Elapsed: 4 * time.Second, Final: true})

	out := buf.String()
	if got := strings.Count(out, "\n"); got != 1 {
		t.Fatalf("newline count = %d, want 1; output = %q", got, out)
	}
	if !strings.HasSuffix(out, eraseLineSuffix+"\n") {
		t.Fatalf("output did not end with erase+newline: %q", out)
	}

	rawFrames := strings.Split(strings.TrimPrefix(out, "\r"), "\r")
	if len(rawFrames) != 5 {
		t.Fatalf("frame count = %d, want 5; frames = %q", len(rawFrames), rawFrames)
	}

	prevFilled := -1
	for i, f := range rawFrames {
		if i < len(rawFrames)-1 && !strings.HasSuffix(f, eraseLineSuffix) {
			t.Fatalf("intermediate frame %d missing erase suffix: %q", i, f)
		}
		filled := strings.Count(f, "█")
		empty := strings.Count(f, "░")
		if filled+empty < minBarWidth {
			t.Fatalf("frame %d bar width too small (%d): %q", i, filled+empty, f)
		}
		if filled < prevFilled {
			t.Fatalf("frame %d filled decreased from %d to %d: %q", i, prevFilled, filled, f)
		}
		if i == 0 && filled != 0 {
			t.Fatalf("initial 0%% frame has filled=%d, want 0: %q", filled, f)
		}
		prevFilled = filled
	}

	final := rawFrames[len(rawFrames)-1]
	if strings.Count(final, "░") != 0 {
		t.Fatalf("final 100%% frame still has empty cells: %q", final)
	}
	for _, want := range []string{"test.img", "100%", "4.0 KiB/4.0 KiB", "4s"} {
		if !strings.Contains(final, want) {
			t.Fatalf("final frame %q missing %q", final, want)
		}
	}
}

func TestBarReporterUnknownTotalSpinner(t *testing.T) {
	var buf bytes.Buffer
	report := newBarReporter(&buf, func() int { return 80 })

	report(progress.Update{Label: "stream.bin", Done: 1024, Total: -1, Elapsed: time.Second})
	report(progress.Update{Label: "stream.bin", Done: 2048, Total: -1, Elapsed: 2 * time.Second})
	report(progress.Update{Label: "stream.bin", Done: 4096, Total: -1, Elapsed: 3 * time.Second, Final: true})

	out := buf.String()
	if got := strings.Count(out, "\n"); got != 1 {
		t.Fatalf("newline count = %d, want 1; output = %q", got, out)
	}
	frames := strings.Split(strings.TrimPrefix(out, "\r"), "\r")
	if len(frames) != 3 {
		t.Fatalf("frame count = %d, want 3; frames = %q", len(frames), frames)
	}
	f0, _, _ := strings.Cut(frames[0], " ")
	f1, _, _ := strings.Cut(frames[1], " ")
	if f0 == f1 {
		t.Fatalf("spinner did not advance between frames: %q vs %q", frames[0], frames[1])
	}
	if !strings.Contains(frames[2], "✓") || !strings.Contains(frames[2], "4.0 KiB") {
		t.Fatalf("unexpected final unknown-total frame: %q", frames[2])
	}
}

func TestBarReporterIncompleteError(t *testing.T) {
	var buf bytes.Buffer
	report := newBarReporter(&buf, func() int { return 80 })

	// Immediate zero-byte error should write nothing.
	report(progress.Update{Label: "missing.img", Done: 0, Total: 4096, Final: true, Err: io.ErrUnexpectedEOF})
	if buf.Len() != 0 {
		t.Fatalf("expected no output for immediate zero-byte error, got %q", buf.String())
	}

	report(progress.Update{Label: "partial.img", Done: 2048, Total: 4096, Elapsed: 2 * time.Second})
	report(progress.Update{Label: "partial.img", Done: 2048, Total: 4096, Elapsed: 2 * time.Second, Final: true, Err: io.ErrUnexpectedEOF})

	out := buf.String()
	if got := strings.Count(out, "\n"); got != 1 {
		t.Fatalf("newline count = %d, want 1; output = %q", got, out)
	}
	frames := strings.Split(strings.TrimPrefix(out, "\r"), "\r")
	final := frames[len(frames)-1]
	if strings.Contains(final, "100%") {
		t.Fatalf("incomplete frame falsely reported 100%%: %q", final)
	}
	for _, want := range []string{"50%", "incomplete", "█", "░"} {
		if !strings.Contains(final, want) {
			t.Fatalf("incomplete frame %q missing %q", final, want)
		}
	}
}

func TestBarReporterNarrowTerminalNoWrap(t *testing.T) {
	var buf bytes.Buffer
	report := newBarReporter(&buf, func() int { return 60 })

	longLabel := "very-long-linux-distribution-disk-image-filename-2026-12-22.img.xz"
	report(progress.Update{Label: longLabel, Done: 512, Total: 1024, Elapsed: time.Second})
	report(progress.Update{Label: longLabel, Done: 1024, Total: 1024, Elapsed: 2 * time.Second, Final: true})

	frames := strings.Split(strings.TrimPrefix(buf.String(), "\r"), "\r")
	for i, f := range frames {
		plain := strings.TrimSuffix(strings.TrimSuffix(f, "\n"), eraseLineSuffix)
		if w := utf8.RuneCountInString(plain); w >= 60 {
			t.Fatalf("frame %d width = %d (>= 60): %q", i, w, plain)
		}
	}
}

func TestBarReporterSequentialTransfers(t *testing.T) {
	var buf bytes.Buffer
	report := newBarReporter(&buf, func() int { return 80 })

	report(progress.Update{Label: "first.apk", Done: 512, Total: 1024, Elapsed: time.Second})
	report(progress.Update{Label: "first.apk", Done: 1024, Total: 1024, Elapsed: time.Second, Final: true})
	report(progress.Update{Label: "second.img", Done: 2048, Total: 4096, Elapsed: time.Second})
	report(progress.Update{Label: "second.img", Done: 4096, Total: 4096, Elapsed: 2 * time.Second, Final: true})

	out := buf.String()
	if got := strings.Count(out, "\n"); got != 2 {
		t.Fatalf("newline count = %d, want 2; output = %q", got, out)
	}
	if !strings.Contains(out, "first.apk") || !strings.Contains(out, "second.img") {
		t.Fatalf("missing transfer labels in output: %q", out)
	}
}
