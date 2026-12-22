// Package termstyle detects terminal ANSI color support and formats
// build step headers, warnings, successes, and errors.
package termstyle

import (
	"fmt"
	"io"
	"os"
)

const (
	ansiReset      = "\033[0m"
	ansiCyan       = "\033[36m"
	ansiBoldRed    = "\033[1;31m"
	ansiBoldGreen  = "\033[1;32m"
	ansiBoldYellow = "\033[1;33m"
	ansiBoldCyan   = "\033[1;36m"
)

// Styler formats status messages with optional ANSI color sequences.
type Styler struct {
	// Enabled controls whether ANSI escape codes are emitted.
	Enabled bool
}

// New returns a Styler with explicit color enablement.
func New(enabled bool) Styler {
	return Styler{Enabled: enabled}
}

// Detect returns a Styler configured for w by inspecting standard terminal
// environment variables (NO_COLOR, FORCE_COLOR, CLICOLOR_FORCE, TERM, CI)
// and character-device (TTY) detection on *os.File writers.
func Detect(w io.Writer) Styler {
	return Styler{Enabled: ColorEnabled(w)}
}

// ColorEnabled reports whether ANSI color output should be emitted to w.
// It honors NO_COLOR, TERM=dumb, FORCE_COLOR, CLICOLOR_FORCE, CI/GITHUB_ACTIONS,
// and standard character-device (TTY) detection on *os.File writers.
func ColorEnabled(w io.Writer) bool {
	if w == nil {
		return false
	}
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if force := os.Getenv("FORCE_COLOR"); force != "" && force != "0" {
		return true
	}
	if force := os.Getenv("CLICOLOR_FORCE"); force != "" && force != "0" {
		return true
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	if os.Getenv("CI") == "true" || os.Getenv("CI") == "1" || os.Getenv("GITHUB_ACTIONS") == "true" {
		return true
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// Step formats a build step header line.
func (s Styler) Step(text string) string {
	return s.wrap(ansiBoldCyan, text)
}

// Cleanup formats a cleanup step header line.
func (s Styler) Cleanup(text string) string {
	return s.wrap(ansiCyan, text)
}

// Success formats a success status message.
func (s Styler) Success(text string) string {
	return s.wrap(ansiBoldGreen, text)
}

// Warn formats a warning message.
func (s Styler) Warn(text string) string {
	return s.wrap(ansiBoldYellow, text)
}

// Error formats an error message.
func (s Styler) Error(text string) string {
	return s.wrap(ansiBoldRed, text)
}

func (s Styler) wrap(code, text string) string {
	if !s.Enabled {
		return text
	}
	return fmt.Sprintf("%s%s%s", code, text, ansiReset)
}
