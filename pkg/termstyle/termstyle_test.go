package termstyle

import (
	"bytes"
	"strings"
	"testing"
)

func TestColorEnabledRespectsEnv(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")

	var buf bytes.Buffer
	if ColorEnabled(&buf) {
		t.Fatal("expected ColorEnabled(bytes.Buffer) == false without FORCE_COLOR")
	}

	t.Setenv("FORCE_COLOR", "1")
	if !ColorEnabled(&buf) {
		t.Fatal("expected FORCE_COLOR=1 to enable color")
	}
	st := Detect(&buf)
	if got := st.Step("==> Step"); !strings.Contains(got, "\033[1;36m==> Step\033[0m") {
		t.Fatalf("unexpected Step: %q", got)
	}
	if got := st.Error("boom"); !strings.Contains(got, "\033[1;31mboom\033[0m") {
		t.Fatalf("unexpected Error: %q", got)
	}

	t.Setenv("NO_COLOR", "1")
	if ColorEnabled(&buf) {
		t.Fatal("expected NO_COLOR=1 to override FORCE_COLOR")
	}
	if got := Detect(&buf).Step("==> Step"); got != "==> Step" {
		t.Fatalf("expected plain text with NO_COLOR, got %q", got)
	}
	if got := New(true).Success("ok"); !strings.Contains(got, "\033[1;32mok\033[0m") {
		t.Fatalf("expected explicit Styler(true) to ignore NO_COLOR, got %q", got)
	}
}
