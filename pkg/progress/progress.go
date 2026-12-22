// Package progress tracks incremental work without depending on a presentation format.
package progress

import (
	"io"
	"time"
)

const updateInterval = 65 * time.Millisecond

// Reporter receives structured progress updates synchronously.
type Reporter func(Update)

// Update describes work completed so far. Err is only set on a final update.
type Update struct {
	Label       string
	Done, Total int64
	Elapsed     time.Duration
	Final       bool
	Err         error
}

// Meter tracks work and sends updates synchronously. Use it from one goroutine at a time.
type Meter struct {
	emit        Reporter
	label       string
	total, done int64
	start, last time.Time
	finished    bool
}

// New starts a meter. A nonpositive total means the amount of work is unknown.
// A nil callback disables tracking and reporting.
func New(label string, total int64, emit Reporter) *Meter {
	now := time.Now()
	return &Meter{emit: emit, label: label, total: total, start: now, last: now}
}

// Add records completed work and emits at most one intermediate update every 65 milliseconds.
func (m *Meter) Add(n int64) {
	if m.emit == nil || m.finished || n <= 0 {
		return
	}
	m.done += n
	now := time.Now()
	if now.Sub(m.last) >= updateInterval {
		m.last = now
		m.emit(Update{Label: m.label, Done: m.done, Total: m.total, Elapsed: now.Sub(m.start)})
	}
}

// Finish emits a single final update with the outcome of the operation.
func (m *Meter) Finish(err error) {
	if m.emit == nil || m.finished {
		return
	}
	m.finished = true
	m.emit(Update{Label: m.label, Done: m.done, Total: m.total, Elapsed: time.Since(m.start), Final: true, Err: err})
}

// Copy copies src to dst, recording bytes written and finishing with the copy result.
func (m *Meter) Copy(dst io.Writer, src io.Reader) (int64, error) {
	if m.emit != nil {
		dst = meteredWriter{dst, m}
	}
	n, err := io.Copy(dst, src)
	m.Finish(err)
	return n, err
}

// ReadAll reads src to EOF, recording bytes read and finishing with the read result.
func (m *Meter) ReadAll(src io.Reader) ([]byte, error) {
	if m.emit != nil {
		src = meteredReader{src, m}
	}
	data, err := io.ReadAll(src)
	m.Finish(err)
	return data, err
}

type meteredReader struct {
	io.Reader
	meter *Meter
}

func (r meteredReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.meter.Add(int64(n))
	return n, err
}

type meteredWriter struct {
	io.Writer
	meter *Meter
}

func (w meteredWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.meter.Add(int64(n))
	return n, err
}
