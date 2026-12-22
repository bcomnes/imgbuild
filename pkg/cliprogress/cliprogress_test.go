package cliprogress

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/bcomnes/imgbuild/pkg/progress"
)

func TestReporter(t *testing.T) {
	var log bytes.Buffer
	report := Reporter(&log)
	report(progress.Update{Label: "test.img", Done: 2048, Total: 4096, Elapsed: 2 * time.Second})
	report(progress.Update{Label: "test.apk", Done: 4096, Total: -1, Elapsed: time.Second, Final: true, Err: io.ErrUnexpectedEOF})
	want := "Downloading \"test.img\": 2.0 KiB / 4.0 KiB (50%), 1.0 KiB/s, ETA 2s\n" +
		"Downloading \"test.apk\": 4.0 KiB, 4.0 KiB/s, incomplete\n"
	if got := log.String(); got != want {
		t.Fatalf("report output:\n%s\nwant:\n%s", got, want)
	}
}
