package progress

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestMeterThrottleAndFinish(t *testing.T) {
	var updates []Update
	m := New("transfer", 4096, func(u Update) { updates = append(updates, u) })
	m.Add(1024)
	if len(updates) != 0 {
		t.Fatal("reported before the update interval")
	}
	m.last = m.last.Add(-3 * time.Second)
	m.Add(1024)
	m.Add(2048)
	m.Finish(nil)
	m.Finish(nil)
	if len(updates) != 2 {
		t.Fatalf("updates = %+v, want an intermediate and a final update", updates)
	}
	if u := updates[0]; u.Label != "transfer" || u.Done != 2048 || u.Total != 4096 || u.Final {
		t.Fatalf("intermediate update: %+v", u)
	}
	if u := updates[1]; u.Done != 4096 || !u.Final || u.Err != nil {
		t.Fatalf("final update: %+v", u)
	}
}

type interruptedReader struct{}

func (interruptedReader) Read(p []byte) (int, error) {
	return copy(p, "data"), io.ErrUnexpectedEOF
}

func TestReadAllReportsPartialRead(t *testing.T) {
	var final Update
	m := New("transfer", -1, func(u Update) { final = u })
	data, err := m.ReadAll(interruptedReader{})
	if string(data) != "data" || err != io.ErrUnexpectedEOF || !final.Final || final.Done != 4 || final.Total != -1 || final.Err != err {
		t.Fatalf("read returned %q, %v; final update: %+v", data, err, final)
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) / 2, io.ErrClosedPipe }

func TestCopyReportsBytesWritten(t *testing.T) {
	var final Update
	m := New("transfer", 4, func(u Update) { final = u })
	n, err := m.Copy(shortWriter{}, strings.NewReader("data"))
	if n != 2 || err != io.ErrClosedPipe || !final.Final || final.Done != n || final.Err != err {
		t.Fatalf("copy returned %d, %v; final update: %+v", n, err, final)
	}
}
