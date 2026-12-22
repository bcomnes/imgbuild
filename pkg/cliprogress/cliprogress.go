// Package cliprogress renders single-line in-place download progress bars for
// interactive command-line callers.
package cliprogress

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bcomnes/imgbuild/pkg/progress"
)

const (
	defaultTermWidth = 80
	minBarWidth      = 10
	maxBarWidth      = 36
	minLabelWidth    = 8
	eraseLineSuffix  = "\033[K"
)

var spinnerFrames = []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}

// Reporter renders a single-line in-place CLI progress bar to w when w is an
// interactive terminal (TTY).
// It returns nil when w is nil or not a TTY (such as pipes, files, or CI logs)
// so non-interactive output is not spammed with progress lines or raw carriage returns.
func Reporter(w io.Writer) progress.Reporter {
	if !isTerminal(w) {
		return nil
	}
	return newBarReporter(w, func() int { return writerWidth(w) })
}

func isTerminal(w io.Writer) bool {
	if w == nil || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func writerWidth(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		if width := terminalWidth(f); width > 0 {
			return width
		}
	}
	if cols := os.Getenv("COLUMNS"); cols != "" {
		if n, err := strconv.Atoi(cols); err == nil && n > 0 {
			return n
		}
	}
	return defaultTermWidth
}

func newBarReporter(w io.Writer, widthFn func() int) progress.Reporter {
	var (
		mu          sync.Mutex
		active      bool
		activeLabel string
		frame       int
	)
	return func(u progress.Update) {
		mu.Lock()
		defer mu.Unlock()

		if active && u.Label != activeLabel {
			_, _ = io.WriteString(w, "\n")
			active = false
			activeLabel = ""
			frame = 0
		}
		if !active && u.Final && u.Err != nil && u.Done == 0 {
			return
		}

		maxWidth := max(1, widthFn()-1)
		line := formatBarLine(u, maxWidth, frame)

		if u.Final {
			_, _ = io.WriteString(w, "\r"+line+eraseLineSuffix+"\n")
			active = false
			activeLabel = ""
			frame = 0
			return
		}

		_, _ = io.WriteString(w, "\r"+line+eraseLineSuffix)
		active = true
		activeLabel = u.Label
		frame++
	}
}

func formatBarLine(u progress.Update, maxWidth, frame int) string {
	if u.Total > 0 {
		return formatKnownTotalLine(u, maxWidth)
	}
	return formatUnknownTotalLine(u, maxWidth, frame)
}

func formatKnownTotalLine(u progress.Update, maxWidth int) string {
	ratio := float64(u.Done) / float64(u.Total)
	ratio = max(0, min(1, ratio))
	percent := ratio * 100

	suffix := fmt.Sprintf("%3.0f%% %s/%s", percent, formatBytes(float64(u.Done)), formatBytes(float64(u.Total)))
	if elapsed := u.Elapsed.Seconds(); elapsed > 0 && u.Done > 0 {
		rate := float64(u.Done) / elapsed
		suffix += " " + formatBytes(rate) + "/s"
		if !u.Final && u.Total > u.Done {
			remaining := float64(u.Total-u.Done) / rate
			if remaining < (time.Duration(1<<63 - 1)).Seconds() {
				eta := time.Duration(remaining * float64(time.Second)).Round(time.Second)
				suffix += " ETA " + eta.String()
			}
		}
	}
	if u.Final {
		if u.Err != nil {
			suffix += " incomplete"
		} else if u.Elapsed > 0 {
			suffix += " " + formatElapsed(u.Elapsed)
		}
	}

	label := u.Label
	// Account for " [" before the bar and "] " after the bar.
	avail := maxWidth - utf8.RuneCountInString(label) - utf8.RuneCountInString(suffix) - 4
	if avail < minBarWidth {
		targetLabel := max(minLabelWidth, maxWidth-utf8.RuneCountInString(suffix)-4-minBarWidth)
		label = truncateRunes(label, targetLabel)
		avail = maxWidth - utf8.RuneCountInString(label) - utf8.RuneCountInString(suffix) - 4
	}

	if avail >= minBarWidth {
		barWidth := min(avail, maxBarWidth)
		filled := int(ratio * float64(barWidth))
		if u.Done >= u.Total {
			filled = barWidth
		}
		filled = max(0, min(barWidth, filled))
		bar := strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
		return label + " [" + bar + "] " + suffix
	}

	return truncateRunes(label+" "+suffix, maxWidth)
}

func formatUnknownTotalLine(u progress.Update, maxWidth, frame int) string {
	marker := string(spinnerFrames[frame%len(spinnerFrames)])
	if u.Final {
		if u.Err != nil {
			marker = "✗"
		} else {
			marker = "✓"
		}
	}

	suffix := formatBytes(float64(u.Done))
	if elapsed := u.Elapsed.Seconds(); elapsed > 0 && u.Done > 0 {
		rate := float64(u.Done) / elapsed
		suffix += " " + formatBytes(rate) + "/s"
	}
	if u.Final {
		if u.Err != nil {
			suffix += " incomplete"
		} else if u.Elapsed > 0 {
			suffix += " " + formatElapsed(u.Elapsed)
		}
	}

	// Account for marker + " " and " " before suffix.
	availLabel := maxWidth - utf8.RuneCountInString(marker) - utf8.RuneCountInString(suffix) - 2
	if availLabel <= 0 {
		return truncateRunes(marker+" "+u.Label+" "+suffix, maxWidth)
	}
	label := truncateRunes(u.Label, availLabel)
	return truncateRunes(marker+" "+label+" "+suffix, maxWidth)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

func formatElapsed(d time.Duration) string {
	if d >= time.Second {
		return d.Round(time.Second).String()
	}
	return d.Round(10 * time.Millisecond).String()
}

func formatBytes(n float64) string {
	units := [...]string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", n)
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}
