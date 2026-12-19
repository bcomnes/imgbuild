package imgbuild

import (
	"fmt"
	"io"
	"os"
)

// ANSI SGR color sequences used for build status, step headers, warnings, and errors.
const (
	ansiReset      = "\033[0m"
	ansiCyan       = "\033[36m"
	ansiBoldRed    = "\033[1;31m"
	ansiBoldGreen  = "\033[1;32m"
	ansiBoldYellow = "\033[1;33m"
	ansiBoldCyan   = "\033[1;36m"
)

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

// StyleStep formats a build step header line for w.
func StyleStep(w io.Writer, text string) string {
	return colorize(w, ansiBoldCyan, text)
}

// StyleCleanup formats a cleanup step header line for w.
func StyleCleanup(w io.Writer, text string) string {
	return colorize(w, ansiCyan, text)
}

// StyleSuccess formats a success status message for w.
func StyleSuccess(w io.Writer, text string) string {
	return colorize(w, ansiBoldGreen, text)
}

// StyleWarn formats a warning message for w.
func StyleWarn(w io.Writer, text string) string {
	return colorize(w, ansiBoldYellow, text)
}

// StyleError formats an error message for w.
func StyleError(w io.Writer, text string) string {
	return colorize(w, ansiBoldRed, text)
}

func colorize(w io.Writer, code, text string) string {
	if !ColorEnabled(w) {
		return text
	}
	return fmt.Sprintf("%s%s%s", code, text, ansiReset)
}
