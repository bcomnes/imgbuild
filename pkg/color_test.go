package imgbuild

import (
	"bytes"
	"strings"
	"testing"
)

func TestColorEnabledRespectsEnv(t *testing.T) {
	var buf bytes.Buffer

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "")
	t.Setenv("CI", "true")
	// Non-*os.File writers stay uncolored unless forced.
	if ColorEnabled(&buf) {
		t.Fatal("expected ColorEnabled(bytes.Buffer) == false without FORCE_COLOR")
	}

	t.Setenv("TERM", "dumb")
	t.Setenv("FORCE_COLOR", "1")
	if !ColorEnabled(&buf) {
		t.Fatal("expected FORCE_COLOR=1 to override TERM=dumb")
	}
	t.Setenv("TERM", "xterm-256color")
	if got := StyleStep(&buf, "==> Step"); !strings.Contains(got, "\033[1;36m==> Step\033[0m") {
		t.Fatalf("unexpected StyleStep: %q", got)
	}
	if got := StyleError(&buf, "boom"); !strings.Contains(got, "\033[1;31mboom\033[0m") {
		t.Fatalf("unexpected StyleError: %q", got)
	}

	t.Setenv("NO_COLOR", "1")
	if ColorEnabled(&buf) {
		t.Fatal("expected NO_COLOR to override FORCE_COLOR")
	}
	if got := StyleStep(&buf, "==> Step"); got != "==> Step" {
		t.Fatalf("expected plain text with NO_COLOR, got %q", got)
	}
}
