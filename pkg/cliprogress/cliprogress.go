// Package cliprogress renders download updates for command-line callers.
package cliprogress

import (
	"fmt"
	"io"
	"time"

	"github.com/bcomnes/imgbuild/pkg/progress"
)

// Reporter renders one newline-delimited log entry per update.
func Reporter(log io.Writer) progress.Reporter {
	if log == nil {
		return nil
	}
	return func(u progress.Update) {
		count := formatBytes(float64(u.Done))
		if u.Total > 0 {
			percent := min(100, 100*float64(u.Done)/float64(u.Total))
			count += fmt.Sprintf(" / %s (%.0f%%)", formatBytes(float64(u.Total)), percent)
		}
		if elapsed := u.Elapsed.Seconds(); elapsed > 0 && u.Done > 0 {
			rate := float64(u.Done) / elapsed
			count += ", " + formatBytes(rate) + "/s"
			if !u.Final && u.Total > u.Done {
				remaining := float64(u.Total-u.Done) / rate
				if remaining < (time.Duration(1<<63 - 1)).Seconds() {
					eta := time.Duration(remaining * float64(time.Second)).Round(time.Second)
					count += ", ETA " + eta.String()
				}
			}
		}
		if u.Final {
			if u.Err != nil {
				count += ", incomplete"
			} else {
				count += ", finished"
			}
		}
		fmt.Fprintf(log, "Downloading %q: %s\n", u.Label, count)
	}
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
